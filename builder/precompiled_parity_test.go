package builder

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

var (
	precompiledParityTempDirPattern  = regexp.MustCompile(`nflow-precompiled-parity-\d+`)
	precompiledParityLocationPattern = regexp.MustCompile(`(?:<tmp>[\\/])?nflow-precompiled-parity-\*[\\/][^:]+:\d+:\d+:\s*`)
)

type precompiledParityFailure struct {
	section string
	source  string
	reason  string
}

// TestPrecompiledSelftestLoweringParity reports how many self-test features
// supported by shipped and parser-free optional runtime bundles can be lowered
// to syntactically valid precompiled Go. selftestkit is available only to this
// test's source compiler so fixtures can use cov.*; production runtime bundle
// selection still excludes it. Bundles with unsupported compile-time
// transformations remain outside this compiler configuration.
func TestPrecompiledSelftestLoweringParity(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled selftest parity sweep in short mode")
	}
	discoveryBundles := native.SelftestBundles()
	compileTimeOnly := map[string]struct{}{
		"data":             {},
		"nodes_supervisor": {},
	}
	parityBundles := make([]compiler.Bundle, 0, len(discoveryBundles))
	for _, bundle := range discoveryBundles {
		if _, excluded := compileTimeOnly[bundle.ID]; !excluded {
			parityBundles = append(parityBundles, bundle)
		}
	}
	config, err := runner.BuildConfig(parityBundles)
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	var sections []compiler.SelfTestSection
	for _, bundle := range discoveryBundles {
		sections = append(sections, bundle.AllSelfTests()...)
	}

	var sourceFailures, loweringFailures []precompiledParityFailure
	candidates := 0
	lowered := 0
	for _, section := range sections {
		for _, feature := range section.Features {
			if feature.DiscoveryError != "" || feature.Skip != "" || feature.ExpectCompileError != "" || strings.TrimSpace(feature.DSL) == "" {
				continue
			}
			sourcePath, cleanup, err := stagePrecompiledParityFeature(feature)
			if err != nil {
				sourceFailures = append(sourceFailures, precompiledParityFailure{section: section.Name, source: feature.Source, reason: "stage: " + err.Error()})
				continue
			}
			if _, sourceErr := runner.Compile(t.Context(), config, feature.DSL, sourcePath); sourceErr != nil {
				sourceFailures = append(sourceFailures, precompiledParityFailure{section: section.Name, source: feature.Source, reason: sourceErr.Error()})
				cleanup()
				continue
			}
			candidates++
			if err := lowerPrecompiledParityFeature(t.Context(), config, feature, sourcePath); err != nil {
				loweringFailures = append(loweringFailures, precompiledParityFailure{section: section.Name, source: feature.Source, reason: err.Error()})
				cleanup()
				continue
			}
			lowered++
			cleanup()
		}
	}
	percentage := 0.0
	if candidates > 0 {
		percentage = float64(lowered) * 100 / float64(candidates)
	}
	t.Logf("precompiled lowering parity: %d/%d source-eligible selftest features (%.1f%%)", lowered, candidates, percentage)
	t.Logf("source-ineligible selftest features (not counted): %d", len(sourceFailures))
	logModifierBlockers(t, loweringFailures)
	logPrecompiledParityFailures(t, "not lowered", loweringFailures)
	logPrecompiledParityFailures(t, "source-ineligible", sourceFailures)
	const loweringParityFloor = 344
	if lowered < loweringParityFloor {
		t.Fatalf("precompiled lowering parity regressed to %d features, below the baseline of %d", lowered, loweringParityFloor)
	}
}

func lowerPrecompiledParityFeature(ctx context.Context, config runner.Config, feature compiler.SelfTestFeature, sourcePath string) error {
	prepared, err := runner.Preflight(ctx, config, feature.DSL, sourcePath)
	if err != nil {
		return fmt.Errorf("preflight: %w", err)
	}
	compiled, err := runner.CompilePreparedForPrecompiledBuild(ctx, config, prepared)
	if err != nil {
		return fmt.Errorf("compile: %w", err)
	}
	if !compiled.PrecompiledKernelEligible() {
		return errors.New("compile: source is not marked precompiled-kernel eligible")
	}
	program, err := generateKernelProgram(feature.DSL, compiled, sourcePath)
	if err != nil {
		return fmt.Errorf("generate: %w", err)
	}
	generated := generatedProgramSource(program, strings.Repeat("a", 64))
	if _, err := parser.ParseFile(token.NewFileSet(), "program_generated.go", generated, parser.AllErrors); err != nil {
		return fmt.Errorf("generated Go syntax: %w", err)
	}
	return nil
}

