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

var precompiledParityTempDirPattern = regexp.MustCompile(`nflow-precompiled-parity-\d+`)

// TestPrecompiledSelftestLoweringParity reports how many eligible self-test
// features can be lowered to a syntactically valid precompiled Go program.
// Runtime parity for supported scenarios is covered by the focused
// TestRunBuildPrecompiled* tests.
func TestPrecompiledSelftestLoweringParity(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled selftest parity sweep in short mode")
	}
	discoveryBundles := native.SelftestBundles()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	var sections []compiler.SelfTestSection
	for _, bundle := range discoveryBundles {
		sections = append(sections, bundle.AllSelfTests()...)
	}

	type parityFailure struct {
		section string
		source  string
		reason  string
	}
	var failures []parityFailure
	candidates := 0
	lowered := 0
	for _, section := range sections {
		for _, feature := range section.Features {
			if feature.DiscoveryError != "" || feature.Skip != "" || feature.ExpectCompileError != "" || strings.TrimSpace(feature.DSL) == "" {
				continue
			}
			candidates++
			if err := lowerPrecompiledParityFeature(t.Context(), config, feature); err != nil {
				failures = append(failures, parityFailure{section: section.Name, source: feature.Source, reason: err.Error()})
				continue
			}
			lowered++
		}
	}
	percentage := 0.0
	if candidates > 0 {
		percentage = float64(lowered) * 100 / float64(candidates)
	}
	t.Logf("precompiled lowering parity: %d/%d eligible selftest features (%.1f%%)", lowered, candidates, percentage)

	reasonCounts := make(map[string]int)
	for _, failure := range failures {
		reason := normalizeParityReason(failure.reason)
		reasonCounts[reason]++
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
		t.Logf("not lowered (%d): %s", reasonCounts[reason], reason)
	}
	firstFailures := failures
	if len(firstFailures) > 8 {
		firstFailures = firstFailures[:8]
	}
	for _, failure := range firstFailures {
		t.Logf("example not lowered: [%s] %s: %s", failure.section, failure.source, normalizeParityReason(failure.reason))
	}
	const loweringParityFloor = 26
	if lowered < loweringParityFloor {
		t.Fatalf("precompiled lowering parity regressed to %d features, below the baseline of %d", lowered, loweringParityFloor)
	}
}

func lowerPrecompiledParityFeature(ctx context.Context, config runner.Config, feature compiler.SelfTestFeature) error {
	sourcePath, cleanup, err := stagePrecompiledParityFeature(feature)
	if err != nil {
		return fmt.Errorf("stage: %w", err)
	}
	defer cleanup()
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
	return reason
}