func logPrecompiledParityFailures(t *testing.T, label string, failures []precompiledParityFailure) {
	t.Helper()
	reasonCounts := make(map[string]int)
	for _, failure := range failures {
		reasonCounts[normalizeParityReason(failure.reason)]++
	}
	reasons := make([]string, 0, len(reasonCounts))
	for reason := range reasonCounts {
		reasons = append(reasons, reason)
	}
	sort.Slice(reasons, func(i, j int) bool {
		if reasonCounts[reasons[i]] != reasonCounts[reasons[j]] {
			return reasonCounts[reasons[i]] > reasonCounts[reasons[j]]
		}
		return reasons[i] < reasons[j]
	})
	if len(reasons) > 20 {
		reasons = reasons[:20]
	}
	for _, reason := range reasons {
		t.Logf("%s (%d): %s", label, reasonCounts[reason], reason)
	}
	examples := failures
	if len(examples) > 8 {
		examples = examples[:8]
	}
	for _, failure := range examples {
		t.Logf("example %s: [%s] %s: %s", label, failure.section, failure.source, normalizeParityReason(failure.reason))
	}
}

func logModifierBlockers(t *testing.T, failures []precompiledParityFailure) {
	t.Helper()
	counts := make(map[string]int)
	for _, failure := range failures {
		reason := normalizeParityReason(failure.reason)
		_, after, found := strings.Cut(reason, "modifiers [")
		if !found {
			continue
		}
		list, _, ok := strings.Cut(after, "]")
		if !ok {
			continue
		}
		for name := range strings.SplitSeq(list, ", ") {
			if name != "" {
				counts[name]++
			}
		}
	}
	if len(counts) == 0 {
		return
	}
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if counts[names[i]] != counts[names[j]] {
			return counts[names[i]] > counts[names[j]]
		}
		return names[i] < names[j]
	})
	parts := make([]string, len(names))
	for index, name := range names {
		parts[index] = fmt.Sprintf("%s (%d)", name, counts[name])
	}
	t.Logf("modifier blockers: %s", strings.Join(parts, ", "))
}

func stagePrecompiledParityFeature(feature compiler.SelfTestFeature) (sourcePath string, cleanup func(), err error) {
	dir, err := os.MkdirTemp("", "nflow-precompiled-parity-")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	for name, content := range feature.Files {
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			cleanup()
			return "", nil, fmt.Errorf("fixture path %q escapes the temporary directory", name)
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			cleanup()
			return "", nil, err
		}
		if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	sourceName := "feature.nflow"
	if base := filepath.Base(filepath.FromSlash(feature.Source)); base != "." && base != string(filepath.Separator) && base != "" {
		sourceName = base
	}
	if len(feature.Files) > 0 {
		sourceName = filepath.Base(filepath.FromSlash(feature.Source))
		sourcePathCandidate := filepath.FromSlash(feature.Source)
		if filepath.IsLocal(sourcePathCandidate) {
			if _, staged := feature.Files[filepath.ToSlash(sourcePathCandidate)]; staged {
				sourceName = sourcePathCandidate
			}
		}
		if sourceName == "." || sourceName == string(filepath.Separator) || sourceName == "" {
			sourceName = "selftest.nflow"
		}
	}
	sourcePath = filepath.Join(dir, sourceName)
	if _, statErr := os.Stat(sourcePath); statErr != nil {
		if err := os.MkdirAll(filepath.Dir(sourcePath), 0o755); err != nil {
			cleanup()
			return "", nil, err
		}
		if err := os.WriteFile(sourcePath, []byte(feature.DSL), 0o600); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	return sourcePath, cleanup, nil
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}

func normalizeParityReason(reason string) string {
	reason = firstLine(reason)
	if temp := os.TempDir(); temp != "" {
		reason = strings.ReplaceAll(reason, temp, "<tmp>")
		reason = strings.ReplaceAll(reason, filepath.ToSlash(temp), "<tmp>")
	}
	reason = precompiledParityTempDirPattern.ReplaceAllString(reason, "nflow-precompiled-parity-*")
	reason = precompiledParityLocationPattern.ReplaceAllString(reason, "")
	return reason
}
