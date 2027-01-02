package builder

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"hash"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nexssp/kernel/xfs"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"

	"github.com/nexssp/flow/compiler"
	goactionscodegen "github.com/nexssp/flow/extensions/goactions/codegen"
	"github.com/nexssp/flow/extensions/require"
)

const defaultGoCommandTimeout = 10 * time.Minute

const defaultAdapterDirectory = "nexssflow"

const maxCapturedOutputBytes = 8 * 1024

// HarnessEnv marks a process as running inside an external-module harness.
const (
	HarnessEnv            = "NFLOW_HARNESS"
	harnessOptionsFileEnv = "NFLOW_HARNESS_REQUIRE_OPTIONS_FILE"
	// HarnessFallbackExitCode is reserved for thin-harness refusal; workflow
	// execution must not return it because the CLI treats it as a retry request.
	HarnessFallbackExitCode = 125
	harnessEnv              = HarnessEnv
)

type harnessMode string

const (
	harnessModeThin harnessMode = "thin"
	harnessModeCLI  harnessMode = "cli"
)

func EnsureHarness(reqs []require.Requirement, flowPath ...string) (string, error) {
	return EnsureHarnessContext(context.Background(), reqs, flowPath...)
}

func EnsureHarnessContext(ctx context.Context, reqs []require.Requirement, flowPath ...string) (string, error) {
	return ensureHarnessContext(ctx, harnessModeCLI, reqs, flowPath...)
}

// EnsureThinHarnessContext builds the optimized runner for supported run invocations only.
func EnsureThinHarnessContext(ctx context.Context, reqs []require.Requirement, flowPath ...string) (string, error) {
	return ensureHarnessContext(ctx, harnessModeThin, reqs, flowPath...)
}

// EnsureThinHarnessContextWithRequirements also returns requirements discovered
// in explicitly imported bundle source modules for runtime bundle construction.
func EnsureThinHarnessContextWithRequirements(ctx context.Context, reqs []require.Requirement, flowPath ...string) (string, []require.Requirement, error) {
	return ensureHarnessContextWithRequirements(ctx, harnessModeThin, reqs, flowPath...)
}

// EnsureHarnessCLIContext builds the compatibility harness that delegates to
// the full CLI. It is used when the thin runner cannot preserve CLI semantics.
func EnsureHarnessCLIContext(ctx context.Context, reqs []require.Requirement, flowPath ...string) (string, error) {
	return ensureHarnessContext(ctx, harnessModeCLI, reqs, flowPath...)
}

// EnsureHarnessCLIContextWithRequirements also returns requirements discovered
// in explicitly imported bundle source modules for runtime bundle construction.
func EnsureHarnessCLIContextWithRequirements(ctx context.Context, reqs []require.Requirement, flowPath ...string) (string, []require.Requirement, error) {
	return ensureHarnessContextWithRequirements(ctx, harnessModeCLI, reqs, flowPath...)
}

func ensureHarnessContext(ctx context.Context, mode harnessMode, reqs []require.Requirement, flowPath ...string) (string, error) {
	bin, err := ensureHarnessContextWithGraph(ctx, mode, reqs, nil, flowPath...)
	return bin, err
}

func ensureHarnessContextWithRequirements(ctx context.Context, mode harnessMode, reqs []require.Requirement, flowPath ...string) (string, []require.Requirement, error) {
	var expanded []require.Requirement
	bin, err := ensureHarnessContextWithGraph(ctx, mode, reqs, &expanded, flowPath...)
	return bin, expanded, err
}

type harnessBuildPlan struct {
	driverRoot    string
	driverVersion string
	goworkPath    string
	flowDir       string
	external      []require.Requirement
	usedNative    []nativeBundleInfo
	goActions     goactionscodegen.Generated
	goBuildConfig string
}

func ensureHarnessContextWithGraph(ctx context.Context, mode harnessMode, reqs []require.Requirement, expanded *[]require.Requirement, flowPath ...string) (string, error) {
	prepareStart := time.Now()
	plan, err := prepareHarnessBuildPlan(ctx, reqs, expanded, flowPath...)
	if err != nil {
		return "", err
	}
	key := harnessKeyWithGoActions(
		harnessKeyForDriverWithBuildConfig(plan.external, plan.goworkPath, plan.driverRoot, plan.driverVersion, plan.goBuildConfig, plan.flowDir, plan.usedNative...),
		plan.goActions.Files,
	) + "-" + string(mode)
	return ensureHarnessRunner(ctx, plan, key, mode, time.Since(prepareStart))
}

func prepareHarnessBuildPlan(ctx context.Context, reqs []require.Requirement, expanded *[]require.Requirement, flowPath ...string) (harnessBuildPlan, error) {
	external := filterExternalRequires(reqs)
	if len(flowPath) == 0 {
		if len(external) == 0 {
			return harnessBuildPlan{}, errors.New("harness: no external modules to link")
		}
		return harnessBuildPlan{}, errors.New("harness: missing flow path")
	}

	flowFile := flowPath[0]
	plan := harnessBuildPlan{flowDir: flowDirectory(flowFile)}
	plan.driverRoot, plan.driverVersion = resolveDriverInfoForSource(plan.flowDir)
	if err := validateDriverInfo(plan.driverRoot, plan.driverVersion); err != nil {
		return harnessBuildPlan{}, err
	}
	plan.goworkPath = findGoWork(plan.flowDir)
	sources, allRequirements, err := buildHarnessSourceGraph(ctx, flowPath, reqs, plan.driverRoot, plan.driverVersion, plan.goworkPath, plan.flowDir)
	if err != nil {
		return harnessBuildPlan{}, err
	}
	plan.goActions, err = goActionsForRoot(sources, flowFile)
	if err != nil {
		return harnessBuildPlan{}, err
	}
	if expanded != nil {
		*expanded = append([]require.Requirement(nil), allRequirements...)
	}

	external = filterExternalRequires(allRequirements)
	if len(external) == 0 && len(plan.goActions.Files) == 0 {
		return harnessBuildPlan{}, errors.New("harness: no external modules to link")
	}
	resolved, err := resolveRequirementPackagesWithContext(ctx, external, plan.driverRoot, plan.driverVersion, plan.goworkPath, plan.flowDir)
	if err != nil {
		return harnessBuildPlan{}, err
	}
	plan.external = resolved
	if validateErr := validateGoActionImports(plan.goActions, harnessGoMod(plan.driverRoot, plan.driverVersion, plan.goworkPath, plan.external, plan.flowDir)); validateErr != nil {
		return harnessBuildPlan{}, validateErr
	}
	plan.usedNative, err = nativeBundlesForSources(sources, allRequirements, false)
	if err != nil {
		return harnessBuildPlan{}, fmt.Errorf("harness: bundle plan: %w", err)
	}
	plan.goBuildConfig, err = goBuildConfigFingerprint(ctx)
	if err != nil {
		return harnessBuildPlan{}, err
	}
	return plan, nil
}

func ensureHarnessRunner(ctx context.Context, plan harnessBuildPlan, key string, mode harnessMode, prepareDuration time.Duration) (string, error) {
	dir, err := harnessCacheDir(key)
	if err != nil {
		return "", err
	}
	bin := filepath.Join(dir, harnessRunnerName())
	if cachedHarnessRunner(bin, key, mode, prepareDuration) {
		return bin, nil
	}

	unlock, err := acquireHarnessLock(ctx, dir)
	if err != nil {
		return "", err
	}
	defer unlock()

	// A concurrent cache eviction may have removed the entry directory while
	// this process was waiting for its lock. Recreate it before building.
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("harness: cache dir: %w", err)
	}
	if cachedHarnessRunner(bin, key, mode, prepareDuration) {
		return bin, nil
	}
	return buildAndInstallHarnessRunner(ctx, plan, dir, bin, key, mode, prepareDuration)
}

func buildAndInstallHarnessRunner(ctx context.Context, plan harnessBuildPlan, dir, bin, key string, mode harnessMode, prepareDuration time.Duration) (string, error) {
	logHarnessPreparation(plan.external, plan.flowDir)
	buildDir, err := os.MkdirTemp("", "nflow-harness-")
	if err != nil {
		return "", fmt.Errorf("harness: temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(buildDir) }()

	buildStart := time.Now()
	if writeErr := writeHarnessWithGeneratedGoActions(buildDir, plan.driverRoot, plan.driverVersion, plan.goworkPath, plan.usedNative, plan.external, mode, plan.goActions, plan.flowDir); writeErr != nil {
		return "", writeErr
	}
	tmp := bin + ".tmp." + strconv.Itoa(os.Getpid())
	buildStep := startProgress(fmt.Sprintf("🔨 nflow: resolving dependencies and compiling runner binary [%s]", key[:8]))
	if err = retainDriverRequirements(ctx, buildDir, plan.driverRoot); err != nil {
		buildStep.Complete("failed")
		return "", err
	}
	harnessLdflags := "-s -w"
	if plan.driverRoot != "" {
		harnessLdflags += " -X " + strconv.Quote("github.com/nexssp/flow/builder.harnessDriverRoot="+plan.driverRoot)
	} else if usableDriverVersion(plan.driverVersion) {
		harnessLdflags += " -X " + strconv.Quote("github.com/nexssp/flow/builder.Version="+plan.driverVersion)
	}
	buildErr := runGoContext(ctx, buildDir, "build", "-p="+strconv.Itoa(goBuildParallelism()), "-mod=mod", "-trimpath", "-buildvcs=false", "-ldflags="+harnessLdflags, "-o", tmp, ".")
	if buildErr != nil {
		buildStep.Complete("failed")
		return "", explainBuildError(buildErr, plan.external)
	}
	buildStep.Complete("done")

	if err = os.Rename(tmp, bin); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("harness: install: %w", err)
	}
	touchHarnessCacheEntry(bin)
	pruneHarnessCacheAfterInstall(dir)
	fmt.Fprintf(os.Stderr, "✓ nflow: runner ready\n")
	reportHarnessTiming(mode, key, prepareDuration, time.Since(buildStart), false)
	return bin, nil
}

// cachedHarnessRunner reports whether a complete cached runner exists,
// refreshes its LRU timestamp, and emits the cache-hit message and timing.
func cachedHarnessRunner(bin, key string, mode harnessMode, prepareDuration time.Duration) bool {
	if _, err := os.Stat(bin); err != nil {
		return false
	}
	touchHarnessCacheEntry(bin)
	fmt.Fprint(os.Stderr, cachedHarnessMessage(key, mode))
	reportHarnessTiming(mode, key, prepareDuration, 0, true)
	return true
}

func pruneHarnessCacheAfterInstall(dir string) {
	removed, freed, err := pruneHarnessCache(harnessCacheRoot(), harnessCacheMaxBytes(), filepath.Base(dir))
	if err != nil {
		slog.Warn("harness: cache pruning failed", "error", err)
		return
	}
	if removed > 0 {
		fmt.Fprintf(os.Stderr, "🧹 nflow: removed %d cached runner(s), freed %s\n", removed, humanBytes(freed))
	}
}

func cachedHarnessMessage(key string, mode harnessMode) string {
	return fmt.Sprintf("⚡ nflow: using cached runner [%s:%s]\n", key[:8], mode)
}

func reportHarnessTiming(mode harnessMode, key string, prepare, build time.Duration, cacheHit bool) {
	if os.Getenv("NFLOW_HARNESS_TIMINGS") != "1" {
		return
	}
	fmt.Fprintf(os.Stderr,
		"nflow_harness_timing mode=%s key=%s prepare_and_resolve=%s build=%s phase_sum=%s cache_hit=%t\n",
		mode, key, prepare, build, prepare+build, cacheHit,
	)
}

func logHarnessPreparation(external []require.Requirement, baseDir string) {
	fmt.Fprintf(os.Stderr, "📦 nflow: preparing harness for %d external module(s)\n", len(external))
	for i := range external {
		r := &external[i]
		switch {
		case r.IsLoose:
			fmt.Fprintf(os.Stderr, "   • loose package: %s (auto-bundling as %s)\n", displayHarnessPath(r.LocalPath, baseDir), r.LooseID)
		case r.IsLocal():
			fmt.Fprintf(os.Stderr, "   • local module: %s (root: %s)\n", r.Import, r.ModuleRoot)
		case r.Version == "" && r.ModulePath != "":
			fmt.Fprintf(os.Stderr, "   • same-module package: %s (module: %s)\n", r.PackagePath, r.ModulePath)
		default:
			fmt.Fprintf(os.Stderr, "   • remote module: %s@%s\n", r.Import, r.Version)
		}
	}
}

func displayHarnessPath(value, baseDir string) string {
	if value == "" {
		return value
	}
	if baseDir == "" {
		var err error
		baseDir, err = os.Getwd()
		if err != nil {
			return value
		}
	}
	relative, err := filepath.Rel(baseDir, value)
	if err != nil {
		return value
	}
	return relative
}

func retainDriverRequirements(ctx context.Context, buildDir, driverRoot string) error {
	if driverRoot == "" {
		return nil
	}
	driverRequirements, err := readModuleRequirements(filepath.Join(driverRoot, "go.mod"))
	if err != nil {
		return fmt.Errorf("harness: read driver go.mod: %w", err)
	}
	harnessRequirements, err := readModuleRequirements(filepath.Join(buildDir, "go.mod"))
	if err != nil {
		return fmt.Errorf("harness: read generated go.mod: %w", err)
	}
	retained := requirementsToRetain(driverRequirements, harnessRequirements)
	if len(retained) == 0 {
		// writeRequires already places the driver's requirements in the generated
		// go.mod. Without a tidy pass there is nothing to restore or download.
		return nil
	}
	editArgs := make([]string, 0, 2+len(retained))
	editArgs = append(editArgs, "mod", "edit")
	for _, requirement := range retained {
		editArgs = append(editArgs, "-require="+requirement.path+"@"+requirement.version)
	}
	if err := runGoContext(ctx, buildDir, editArgs...); err != nil {
		return fmt.Errorf("harness: retain %d driver module dependencies: %w", len(retained), err)
	}
	if err := runGoContext(ctx, buildDir, "mod", "download"); err != nil {
		return fmt.Errorf("harness: download driver module dependencies: %w", err)
	}
	return nil
}

func requirementsToRetain(driverRequirements, harnessRequirements []moduleRequirement) []moduleRequirement {
	present := make(map[string]string, len(harnessRequirements))
	for _, requirement := range harnessRequirements {
		present[requirement.path] = requirement.version
	}

	var retained []moduleRequirement
	for _, requirement := range driverRequirements {
		// Driver requirements are lower bounds, not forced downgrades of dependencies selected by an external bundle through Go's MVS.
		selected := present[requirement.path]
		if requirement.path == flowRootModulePath || (selected != "" && semver.Compare(selected, requirement.version) >= 0) {
			continue
		}
		retained = append(retained, requirement)
		present[requirement.path] = requirement.version
	}
	return retained
}

func acquireHarnessLock(ctx context.Context, dir string) (func(), error) {
	return acquireHarnessLockWithBusyObserver(ctx, dir, nil)
}

// acquireHarnessLockWithBusyObserver lets tests synchronize on actual lock contention.
func acquireHarnessLockWithBusyObserver(ctx context.Context, dir string, onBusy func()) (func(), error) {
	lockPath := harnessLockPath(dir)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := openHarnessLockFile(lockPath)
	if err != nil {
		return nil, err
	}

	const pollInterval = 25 * time.Millisecond
	for {
		if ctxErr := ctx.Err(); ctxErr != nil {
			_ = file.Close()
			return nil, ctxErr
		}
		unlockFile, supported, lockErr := lockHarnessFile(file)
		if !supported {
			_ = file.Close()
			return nil, fmt.Errorf("harness: lock %s: advisory locks are unsupported", lockPath)
		}
		if lockErr == nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				unlockFile()
				_ = file.Close()
				return nil, ctxErr
			}
			if !sameHarnessLockFile(file, lockPath) {
				unlockFile()
				_ = file.Close()
				return nil, fmt.Errorf("harness: lock path changed while acquiring %s", lockPath)
			}
			if _, err = file.Seek(0, io.SeekStart); err == nil {
				err = file.Truncate(0)
			}
			if err == nil {
				_, err = fmt.Fprintf(file, "%d\n", os.Getpid())
			}
			if err == nil {
				err = file.Sync()
			}
			if err != nil {
				unlockFile()
				_ = file.Close()
				return nil, fmt.Errorf("harness: write lock %s: %w", lockPath, err)
			}
			if err := ctx.Err(); err != nil {
				unlockFile()
				_ = file.Close()
				return nil, err
			}
			var unlockOnce sync.Once
			return func() {
				unlockOnce.Do(func() {
					unlockFile()
					_ = file.Close()
				})
			}, nil
		}
		if !harnessLockBusy(lockErr) {
			_ = file.Close()
			return nil, fmt.Errorf("harness: lock %s: %w", lockPath, lockErr)
		}
		if onBusy != nil {
			onBusy()
		}

		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			_ = file.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func openHarnessLockFile(lockPath string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("harness: create lock directory %s: %w", filepath.Dir(lockPath), err)
	}
	file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("harness: open lock %s: %w", lockPath, err)
	}
	return file, nil
}

func sameHarnessLockFile(file *os.File, lockPath string) bool {
	lockedInfo, err := file.Stat()
	if err != nil {
		return false
	}
	pathInfo, err := os.Stat(lockPath)
	return err == nil && os.SameFile(lockedInfo, pathInfo)
}

func flowDirectory(path string) string {
	if path == "" {
		if cwd, err := os.Getwd(); err == nil {
			return cwd
		}
		return "."
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Dir(path)
	}
	info, err := os.Stat(abs)
	if err == nil && info.IsDir() {
		return abs
	}
	return filepath.Dir(abs)
}

func filterExternalRequires(reqs []require.Requirement) []require.Requirement {
	return filterRequirements(reqs, func(r *require.Requirement) bool {
		return require.IsRegisteredInProcessRequirement(*r)
	})
}

// filterRequirements removes skipped declarations and deduplicates the rest by
// import, version, and alias while preserving their original order.
func filterRequirements(reqs []require.Requirement, skip func(*require.Requirement) bool) []require.Requirement {
	out := make([]require.Requirement, 0, len(reqs))
	seen := make(map[string]bool, len(reqs))
	for i := range reqs {
		r := &reqs[i]
		if skip != nil && skip(r) {
			continue
		}

		key := r.Import + "@" + r.Version
		if r.Alias != "" {
			key += "#" + r.Alias
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, *r)
	}
	return out
}

func ExecHarness(bin string, args []string) int {
	return ExecHarnessContext(context.Background(), bin, args)
}

func ExecHarnessContext(ctx context.Context, bin string, args []string) int {
	requirements, err := requirementsFromHarnessArgs(ctx, args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "harness: inspect runtime requirements: %v\n", err)
		return 1
	}
	return ExecHarnessWithRequirementsContext(ctx, bin, args, requirements)
}

// ExecHarnessWithRequirementsContext executes a cached harness with the
// current source's @require options. Options are invocation data, not build
// inputs, so callers must pass the requirements discovered for this run.
func ExecHarnessWithRequirementsContext(ctx context.Context, bin string, args []string, requirements []require.Requirement) int {
	return runHarnessWithRequirementsContext(ctx, bin, args, requirements, os.Stdin, os.Stdout, os.Stderr, true)
}

// RunHarnessWithRequirementsContext executes a cached harness with explicit
// standard streams and the current source's @require options.
func RunHarnessWithRequirementsContext(ctx context.Context, bin string, args []string, requirements []require.Requirement, stdin io.Reader, stdout, stderr io.Writer) int {
	return runHarnessWithRequirementsContext(ctx, bin, args, requirements, stdin, stdout, stderr, false)
}

type harnessRuntimeRequirement struct {
	Import           string            `json:"import"`
	Version          string            `json:"version,omitempty"`
	Alias            string            `json:"alias,omitempty"`
	PackagePath      string            `json:"package_path,omitempty"`
	SourceModuleRoot string            `json:"source_module_root,omitempty"`
	Bundle           string            `json:"bundle"`
	Options          map[string]string `json:"options"`
}

func runtimeRequirements(reqs []require.Requirement) ([]harnessRuntimeRequirement, error) {
	entries := make([]harnessRuntimeRequirement, 0, len(reqs))
	byDeclaration := make(map[string]harnessRuntimeRequirement, len(reqs))
	nativeByBundle := make(map[string]harnessRuntimeRequirement, len(reqs))
	for i := range reqs {
		r := &reqs[i]
		entry := harnessRuntimeRequirement{
			Import: r.Import, Version: r.Version, Alias: r.Alias, PackagePath: r.PackagePath,
			SourceModuleRoot: r.SourceModuleRoot,
			Bundle:           require.NormalizeID(r.Import), Options: r.Options,
		}
		declarationKey := r.Import + "\x00" + r.Version + "\x00" + r.Alias
		if previous, ok := byDeclaration[declarationKey]; ok {
			if !maps.Equal(previous.Options, entry.Options) {
				return nil, fmt.Errorf("conflicting @require options for %q across one harness invocation", r.Import)
			}
			continue
		}
		if _, native := compiler.Lookup(entry.Bundle); native {
			if previous, ok := nativeByBundle[entry.Bundle]; ok && (!maps.Equal(previous.Options, entry.Options) || previous.Alias != entry.Alias) {
				return nil, fmt.Errorf("conflicting @require declarations resolve to native bundle %q across one harness invocation", entry.Bundle)
			}
			nativeByBundle[entry.Bundle] = entry
		}
		byDeclaration[declarationKey] = entry
		entries = append(entries, entry)
	}
	return entries, nil
}

func requirementsFromHarnessArgs(ctx context.Context, args []string) ([]require.Requirement, error) {
	if len(args) <= 1 {
		return nil, nil
	}
	var paths []string
	seen := make(map[string]struct{})
	add := func(path string) {
		absolute, err := filepath.Abs(path)
		if err != nil {
			absolute = filepath.Clean(path)
		}
		if _, ok := seen[absolute]; ok {
			return
		}
		seen[absolute] = struct{}{}
		paths = append(paths, absolute)
	}
	for _, arg := range args[1:] {
		if strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "{") {
			continue
		}
		info, err := os.Stat(arg)
		if err != nil {
			continue
		}
		if info.IsDir() {
			err := filepath.WalkDir(arg, func(path string, entry fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if entry.IsDir() {
					switch entry.Name() {
					case ".git", ".flow-state", "node_modules":
						return fs.SkipDir
					}
					return nil
				}
				if filepath.Ext(path) == ".nflow" {
					add(path)
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			continue
		}
		if filepath.Ext(arg) == ".nflow" {
			add(arg)
		}
	}
	sort.Strings(paths)
	var requirements []require.Requirement
	for _, path := range paths {
		found, err := SourceRequires(ctx, path)
		if err != nil {
			return nil, err
		}
		requirements = append(requirements, found...)
	}
	return requirements, nil
}

func runHarnessWithRequirementsContext(ctx context.Context, bin string, args []string, requirements []require.Requirement, stdin io.Reader, stdout, stderr io.Writer, showProgress bool) int {
	if stdin == nil {
		stdin = os.Stdin
	}
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	runtimeConfig, err := runtimeRequirements(requirements)
	if err != nil {
		fmt.Fprintf(stderr, "harness: %v\n", err)
		return 1
	}
	options, err := json.Marshal(runtimeConfig)
	if err != nil {
		fmt.Fprintf(stderr, "harness: encode runtime requirements: %v\n", err)
		return 1
	}
	optionsFile, err := os.CreateTemp("", "nflow-harness-options-*.json")
	if err != nil {
		fmt.Fprintf(stderr, "harness: create runtime requirements file: %v\n", err)
		return 1
	}
	optionsPath := optionsFile.Name()
	defer func() { _ = os.Remove(optionsPath) }()
	if _, writeErr := optionsFile.Write(options); writeErr != nil {
		_ = optionsFile.Close()
		fmt.Fprintf(stderr, "harness: write runtime requirements file: %v\n", writeErr)
		return 1
	}
	if closeErr := optionsFile.Close(); closeErr != nil {
		fmt.Fprintf(stderr, "harness: close runtime requirements file: %v\n", closeErr)
		return 1
	}

	quiet := false
	for _, a := range args {
		if a == "--json" || a == "--quiet" {
			quiet = true
			break
		}
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = append(os.Environ(), harnessEnv+"=1", harnessOptionsFileEnv+"="+optionsPath)
	if externalPrecompiledBuild(ctx) {
		cmd.Env = append(cmd.Env, ExternalPrecompiledEnv+"=1")
	}

	var harnessStep *progressTracker
	if showProgress && !quiet {
		harnessStep = startProgress("▶ nflow: harness")
	}

	if startErr := cmd.Start(); startErr != nil {
		if harnessStep != nil {
			harnessStep.Complete("failed")
		}
		fmt.Fprintf(stderr, "harness: exec: %v\n", startErr)
		return 1
	}
	if harnessStep != nil {
		harnessStep.Complete("running")
	}

	err = cmd.Wait()
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return exit.ExitCode()
		}
		fmt.Fprintf(stderr, "harness: exec: %v\n", err)
		return 1
	}
	return 0
}

func harnessKey(reqs []require.Requirement, goworkPath string, usedNative ...nativeBundleInfo) string {
	driverRoot, driverVersion := resolveDriverInfo()
	return harnessKeyForDriver(reqs, goworkPath, driverRoot, driverVersion, usedNative...)
}

func harnessKeyForDriver(reqs []require.Requirement, goworkPath, driverRoot, driverVersion string, usedNative ...nativeBundleInfo) string {
	return harnessKeyForDriverWithBuildConfig(reqs, goworkPath, driverRoot, driverVersion, "", "", usedNative...)
}

var harnessGoBuildConfigFields = []string{
	"GOVERSION", "GOROOT", "GOTOOLDIR", "GOTOOLCHAIN",
	"GOOS", "GOARCH", "GOAMD64", "GOARM64", "GO386", "GOARM", "GOMIPS", "GOMIPS64", "GOPPC64", "GOWASM", "GOFIPS140",
	"CGO_ENABLED", "GOFLAGS", "GOEXPERIMENT", "CC", "CXX", "CGO_CFLAGS", "CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_LDFLAGS", "PKG_CONFIG",
}

func goBuildConfigFingerprint(ctx context.Context) (string, error) {
	return goBuildConfigFingerprintWithRunner(ctx, runGoOutputContext)
}

func goBuildConfigFingerprintWithRunner(ctx context.Context, runGo goOutputRunner) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cacheKey, cacheable := goBuildConfigCacheKey()
	if cacheable {
		if fingerprint, ok := readCachedGoBuildConfig(cacheKey); ok {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			return fingerprint, nil
		}
	}
	args := append([]string{"env", "-json"}, harnessGoBuildConfigFields...)
	data, err := runGo(ctx, os.TempDir(), args...)
	if err != nil {
		return "", fmt.Errorf("harness: inspect Go build configuration: %w", err)
	}
	var values map[string]string
	if err := json.Unmarshal(data, &values); err != nil {
		return "", fmt.Errorf("harness: decode Go build configuration: %w", err)
	}
	if values == nil {
		return "", errors.New("harness: Go build configuration was empty")
	}
	fingerprint := fingerprintGoBuildConfig(values)
	if cacheable && ctx.Err() == nil {
		writeCachedGoBuildConfig(cacheKey, fingerprint)
	}
	return fingerprint, nil
}

func goBuildConfigCacheKey() (string, bool) {
	environmentKey, ok := goCommandEnvironmentKey()
	if !ok {
		return "", false
	}
	h := sha256.New()
	fmt.Fprintln(h, "nflow-go-build-config-cache-v1")
	fmt.Fprintln(h, environmentKey)
	for _, field := range harnessGoBuildConfigFields {
		fmt.Fprintln(h, field)
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

func fingerprintGoBuildConfig(values map[string]string) string {
	h := sha256.New()
	for _, name := range harnessGoBuildConfigFields {
		// Go toolchains may omit environment variables they do not support.
		fmt.Fprintf(h, "%s=%q\n", name, values[name])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func harnessKeyForDriverWithBuildConfig(reqs []require.Requirement, goworkPath, driverRoot, driverVersion, goBuildConfig, sourceDir string, usedNative ...nativeBundleInfo) string {
	sorted := append([]require.Requirement(nil), reqs...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Import != sorted[j].Import {
			return sorted[i].Import < sorted[j].Import
		}
		if sorted[i].Version != sorted[j].Version {
			return sorted[i].Version < sorted[j].Version
		}
		return sorted[i].PackagePath < sorted[j].PackagePath
	})

	h := sha256.New()
	fmt.Fprintln(h, "resolver=go-package-provider-v1")
	fmt.Fprintln(h, "harness-binary=2")
	fingerprintedRoots := make(map[string]struct{}, len(sorted)+1)
	for i := range sorted {
		r := &sorted[i]
		fmt.Fprintf(h, "%s@%s\n", r.Import, r.Version)
		fmt.Fprintf(h, "  package=%s\n  provider=%s@%s\n", r.PackagePath, r.ModulePath, r.ResolvedVersion)
		if r.Alias != "" {
			fmt.Fprintf(h, "  as=%s\n", r.Alias)
		}
		if r.IsLocal() {
			// Hash the provider selected by @require, not just its bundle package.
			// Sibling packages and module metadata are inputs to the same build.
			root := r.ModuleRoot
			if r.IsLoose || root == "" {
				root = r.LocalPath
			}
			root = normalizedModuleRoot(root)
			fmt.Fprintf(h, "  fingerprint=%s\n", moduleSourceFingerprint(root))
			if root != "" {
				fingerprintedRoots[root] = struct{}{}
			}
		}
	}
	native := append([]nativeBundleInfo(nil), usedNative...)
	sort.Slice(native, func(i, j int) bool {
		if native[i].id != native[j].id {
			return native[i].id < native[j].id
		}
		return native[i].pkg < native[j].pkg
	})
	for i := range native {
		fmt.Fprintf(h, "native=%s package=%s\n", native[i].id, native[i].pkg)
	}
	fmt.Fprintf(h, "go=%s\n", runtime.Version())
	fmt.Fprintf(h, "go_build_config=%s\n", goBuildConfig)
	fmt.Fprintf(h, "nflow=%s\n", Version)
	fmt.Fprintf(h, "driver_version=%s\n", driverVersion)
	if driverRoot != "" {
		driverRoot = normalizedModuleRoot(driverRoot)
		fmt.Fprintf(h, "driver_root=%s\n", driverRoot)
		fmt.Fprintf(h, "driver_source=%s\n", moduleSourceFingerprint(driverRoot))
		fingerprintedRoots[driverRoot] = struct{}{}
	}
	if _, sourceRoot := currentModuleRequirement(sourceDir, sorted); sourceRoot != "" {
		sourceRoot = normalizedModuleRoot(sourceRoot)
		if _, alreadyFingerprinted := fingerprintedRoots[sourceRoot]; !alreadyFingerprinted {
			fmt.Fprintf(h, "source_module=%s\n", sourceRoot)
			fmt.Fprintf(h, "source_module_source=%s\n", moduleSourceFingerprint(sourceRoot))
		}
	}

	if goworkPath != "" {
		fmt.Fprintf(h, "gowork=%s\n", goworkPath)
		if data, err := os.ReadFile(goworkPath); err == nil {
			sum := sha256.Sum256(data)
			fmt.Fprintf(h, "gowork_sum=%s\n", hex.EncodeToString(sum[:8]))
		}
		gw := parseGoWork(goworkPath)
		// Replacement-only modules are build inputs too, including transitive
		// dependencies that are not selected directly by an @require directive.
		dirs := append([]string(nil), gw.useDirs...)
		dirs = append(dirs, gw.localReplaceDirs...)
		sort.Strings(dirs)
		for _, dir := range slices.Compact(dirs) {
			fmt.Fprintf(h, "gowork_mod=%s:%s\n", dir, moduleSourceFingerprint(dir))
		}
	}

	return hex.EncodeToString(h.Sum(nil))[:16]
}

func harnessKeyWithGoActions(base string, files []goactionscodegen.File) string {
	if len(files) == 0 {
		return base
	}
	h := sha256.New()
	fmt.Fprintln(h, "nflow-harness-go-actions-v1")
	fmt.Fprintln(h, base)
	fmt.Fprintln(h, generatedActionsIdentity(files))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func isModuleBuildInput(rel string) bool {
	name := filepath.Base(rel)
	if name == "go.mod" || name == "go.sum" || name == "go.work" || name == "go.work.sum" {
		return true
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".go":
		return !strings.HasSuffix(name, "_test.go")
	case ".c", ".cc", ".cpp", ".cxx", ".m", ".mm", ".h", ".hh", ".hpp", ".hxx", ".f", ".for", ".f90", ".s", ".syso", ".swig", ".swigcxx":
		return true
	default:
		return false
	}
}

func isModulePackageGoSource(rel string) bool {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for _, directory := range parts[:len(parts)-1] {
		if directory == "testdata" || strings.HasPrefix(directory, ".") || strings.HasPrefix(directory, "_") {
			return false
		}
	}
	name := parts[len(parts)-1]
	return !strings.HasPrefix(name, ".") && !strings.HasPrefix(name, "_")
}

func goEmbedPatterns(filename string, source []byte) ([]string, error) {
	if !bytes.Contains(source, []byte("//go:embed")) {
		return nil, nil
	}
	parsed, err := parser.ParseFile(token.NewFileSet(), filename, source, parser.ParseComments|parser.AllErrors)
	if err != nil {
		return nil, err
	}
	var patterns []string
	for _, group := range parsed.Comments {
		for _, comment := range group.List {
			text := strings.TrimSpace(comment.Text)
			if !strings.HasPrefix(text, "//go:embed") {
				continue
			}
			rest := strings.TrimPrefix(text, "//go:embed")
			if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
				continue
			}
			parsedPatterns, parseErr := parseGoEmbedPatterns(rest)
			if parseErr != nil {
				return nil, fmt.Errorf("%s: %w", filename, parseErr)
			}
			patterns = append(patterns, parsedPatterns...)
		}
	}
	return patterns, nil
}

func parseGoEmbedPatterns(input string) ([]string, error) {
	var patterns []string
	for input = strings.TrimLeft(input, " \t"); input != ""; input = strings.TrimLeft(input, " \t") {
		var pattern string
		if input[0] == '"' || input[0] == '`' {
			quote := input[0]
			end := 1
			for end < len(input) {
				if quote == '"' && input[end] == '\\' {
					end += 2
					continue
				}
				if input[end] == quote {
					break
				}
				end++
			}
			if end >= len(input) {
				return nil, errors.New("unterminated quoted //go:embed pattern")
			}
			var err error
			pattern, err = strconv.Unquote(input[:end+1])
			if err != nil {
				return nil, fmt.Errorf("invalid quoted //go:embed pattern: %w", err)
			}
			input = input[end+1:]
		} else {
			end := strings.IndexAny(input, " \t")
			if end < 0 {
				pattern, input = input, ""
			} else {
				pattern, input = input[:end], input[end:]
			}
		}
		if pattern == "" {
			return nil, errors.New("empty //go:embed pattern")
		}
		patterns = append(patterns, pattern)
	}
	if len(patterns) == 0 {
		return nil, errors.New("//go:embed directive has no patterns")
	}
	return patterns, nil
}

func embeddedModuleFiles(packageDir string, patterns []string, scan *moduleScan) ([]string, error) {
	included := make(map[string]struct{})
	for _, rawPattern := range patterns {
		matched, err := embeddedFilesForPattern(packageDir, rawPattern, scan)
		if err != nil {
			return nil, err
		}
		if len(matched) == 0 {
			return nil, fmt.Errorf("//go:embed pattern %q matched no build input", rawPattern)
		}
		for file := range matched {
			included[file] = struct{}{}
		}
	}
	result := make([]string, 0, len(included))
	for file := range included {
		result = append(result, file)
	}
	return result, nil
}

func embeddedFilesForPattern(packageDir, rawPattern string, scan *moduleScan) (map[string]struct{}, error) {
	includeHidden := strings.HasPrefix(rawPattern, "all:")
	pattern := strings.TrimPrefix(rawPattern, "all:")
	if !fs.ValidPath(pattern) {
		return nil, fmt.Errorf("invalid //go:embed pattern %q", rawPattern)
	}
	for directory := range scan.skippedDirectories {
		rel, ok := relativeModulePath(packageDir, directory)
		if ok && (includeHidden || !modulePathHasHiddenComponent(rel)) && embedPatternMayContainDirectory(pattern, rel) {
			return nil, fmt.Errorf("//go:embed pattern %q may include excluded directory %q", rawPattern, directory)
		}
	}
	matched, err := matchEmbeddedFiles(packageDir, pattern, includeHidden, scan)
	if err != nil {
		return nil, fmt.Errorf("invalid //go:embed pattern %q: %w", rawPattern, err)
	}
	directoryFiles, err := matchEmbeddedDirectories(packageDir, pattern, includeHidden, scan, rawPattern)
	if err != nil {
		return nil, err
	}
	for file := range directoryFiles {
		matched[file] = struct{}{}
	}
	return matched, nil
}

func matchEmbeddedFiles(packageDir, pattern string, includeHidden bool, scan *moduleScan) (map[string]struct{}, error) {
	matched := make(map[string]struct{})
	for file := range scan.files {
		rel, ok := relativeModulePath(packageDir, file)
		if !ok || (!includeHidden && modulePathHasHiddenComponent(rel)) {
			continue
		}
		match, err := pathpkg.Match(pattern, rel)
		if err != nil {
			return nil, err
		}
		if match {
			if _, included, infoErr := scan.fileInfo(file); infoErr != nil {
				return nil, infoErr
			} else if included {
				matched[file] = struct{}{}
			}
		}
	}
	return matched, nil
}

func matchEmbeddedDirectories(packageDir, pattern string, includeHidden bool, scan *moduleScan, rawPattern string) (map[string]struct{}, error) {
	matched := make(map[string]struct{})
	for directory := range scan.directories {
		rel, ok := relativeModulePath(packageDir, directory)
		if !ok || (!includeHidden && modulePathHasHiddenComponent(rel)) {
			continue
		}
		match, err := pathpkg.Match(pattern, rel)
		if err != nil {
			return nil, fmt.Errorf("invalid //go:embed pattern %q: %w", rawPattern, err)
		}
		if !match {
			continue
		}
		if skipped, ok := skippedDirectoryUnder(directory, scan.skippedDirectories, includeHidden); ok {
			return nil, fmt.Errorf("//go:embed pattern %q may include excluded directory %q", rawPattern, skipped)
		}
		for file := range scan.files {
			if !moduleDirectoryContainsFile(directory, file) {
				continue
			}
			fileRel, ok := relativeModulePath(packageDir, file)
			if ok && (includeHidden || !modulePathHasHiddenComponent(fileRel)) {
				if _, included, infoErr := scan.fileInfo(file); infoErr != nil {
					return nil, infoErr
				} else if included {
					matched[file] = struct{}{}
				}
			}
		}
	}
	return matched, nil
}

func skippedDirectoryUnder(directory string, skippedDirectories map[string]struct{}, includeHidden bool) (string, bool) {
	for skipped := range skippedDirectories {
		if (directory == "." || skipped == directory || strings.HasPrefix(skipped, directory+"/")) && (includeHidden || !modulePathHasHiddenComponent(skipped)) {
			return skipped, true
		}
	}
	return "", false
}

func moduleDirectoryContainsFile(directory, file string) bool {
	return directory == "." || file == directory || strings.HasPrefix(file, directory+"/")
}

func embedPatternMayContainDirectory(pattern, directory string) bool {
	patternParts := strings.Split(pattern, "/")
	directoryParts := strings.Split(directory, "/")
	if len(patternParts) > len(directoryParts) {
		pattern = strings.Join(patternParts[:len(directoryParts)], "/")
	} else {
		directory = strings.Join(directoryParts[:len(patternParts)], "/")
	}
	match, err := pathpkg.Match(pattern, directory)
	return err == nil && match
}

func relativeModulePath(root, file string) (string, bool) {
	if root == "." {
		return file, true
	}
	if file == root {
		return ".", true
	}
	if relative, ok := strings.CutPrefix(file, root+"/"); ok {
		return relative, true
	}
	return "", false
}

func modulePathHasHiddenComponent(file string) bool {
	if file == "." || file == "" {
		return false
	}
	for part := range strings.SplitSeq(file, "/") {
		if strings.HasPrefix(part, ".") || strings.HasPrefix(part, "_") {
			return true
		}
	}
	return false
}

// moduleSourceFingerprint hashes Go build inputs by content, not mtimes.
// NFlow, docs, and runtime output files are included only when a Go source file
// explicitly consumes them through //go:embed.
func moduleSourceFingerprint(root string) string {
	h := sha256.New()
	fmt.Fprintln(h, "module-build-inputs-v4")
	if root != "" {
		root = normalizedModuleRoot(root)
		if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
			// An absent workspace path is stable until it appears; the normal
			// content fingerprint then changes the key.
			fmt.Fprintf(h, "missing-root=%q\n", root)
			return hex.EncodeToString(h.Sum(nil))
		}
	}
	if err := writeModuleSourceFingerprint(h, root); err != nil {
		slog.Warn(
			"harness: source fingerprint scan failed; cache reuse disabled",
			"root", root,
			"error", err,
		)
		// A failed scan must not reuse an earlier partial fingerprint.
		fmt.Fprintf(h, "unreadable=%s\n", rand.Text())
	}
	return hex.EncodeToString(h.Sum(nil))
}

func normalizedModuleRoot(root string) string {
	if root == "" {
		return ""
	}
	if absolute, err := filepath.Abs(root); err == nil {
		root = absolute
	}
	return filepath.Clean(root)
}

type moduleScan struct {
	files              map[string]fs.DirEntry
	fileInfos          map[string]moduleFileMetadata
	directories        map[string]struct{}
	skippedDirectories map[string]struct{}
}

type moduleFileMetadata struct {
	info     fs.FileInfo
	included bool
}

func (scan *moduleScan) fileInfo(rel string) (fs.FileInfo, bool, error) {
	if scan.fileInfos == nil {
		scan.fileInfos = make(map[string]moduleFileMetadata)
	}
	if metadata, checked := scan.fileInfos[rel]; checked {
		return metadata.info, metadata.included, nil
	}
	entry, ok := scan.files[rel]
	if !ok {
		return nil, false, nil
	}
	info, err := entry.Info()
	if err != nil {
		return nil, false, err
	}
	included := info.Mode().IsRegular() || info.Mode()&fs.ModeSymlink != 0
	scan.fileInfos[rel] = moduleFileMetadata{info: info, included: included}
	return info, included, nil
}

type moduleFingerprintReader struct {
	buffer     []byte
	source     bytes.Buffer
	hasher     hash.Hash
	sourceHash io.Writer
}

func newModuleFingerprintReader() *moduleFingerprintReader {
	reader := &moduleFingerprintReader{hasher: sha256.New()}
	reader.sourceHash = io.MultiWriter(&reader.source, reader.hasher)
	return reader
}

func (reader *moduleFingerprintReader) copyBuffer() []byte {
	if reader.buffer == nil {
		reader.buffer = make([]byte, 32*1024)
	}
	return reader.buffer
}

func (reader *moduleFingerprintReader) readSource(source io.Reader) (contents []byte, digest [sha256.Size]byte, err error) {
	reader.source.Reset()
	reader.hasher.Reset()
	_, copyErr := io.CopyBuffer(reader.sourceHash, struct{ io.Reader }{source}, reader.copyBuffer())
	if copyErr != nil {
		return nil, [sha256.Size]byte{}, copyErr
	}
	return reader.source.Bytes(), reader.digest(), nil
}

func (reader *moduleFingerprintReader) digestReader(source io.Reader) ([sha256.Size]byte, error) {
	reader.hasher.Reset()
	_, err := io.CopyBuffer(reader.hasher, struct{ io.Reader }{source}, reader.copyBuffer())
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return reader.digest(), nil
}

func (reader *moduleFingerprintReader) digest() [sha256.Size]byte {
	var digest [sha256.Size]byte
	reader.hasher.Sum(digest[:0])
	return digest
}

func writeModuleSourceFingerprint(h io.Writer, root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return err
	}
	confined, err := xfs.OpenRoot(canonical)
	if err != nil {
		return err
	}
	defer func() { _ = confined.Close() }()
	cacheRoot, err := filepath.Abs(harnessCacheRoot())
	if err != nil {
		return err
	}
	if resolved, resolveErr := filepath.EvalSymlinks(cacheRoot); resolveErr == nil {
		cacheRoot = resolved
	}
	scan, err := walkModuleFiles(canonical, cacheRoot)
	if err != nil {
		return err
	}
	reader := newModuleFingerprintReader()
	inputs, sourceDigests, err := collectModuleBuildInputs(canonical, confined, &scan, reader)
	if err != nil {
		return err
	}
	return hashModuleBuildInputs(h, confined, &scan, inputs, sourceDigests, reader)
}

func walkModuleFiles(root, cacheRoot string) (moduleScan, error) {
	scan := moduleScan{
		files:              make(map[string]fs.DirEntry),
		fileInfos:          make(map[string]moduleFileMetadata),
		directories:        map[string]struct{}{".": {}},
		skippedDirectories: make(map[string]struct{}),
	}
	err := filepath.WalkDir(root, func(filePath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if filePath == cacheRoot && filePath != root {
				return skipModuleDirectory(root, filePath, scan.skippedDirectories)
			}
			if d.Name() == ".git" {
				return skipModuleDirectory(root, filePath, scan.skippedDirectories)
			}
			if filePath != root {
				rel, err := filepath.Rel(root, filePath)
				if err != nil {
					return err
				}
				scan.directories[filepath.ToSlash(rel)] = struct{}{}
			}
			return nil
		}
		return addModuleFile(root, filePath, d, scan.files)
	})
	return scan, err
}

func skipModuleDirectory(root, directory string, skippedDirectories map[string]struct{}) error {
	rel, err := filepath.Rel(root, directory)
	if err != nil {
		return err
	}
	skippedDirectories[filepath.ToSlash(rel)] = struct{}{}
	return fs.SkipDir
}

func addModuleFile(root, filePath string, entry fs.DirEntry, files map[string]fs.DirEntry) error {
	rel, err := filepath.Rel(root, filePath)
	if err != nil {
		return err
	}
	files[filepath.ToSlash(rel)] = entry
	return nil
}

func collectModuleBuildInputs(root string, confined *xfs.Root, scan *moduleScan, reader *moduleFingerprintReader) (buildInputs map[string]struct{}, goSourceDigests map[string][sha256.Size]byte, err error) {
	inputs := make(map[string]struct{})
	sourceDigests := make(map[string][sha256.Size]byte)
	for rel := range scan.files {
		if isModuleBuildInput(rel) {
			if _, included, err := scan.fileInfo(rel); err != nil {
				return nil, nil, err
			} else if included {
				inputs[rel] = struct{}{}
			}
		}
		if filepath.Ext(rel) != ".go" || strings.HasSuffix(filepath.Base(rel), "_test.go") {
			continue
		}
		if _, isInput := inputs[rel]; !isInput {
			continue
		}
		patterns, digest, err := moduleGoEmbedPatterns(root, confined, rel, !isModulePackageGoSource(rel), reader)
		if err != nil {
			return nil, nil, err
		}
		sourceDigests[rel] = digest
		embedded, err := embeddedModuleFiles(filepath.ToSlash(filepath.Dir(rel)), patterns, scan)
		if err != nil && len(patterns) > 0 && isModulePackageGoSource(rel) {
			return nil, nil, err
		}
		for _, file := range embedded {
			inputs[file] = struct{}{}
		}
	}
	return inputs, sourceDigests, nil
}

func moduleGoEmbedPatterns(root string, confined *xfs.Root, rel string, ignoreParseErrors bool, reader *moduleFingerprintReader) (patterns []string, digest [sha256.Size]byte, err error) {
	file, openErr := confined.Open(filepath.FromSlash(rel))
	if openErr != nil {
		return nil, [sha256.Size]byte{}, openErr
	}
	source, digest, readErr := reader.readSource(file)
	closeErr := file.Close()
	if readErr != nil {
		return nil, [sha256.Size]byte{}, readErr
	}
	if closeErr != nil {
		return nil, [sha256.Size]byte{}, closeErr
	}
	parsedPatterns, parseErr := goEmbedPatterns(filepath.Join(root, filepath.FromSlash(rel)), source)
	if parseErr != nil && ignoreParseErrors {
		return nil, digest, nil
	}
	return parsedPatterns, digest, parseErr
}

func hashModuleBuildInputs(h io.Writer, confined *xfs.Root, scan *moduleScan, inputs map[string]struct{}, sourceDigests map[string][sha256.Size]byte, reader *moduleFingerprintReader) error {
	ordered := make([]string, 0, len(inputs))
	for rel := range inputs {
		ordered = append(ordered, rel)
	}
	sort.Strings(ordered)
	for _, rel := range ordered {
		info, included, err := scan.fileInfo(rel)
		if err != nil {
			return err
		}
		if !included {
			continue
		}
		digest, hasDigest := sourceDigests[rel]
		if !hasDigest {
			file, openErr := confined.Open(filepath.FromSlash(rel))
			if openErr != nil {
				return openErr
			}
			digest, err = reader.digestReader(file)
			closeErr := file.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
		}
		if _, err := fmt.Fprintf(h, "file=%q size=%d sha256=%x\n", rel, info.Size(), digest); err != nil {
			return err
		}
	}
	return nil
}

const harnessCacheEnv = "NFLOW_HARNESS_CACHE"

func harnessCacheRoot() string {
	base := os.Getenv(harnessCacheEnv)
	if base != "" {
		return base
	}
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, "nflow", "harness")
}

func harnessCacheDir(key string) (string, error) {
	dir := filepath.Join(harnessCacheRoot(), key)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("harness: cache dir: %w", err)
	}
	return dir, nil
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func runGoContext(parent context.Context, dir string, args ...string) error {
	ctx, cancel := context.WithTimeout(parent, goCommandTimeout())
	defer cancel()

	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Stdin = os.Stdin

	capture := newTailBuffer(maxCapturedOutputBytes)
	verbose := os.Getenv("NFLOW_GO_VERBOSE") == "1"
	warnings := newGoWarningWriterMode(parent, os.Stderr, verbose)
	if verbose {
		cmd.Stdout = io.MultiWriter(os.Stderr, capture)
		cmd.Stderr = io.MultiWriter(capture, warnings)
	} else {
		cmd.Stdout = capture
		cmd.Stderr = io.MultiWriter(capture, warnings)
	}

	cmd.Env = append(os.Environ(),
		"GOWORK=off",
		"GIT_TERMINAL_PROMPT=0",
	)

	runErr := cmd.Run()
	flushErr := warnings.Flush()
	if runErr != nil {
		commandErr := goCommandFailure(ctx, args, runErr, capture.String())
		if flushErr != nil {
			return errors.Join(commandErr, fmt.Errorf("harness: flush Go diagnostics: %w", flushErr))
		}
		return commandErr
	}
	if flushErr != nil {
		return fmt.Errorf("harness: flush Go diagnostics: %w", flushErr)
	}
	return nil
}

func runGoOutputContext(parent context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, goCommandTimeout())
	defer cancel()

	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Stdin = os.Stdin
	var stdout bytes.Buffer
	capture := newTailBuffer(maxCapturedOutputBytes)
	cmd.Stdout = &stdout
	verbose := os.Getenv("NFLOW_GO_VERBOSE") == "1"
	warnings := newGoWarningWriterMode(parent, os.Stderr, verbose)
	cmd.Stderr = io.MultiWriter(capture, warnings)
	cmd.Env = append(os.Environ(), "GOWORK=off", "GIT_TERMINAL_PROMPT=0")
	runErr := cmd.Run()
	flushErr := warnings.Flush()
	if runErr != nil {
		commandErr := goCommandFailure(ctx, args, runErr, capture.String())
		if flushErr != nil {
			return nil, errors.Join(commandErr, fmt.Errorf("harness: flush Go diagnostics: %w", flushErr))
		}
		return nil, commandErr
	}
	if flushErr != nil {
		return nil, fmt.Errorf("harness: flush Go diagnostics: %w", flushErr)
	}
	return stdout.Bytes(), nil
}

func goCommandFailure(ctx context.Context, args []string, err error, output string) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("go %s: timed out after %s: %w", strings.Join(args, " "), goCommandTimeout(), ctx.Err())
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return fmt.Errorf("go %s: %w\n%s", strings.Join(args, " "), err, output)
}

func resolveRequirementPackages(reqs []require.Requirement, driverRoot string) ([]require.Requirement, error) {
	return resolveRequirementPackagesWithContext(context.Background(), reqs, driverRoot, "", "")
}

// checkRegisteredBundleIDConflictForPrecompiled skips the host-registry
// conflict check inside a Stage 1 harness child, where external bundles are
// intentionally registered in-process and must still be staged into Stage 2.
func checkRegisteredBundleIDConflictForPrecompiled(ctx context.Context, r require.Requirement) error {
	if externalPrecompiledBuild(ctx) {
		return nil
	}
	return require.CheckRegisteredBundleIDConflict(r)
}

func resolveRequirementPackagesWithContext(ctx context.Context, reqs []require.Requirement, driverRoot, driverVersion, goworkPath string, sourceDirs ...string) ([]require.Requirement, error) {
	sourceDir := ""
	if len(sourceDirs) > 0 {
		sourceDir = sourceDirs[0]
	}
	resolved := append([]require.Requirement(nil), reqs...)
	var remoteQueries []remotePackageQuery
	var remoteIndexes []int
	for i := range resolved {
		r := &resolved[i]
		if err := checkRegisteredBundleIDConflictForPrecompiled(ctx, *r); err != nil {
			return nil, err
		}
		if _, ok := compiler.Lookup(r.Import); ok {
			continue
		}
		if _, ok := compiler.Lookup(require.NormalizeID(r.Import)); ok {
			continue
		}
		if r.PackagePath != "" && (r.IsLocal() || r.IsLoose || r.ModulePath != "") {
			continue
		}
		switch {
		case r.IsLoose:
			r.PackagePath = bundleImportPath(*r)
		case r.IsLocal():
			if err := resolveLocalBundlePackage(r); err != nil {
				return nil, err
			}
		case r.Version == "":
			packagePath := bundleImportPath(*r)
			providerPath, providerRoot := unversionedPackageProviderWithRoot(packagePath, driverRoot, goworkPath, sourceDir)
			if providerPath == "" {
				return nil, fmt.Errorf("@require %s: remote packages outside the current module or Go workspace need an explicit version", r.Import)
			}
			r.PackagePath = packagePath
			r.ModulePath = providerPath
			r.ModuleRoot = providerRoot
		default:
			packagePath := bundleImportPath(*r)
			r.PackagePath = packagePath
			remoteQueries = append(remoteQueries, remotePackageQuery{packagePath: packagePath, version: r.Version})
			remoteIndexes = append(remoteIndexes, i)
		}
	}
	if len(remoteQueries) > 0 {
		providers, err := resolveRemotePackageProviders(ctx, remoteQueries, driverRoot, driverVersion, goworkPath)
		if err != nil {
			requested := make([]string, len(remoteQueries))
			for i, query := range remoteQueries {
				requested[i] = query.packagePath + "@" + query.version
			}
			return nil, fmt.Errorf("@require remote packages %s: %w", strings.Join(requested, ", "), err)
		}
		for _, i := range remoteIndexes {
			r := &resolved[i]
			provider, ok := providers[remotePackageQuery{packagePath: r.PackagePath, version: r.Version}]
			if !ok {
				return nil, fmt.Errorf("@require %s: go list did not report a provider for %s@%s", r.Import, r.PackagePath, r.Version)
			}
			r.ModulePath = provider.path
			r.ResolvedVersion = provider.version
		}
	}
	return resolved, nil
}

func unversionedPackageProvider(packagePath, driverRoot, goworkPath, sourceDir string) string {
	providerPath, _ := unversionedPackageProviderWithRoot(packagePath, driverRoot, goworkPath, sourceDir)
	return providerPath
}

func unversionedPackageProviderWithRoot(packagePath, driverRoot, goworkPath, sourceDir string) (providerModule, providerRoot string) {
	providers := make(map[string]string)
	add := func(modulePath, moduleRoot string) {
		if modulePath != "" && (packagePath == modulePath || strings.HasPrefix(packagePath, modulePath+"/")) {
			if currentRoot, exists := providers[modulePath]; !exists || (currentRoot == "" && moduleRoot != "") {
				providers[modulePath] = moduleRoot
			}
		}
	}
	if driverRoot != "" {
		if modulePath, err := require.ReadModuleLine(filepath.Join(driverRoot, "go.mod")); err == nil {
			add(modulePath, driverRoot)
		}
	}
	gowork := parseGoWork(goworkPath)
	for modulePath, moduleRoot := range gowork.useModules {
		add(modulePath, moduleRoot)
	}
	for _, replacement := range gowork.replacementDirectives {
		if replacement.oldVersion == "" {
			add(replacement.oldPath, "")
		}
	}
	if sourceDir != "" {
		if abs, err := filepath.Abs(sourceDir); err == nil {
			if root := FindModuleRoot(abs); root != "" {
				if modulePath, err := require.ReadModuleLine(filepath.Join(root, "go.mod")); err == nil {
					add(modulePath, "")
				}
			}
		}
	}
	if len(providers) == 0 {
		return "", ""
	}
	modulePaths := make([]string, 0, len(providers))
	for modulePath := range providers {
		modulePaths = append(modulePaths, modulePath)
	}
	sort.Slice(modulePaths, func(i, j int) bool { return len(modulePaths[i]) > len(modulePaths[j]) })
	providerModule = modulePaths[0]
	providerRoot = providers[providerModule]
	return providerModule, providerRoot
}

func resolveLocalBundlePackage(r *require.Requirement) error {
	r.PackagePath = bundleImportPath(*r)
	if r.IsLoose || r.ModuleRoot == "" || r.LocalPath == "" || require.HasBundleAdapterSuffix(r.Import) {
		return nil
	}
	if filepath.Clean(r.LocalPath) != filepath.Clean(r.ModuleRoot) {
		return nil
	}

	adapterDir := filepath.Join(r.LocalPath, defaultAdapterDirectory)
	if !require.HasGoFiles(adapterDir) {
		return nil
	}
	goModPath := filepath.Join(adapterDir, "go.mod")
	if info, err := os.Stat(goModPath); err == nil && !info.IsDir() {
		modulePath, err := require.ReadModuleLine(goModPath)
		if err != nil {
			return fmt.Errorf("@require %s: read nested adapter module: %w", r.Import, err)
		}
		r.ModuleRoot = adapterDir
		r.ModulePath = modulePath
		r.PackagePath = modulePath
		return nil
	}
	r.PackagePath = strings.TrimSuffix(r.Import, "/") + "/" + defaultAdapterDirectory
	return nil
}

type remotePackageQuery struct {
	packagePath string
	version     string
}

type remotePackageProvider struct {
	path    string
	version string
}

type goOutputRunner func(context.Context, string, ...string) ([]byte, error)

var errRemotePackageVersionConflict = errors.New("remote package version conflict")

func resolveRemotePackageProvider(ctx context.Context, packagePath, version, driverRoot, driverVersion, goworkPath string) (providerPath, providerVersion string, resolveErr error) {
	providers, err := resolveRemotePackageProviders(ctx, []remotePackageQuery{{packagePath: packagePath, version: version}}, driverRoot, driverVersion, goworkPath)
	if err != nil {
		return "", "", err
	}
	provider, ok := providers[remotePackageQuery{packagePath: packagePath, version: version}]
	if !ok {
		return "", "", errors.New("go list did not report a providing module")
	}
	return provider.path, provider.version, nil
}

func resolveRemotePackageProviders(ctx context.Context, queries []remotePackageQuery, driverRoot, driverVersion, goworkPath string) (map[remotePackageQuery]remotePackageProvider, error) {
	return resolveRemotePackageProvidersCached(ctx, queries, driverRoot, driverVersion, goworkPath, runGoOutputContext)
}

func resolveRemotePackageProvidersWithRunner(ctx context.Context, queries []remotePackageQuery, driverRoot, driverVersion, goworkPath string, runGo goOutputRunner) (map[remotePackageQuery]remotePackageProvider, error) {
	combinedProviders, err := resolveRemotePackageProviderBatchWithRunner(ctx, queries, driverRoot, driverVersion, goworkPath, runGo)
	if err == nil || !errors.Is(err, errRemotePackageVersionConflict) {
		return combinedProviders, err
	}

	// Go rejects one go get when the same module is requested at conflicting versions.
	// Retry selector groups independently; compatible module graphs stay batched.
	groups := make(map[string][]remotePackageQuery)
	for _, query := range queries {
		groups[query.version] = append(groups[query.version], query)
	}
	versions := make([]string, 0, len(groups))
	for version := range groups {
		versions = append(versions, version)
	}
	sort.Strings(versions)
	providers := make(map[remotePackageQuery]remotePackageProvider, len(queries))
	for _, version := range versions {
		batch, err := resolveRemotePackageProviderBatchWithRunner(ctx, groups[version], driverRoot, driverVersion, goworkPath, runGo)
		if err != nil {
			return nil, fmt.Errorf("resolve selector %s: %w", version, err)
		}
		maps.Copy(providers, batch)
	}
	return providers, nil
}

func resolveRemotePackageProviderBatchWithRunner(ctx context.Context, queries []remotePackageQuery, driverRoot, _, goworkPath string, runGo goOutputRunner) (map[remotePackageQuery]remotePackageProvider, error) {
	ordered, err := uniqueRemotePackageQueries(queries)
	if err != nil {
		return nil, err
	}
	if len(ordered) == 0 {
		return map[remotePackageQuery]remotePackageProvider{}, nil
	}

	dir, createErr := os.MkdirTemp("", "nflow-resolve-")
	if createErr != nil {
		return nil, fmt.Errorf("create resolver context: %w", createErr)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	mod := resolverGoMod(driverRoot, goworkPath)
	if writeErr := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(mod), 0o600); writeErr != nil {
		return nil, fmt.Errorf("write resolver go.mod: %w", writeErr)
	}
	getArgs := make([]string, 1, len(ordered)+1)
	getArgs[0] = "get"
	packagePaths := make([]string, 0, len(ordered))
	for _, query := range ordered {
		getArgs = append(getArgs, query.packagePath+"@"+query.version)
		if len(packagePaths) == 0 || packagePaths[len(packagePaths)-1] != query.packagePath {
			packagePaths = append(packagePaths, query.packagePath)
		}
	}
	if _, getErr := runGo(ctx, dir, getArgs...); getErr != nil {
		if strings.Contains(getErr.Error(), "conflicts with") {
			return nil, fmt.Errorf("%w: %w", errRemotePackageVersionConflict, getErr)
		}
		return nil, getErr
	}
	listArgs := append([]string{"list", "-json"}, packagePaths...)
	data, listErr := runGo(ctx, dir, listArgs...)
	if listErr != nil {
		return nil, listErr
	}
	providersByPath := make(map[string]remotePackageProvider, len(packagePaths))
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var pkg struct {
			ImportPath string `json:"ImportPath"`
			Module     *struct {
				Path    string `json:"Path"`
				Version string `json:"Version"`
			} `json:"Module"`
		}
		if decodeErr := decoder.Decode(&pkg); decodeErr != nil {
			if errors.Is(decodeErr, io.EOF) {
				break
			}
			return nil, fmt.Errorf("decode go list package metadata: %w", decodeErr)
		}
		if pkg.ImportPath == "" || pkg.Module == nil || pkg.Module.Path == "" {
			return nil, errors.New("go list did not report a providing module")
		}
		providersByPath[pkg.ImportPath] = remotePackageProvider{path: pkg.Module.Path, version: pkg.Module.Version}
	}

	providers := make(map[remotePackageQuery]remotePackageProvider, len(ordered))
	for _, query := range ordered {
		provider, ok := providersByPath[query.packagePath]
		if !ok {
			return nil, fmt.Errorf("go list did not report package %q", query.packagePath)
		}
		providers[query] = provider
	}
	return providers, nil
}

func uniqueRemotePackageQueries(queries []remotePackageQuery) ([]remotePackageQuery, error) {
	unique := make(map[remotePackageQuery]struct{}, len(queries))
	ordered := make([]remotePackageQuery, 0, len(queries))
	for _, query := range queries {
		if query.packagePath == "" || query.version == "" {
			return nil, errors.New("package path and explicit version are required")
		}
		if _, exists := unique[query]; exists {
			continue
		}
		unique[query] = struct{}{}
		ordered = append(ordered, query)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].packagePath != ordered[j].packagePath {
			return ordered[i].packagePath < ordered[j].packagePath
		}
		return ordered[i].version < ordered[j].version
	})
	return ordered, nil
}

func goCommandTimeout() time.Duration {
	if raw := os.Getenv("NFLOW_GO_TIMEOUT"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
		slog.Warn("harness: ignoring invalid NFLOW_GO_TIMEOUT", "value", raw)
	}
	return defaultGoCommandTimeout
}

func goBuildParallelism() int {
	if raw := strings.TrimSpace(os.Getenv("NFLOW_GO_PARALLEL")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return min(max(runtime.NumCPU(), 1), 4)
}

type tailBuffer struct {
	mu      sync.Mutex
	buf     []byte
	max     int
	dropped bool
}

func newTailBuffer(maxBytes int) *tailBuffer {
	return &tailBuffer{max: maxBytes}
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	n := len(p)
	if len(p) >= b.max {
		if len(p) > b.max || len(b.buf) > 0 {
			b.dropped = true
		}
		b.buf = append(b.buf[:0], p[len(p)-b.max:]...)
		return n, nil
	}
	remaining := b.max - len(b.buf)
	if len(p) > remaining {
		drop := len(p) - remaining
		b.buf = append(b.buf[:0], b.buf[drop:]...)
		b.dropped = true
	}
	b.buf = append(b.buf, p...)
	return n, nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.dropped {
		return string(b.buf)
	}
	return "… (earlier output truncated)\n" + string(b.buf)
}

type bundleImport struct {
	alias    string
	path     string
	target   string
	options  string
	version  string
	reqAlias string
}

func prepareBundleImports(directory string, requirements []require.Requirement) ([]bundleImport, error) {
	seen := make(map[string]require.Requirement, len(requirements))
	imports := make([]bundleImport, 0, len(requirements))
	for i := range requirements {
		r := &requirements[i]
		importPath := bundleImportPath(*r)
		if importPath == "" {
			continue
		}
		if previous, exists := seen[importPath]; exists {
			return nil, fmt.Errorf(
				"bundle package %q is required by multiple selectors: %q (alias %q) and %q (alias %q)",
				importPath, previous.Import, previous.Alias, r.Import, r.Alias,
			)
		}
		seen[importPath] = *r

		if r.IsLoose {
			targetDir := filepath.Join(directory, "loose", r.LooseID)
			if err := copyLoosePackage(*r, targetDir); err != nil {
				return nil, fmt.Errorf("copy loose package %s: %w", r.LocalPath, err)
			}
		}

		imports = append(imports, bundleImport{
			alias:    fmt.Sprintf("nflowbundle%d", i),
			path:     importPath,
			target:   r.Import,
			options:  goStringMapLiteral(r.Options),
			version:  r.Version,
			reqAlias: r.Alias,
		})
	}
	return imports, nil
}

func writeBundleImports(mainBuilder *strings.Builder, imports []bundleImport) {
	for i := range imports {
		item := &imports[i]
		fmt.Fprintf(mainBuilder, "\t%s %q\n", item.alias, item.path)
	}
}

func writeBundleConstruction(mainBuilder *strings.Builder, imports []bundleImport) {
	for i := range imports {
		item := &imports[i]
		mainBuilder.WriteString("\t{\n")
		fmt.Fprintf(mainBuilder, "\t\tb := %s.Bundle(%s)\n", item.alias, item.options)
		if item.reqAlias != "" {
			fmt.Fprintf(mainBuilder, "\t\tb.Alias = %q\n", item.reqAlias)
		}
		mainBuilder.WriteString("\t\tif err := adopt(b); err != nil { return err }\n")
		mainBuilder.WriteString("\t}\n")
	}
}

func writeRuntimeBundleConstruction(mainBuilder *strings.Builder, imports []bundleImport) {
	for i := range imports {
		item := &imports[i]
		mainBuilder.WriteString("\t{\n")
		fmt.Fprintf(mainBuilder, "\t\toptions, sourceModuleRoot, found := runtimeOptionsFor(runtimeReqs, %q, %q, %q, %q)\n", item.target, item.version, item.reqAlias, item.path)
		fmt.Fprintf(mainBuilder, "\t\tif !found { return fmt.Errorf(\"runtime @require options missing for %%q\", %q) }\n", item.target)
		fmt.Fprintf(mainBuilder, "\t\tb := %s.Bundle(options)\n", item.alias)
		mainBuilder.WriteString("\t\tif sourceModuleRoot != \"\" { b.SourceModuleRoot = sourceModuleRoot }\n")
		if item.reqAlias != "" {
			fmt.Fprintf(mainBuilder, "\t\tb.Alias = %q\n", item.reqAlias)
		}
		mainBuilder.WriteString("\t\tif err := adopt(b); err != nil { return err }\n")
		mainBuilder.WriteString("\t}\n")
	}
}

func writeRuntimeOptionsSupport(mainBuilder *strings.Builder) {
	fmt.Fprintf(mainBuilder, `
type harnessRuntimeRequirement struct {
	Import      string            %s
	Version     string            %s
	Alias       string            %s
	PackagePath string            %s
	SourceModuleRoot string       %s
	Bundle      string            %s
	Options     map[string]string %s
}

func loadRuntimeRequirements() ([]harnessRuntimeRequirement, error) {
	path := os.Getenv(%q)
	if path == "" {
		return nil, fmt.Errorf("missing runtime @require options file")
	}
	if err := os.Unsetenv(%q); err != nil {
		return nil, fmt.Errorf("clear runtime @require options path: %%w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read runtime @require options: %%w", err)
	}
	var requirements []harnessRuntimeRequirement
	if err := json.Unmarshal(data, &requirements); err != nil {
		return nil, fmt.Errorf("decode runtime @require options: %%w", err)
	}
	return requirements, nil
}

func runtimeOptionsFor(requirements []harnessRuntimeRequirement, target, version, alias, packagePath string) (map[string]string, string, bool) {
	for _, requirement := range requirements {
		if requirement.Import == target && requirement.Version == version && requirement.Alias == alias && (requirement.PackagePath == "" || requirement.PackagePath == packagePath) {
			return requirement.Options, requirement.SourceModuleRoot, true
		}
	}
	return nil, "", false
}

func runtimeOptionsForBundleID(requirements []harnessRuntimeRequirement, id string) (map[string]string, string, bool) {
	for _, requirement := range requirements {
		if requirement.Bundle == id {
			return requirement.Options, requirement.Alias, true
		}
	}
	return nil, "", false
}
	`, "`json:\"import\"`", "`json:\"version\"`", "`json:\"alias\"`", "`json:\"package_path\"`", "`json:\"source_module_root\"`", "`json:\"bundle\"`", "`json:\"options\"`", harnessOptionsFileEnv, harnessOptionsFileEnv)
}

func writeNativeBundleExpression(mainBuilder *strings.Builder, bundle nativeBundleInfo, index int) {
	fmt.Fprintf(mainBuilder, "func() compiler.Bundle { options, alias, found := runtimeOptionsForBundleID(runtimeReqs, %q); b := native%d.Bundle(options); if found && alias != \"\" { b.Alias = alias }; return b }()", bundle.id, index)
}

func writeBundleTargets(mainBuilder *strings.Builder, imports []bundleImport) {
	mainBuilder.WriteString("\ttargets := []string{\n")
	for i := range imports {
		fmt.Fprintf(mainBuilder, "\t\t%q,\n", imports[i].target)
	}
	mainBuilder.WriteString("\t}\n")
}

func writeHarnessWithMode(
	directory, driverRoot, driverVersion, goworkPath string,
	usedNative []nativeBundleInfo,
	requirements []require.Requirement,
	mode harnessMode,
	sourceDirs ...string,
) error {
	return writeHarnessWithGeneratedGoActions(directory, driverRoot, driverVersion, goworkPath, usedNative, requirements, mode, goactionscodegen.Generated{}, sourceDirs...)
}

func writeHarnessWithGeneratedGoActions(
	directory, driverRoot, driverVersion, goworkPath string,
	usedNative []nativeBundleInfo,
	requirements []require.Requirement,
	mode harnessMode,
	generated goactionscodegen.Generated,
	sourceDirs ...string,
) error {
	imports, err := prepareBundleImports(directory, requirements)
	if err != nil {
		return fmt.Errorf("harness: %w", err)
	}
	hasGeneratedGoActions := len(generated.Files) > 0
	if hasGeneratedGoActions {
		if writeErr := writeHarnessGeneratedGoActionFiles(directory, generated.Files); writeErr != nil {
			return writeErr
		}
	}

	var mainBuilder strings.Builder
	if mode == harnessModeThin {
		writeThinHarnessMain(&mainBuilder, usedNative, imports, hasGeneratedGoActions)
	} else {
		mainBuilder.WriteString("package main\n\n")
		mainBuilder.WriteString("import (\n")
		mainBuilder.WriteString("\t\"encoding/json\"\n")
		mainBuilder.WriteString("\t\"fmt\"\n")
		mainBuilder.WriteString("\t\"os\"\n\n")
		mainBuilder.WriteString("\t\"github.com/nexssp/flow/cli\"\n")
		mainBuilder.WriteString("\tcompiler \"github.com/nexssp/flow/compiler\"\n")
		if hasGeneratedGoActions {
			fmt.Fprintf(&mainBuilder, "\tgoactionsgen %q\n", goactionscodegen.GeneratedImportPath)
		}

		for i := range usedNative {
			fmt.Fprintf(&mainBuilder, "\tnative%d %q\n", i, usedNative[i].pkg)
		}

		writeBundleImports(&mainBuilder, imports)

		mainBuilder.WriteString(")\n")
		writeRuntimeOptionsSupport(&mainBuilder)
		mainBuilder.WriteString("\nfunc main() {\n")
		mainBuilder.WriteString("\truntimeReqs, err := loadRuntimeRequirements()\n")
		mainBuilder.WriteString("\tif err != nil { fmt.Fprintf(os.Stderr, \"harness: %v\\n\", err); os.Exit(1) }\n")
		mainBuilder.WriteString("\t_ = runtimeReqs\n")

		writeBundleTargets(&mainBuilder, imports)

		mainBuilder.WriteString("\tos.Exit(cli.RunWithBundleFactoriesAndNative(\n")
		mainBuilder.WriteString("\t\tos.Args[1:],\n")
		mainBuilder.WriteString("\t\ttargets,\n")
		mainBuilder.WriteString("\t\tfunc() []compiler.Bundle {\n")
		mainBuilder.WriteString("\t\t\treturn []compiler.Bundle{\n")

		for i := range usedNative {
			mainBuilder.WriteString("\t\t\t\t")
			writeNativeBundleExpression(&mainBuilder, usedNative[i], i)
			mainBuilder.WriteString(",\n")
		}

		mainBuilder.WriteString("\t\t\t}\n")
		mainBuilder.WriteString("\t\t},\n")
		mainBuilder.WriteString("\t\tfunc(adopt func(compiler.Bundle) error) error {\n")

		writeRuntimeBundleConstruction(&mainBuilder, imports)
		if hasGeneratedGoActions {
			mainBuilder.WriteString("\t\t\tif err := adopt(goactionsgen.Bundle()); err != nil { return err }\n")
		}

		mainBuilder.WriteString("\t\t\treturn nil\n")
		mainBuilder.WriteString("\t\t},\n")
		mainBuilder.WriteString("\t))\n")
		mainBuilder.WriteString("}\n")
	}

	mainSource := []byte(mainBuilder.String())
	if mode == harnessModeThin {
		mainSource, err = format.Source(mainSource)
		if err != nil {
			return fmt.Errorf("harness: format thin main.go: %w", err)
		}
	}
	if err := os.WriteFile(filepath.Join(directory, "main.go"), mainSource, 0o600); err != nil {
		return fmt.Errorf("harness: write main.go: %w", err)
	}

	moduleDefinition := harnessGoMod(driverRoot, driverVersion, goworkPath, requirements, sourceDirs...)
	if err := os.WriteFile(filepath.Join(directory, "go.mod"), []byte(moduleDefinition), 0o600); err != nil {
		return fmt.Errorf("harness: write go.mod: %w", err)
	}
	return nil
}

func writeHarnessGeneratedGoActionFiles(directory string, files []goactionscodegen.File) error {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return fmt.Errorf("harness: open generated source root: %w", err)
	}
	for _, file := range files {
		if err := writeBuildFile(root, filepath.FromSlash(file.Path), []byte(file.Content)); err != nil {
			return errors.Join(fmt.Errorf("harness: write generated Go-action file %q: %w", file.Path, err), root.Close())
		}
	}
	if err := root.Close(); err != nil {
		return fmt.Errorf("harness: close generated source root: %w", err)
	}
	return nil
}

func writeThinHarnessMain(mainBuilder *strings.Builder, usedNative []nativeBundleInfo, imports []bundleImport, hasGeneratedGoActions bool) {
	mainBuilder.WriteString(`package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/runner"
`)
	for i := range usedNative {
		fmt.Fprintf(mainBuilder, "\tnative%d %q\n", i, usedNative[i].pkg)
	}
	if hasGeneratedGoActions {
		fmt.Fprintf(mainBuilder, "\tgoactionsgen %q\n", goactionscodegen.GeneratedImportPath)
	}
	writeBundleImports(mainBuilder, imports)
	mainBuilder.WriteString(")\n")
	writeRuntimeOptionsSupport(mainBuilder)
	fmt.Fprintf(mainBuilder, "\nconst fallbackExitCode = %d\n\nfunc main() { os.Exit(run()) }\n\nfunc run() int {\n", HarnessFallbackExitCode)
	mainBuilder.WriteString(`	args := os.Args[1:]
	if len(args) < 2 || args[0] != "run" {
		return fallbackExitCode
	}
	payload := map[string]any{}
	payloadSeen := false
	for _, arg := range args[2:] {
		if arg == "--json" {
			continue
		}
		if !strings.HasPrefix(arg, "{") || payloadSeen {
			return fallbackExitCode
		}
		if err := json.Unmarshal([]byte(arg), &payload); err != nil {
			return fallbackExitCode
		}
		payloadSeen = true
	}
		stdin, err := os.Stdin.Stat()
		if err == nil && stdin.Mode()&os.ModeCharDevice == 0 {
			return fallbackExitCode
		}
			runtimeReqs, err := loadRuntimeRequirements()
				if err != nil {
				fmt.Fprintf(os.Stderr, "thin runner: %v\n", err)
				return 1
			}
			_ = runtimeReqs
			source, err := os.ReadFile(args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "read: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		host := runner.NewHost()
	code := 1
	err = host.Run(ctx, func(ctx context.Context) error {
`)
	bundleCapacity := len(imports) + len(usedNative)
	if hasGeneratedGoActions {
		bundleCapacity++
	}
	fmt.Fprintf(mainBuilder, "\t\tbundles := make([]compiler.Bundle, 0, %d)\n", bundleCapacity)
	if bundleCapacity > 0 {
		mainBuilder.WriteString(`		adopt := func(bundle compiler.Bundle) error {
			if err := host.Own(bundle); err != nil {
				return err
			}
			bundles = append(bundles, bundle)
			return nil
		}
		if err := func() error {
`)
		writeRuntimeBundleConstruction(mainBuilder, imports)
		mainBuilder.WriteString(`			return nil
		}(); err != nil {
			return err
		}
`)
		for i := range usedNative {
			mainBuilder.WriteString("\t\tif err := adopt(")
			writeNativeBundleExpression(mainBuilder, usedNative[i], i)
			mainBuilder.WriteString("); err != nil { return err }\n")
		}
		if hasGeneratedGoActions {
			mainBuilder.WriteString("\t\tif err := adopt(goactionsgen.Bundle()); err != nil { return err }\n")
		}
	}
	mainBuilder.WriteString(`		cfg, err := runner.BuildConfig(bundles)
		if err != nil {
			return err
		}
		code = runner.RunSource(ctx, cfg, string(source), args[1], payload, runner.Opts{
			Stdout: os.Stdout,
			Stderr: os.Stderr,
		})
		return nil
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "thin runner: %v\n", err)
		if code == 0 {
			return 1
		}
	}
	return code
}
`)
}

func loosePackageSourceDir(r require.Requirement) string {
	if candidate := filepath.Join(r.LocalPath, defaultAdapterDirectory); require.HasGoFiles(candidate) {
		return candidate
	}
	return r.LocalPath
}

func copyLoosePackage(r require.Requirement, dstDir string) error {
	srcDir := loosePackageSourceDir(r)
	if srcDir != r.LocalPath {
		info, err := os.Lstat(srcDir)
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("harness: loose-package adapter directory %q must not be a symlink", srcDir)
		}
	}

	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}

	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}

	copied := false
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("harness: loose-package Go source %q must not be a symlink", entry.Name())
		}
		srcFile := filepath.Join(srcDir, entry.Name())
		data, err := os.ReadFile(srcFile)
		if err != nil {
			return err
		}

		if isPackageMain(data) {
			pkgName := filepath.Base(dstDir)
			return fmt.Errorf(
				"file %q declares `package main`.\n"+
					"  Loose @require packages must be libraries. Change it to `package %s`",
				srcFile, pkgName)
		}

		name := entry.Name()
		if !filepath.IsLocal(name) || filepath.Base(name) != name {
			return fmt.Errorf("harness: invalid loose-package filename %q", name)
		}
		dstFile := filepath.Join(dstDir, name)
		//nolint:gosec // name is validated as one local path component inside the temporary destination.
		if err := os.WriteFile(dstFile, data, 0o600); err != nil {
			return err
		}
		copied = true
	}
	if !copied {
		return fmt.Errorf("harness: loose package %q contains no non-test Go source files", srcDir)
	}
	return nil
}

func isPackageMain(data []byte) bool {
	file, err := parser.ParseFile(token.NewFileSet(), "", data, parser.PackageClauseOnly)
	return err == nil && file != nil && file.Name.Name == "main"
}

func bundleImportPath(r require.Requirement) string {
	return require.BundleImportPath(r)
}

func explainBuildError(err error, requirements []require.Requirement) error {
	if err == nil {
		return nil
	}
	message := err.Error()

	if req := offendingBundleRequirement(message, requirements); req != nil {
		return missingBundleSymbolError(*req)
	}

	for i := range requirements {
		r := &requirements[i]
		importPath := bundleImportPath(*r)
		if importPath == "" || !strings.Contains(message, importPath) {
			continue
		}
		if r.IsLoose {
			return fmt.Errorf(
				"@require %s: compilation failed for loose package %q:\n%s\n\n"+
					"  💡 Check that your .go files:\n"+
					"     1. Declare `func Bundle(opts map[string]string) compiler.Bundle`\n"+
					"     2. Do not declare `package main` (use `package %s` instead)",
				r.LocalPath, r.LocalPath, message, tailSegment(r.LocalPath))
		}
		if strings.Contains(message, "cannot find package") || strings.Contains(message, "no Go files in") {
			return fmt.Errorf(
				"@require %s: no Nexss Flow bundle found at %q.\n\n"+
					"Every extension must provide its Bundle function:\n"+
					"    package nexssflow\n\n"+
					"    import (\n"+
					"        compiler \"github.com/nexssp/flow/compiler\"\n"+
					"        \"github.com/nexssp/kernel/action\"\n"+
					"    )\n\n"+
					"    const ID = %q\n\n"+
					"    func init() { compiler.Register(ID, Bundle) }\n\n"+
					"    func Bundle(_ map[string]string) compiler.Bundle {\n"+
					"        return compiler.Bundle{\n"+
					"            ID:        ID,\n"+
					"            Libraries: []action.Library{{Name: ID}},\n"+
					"        }\n"+
					"    }\n\n"+
					"  💡 Run `nflow init --bundle` in that directory to scaffold it.\n\n"+
					"details: %s",
				r.Import, importPath, tailSegment(r.Import), message)
		}
		return fmt.Errorf("@require %s: build error:\n%s", r.Import, message)
	}
	return err
}

func offendingBundleRequirement(message string, requirements []require.Requirement) *require.Requirement {
	const marker = "undefined: nflowbundle"
	_, after, ok := strings.Cut(message, marker)
	if !ok {
		return nil
	}
	rest := after
	dot := strings.IndexAny(rest, ".\n \t")
	if dot <= 0 {
		return nil
	}
	n, convErr := strconv.Atoi(rest[:dot])
	if convErr != nil || n < 0 || n >= len(requirements) {
		return nil
	}
	return &requirements[n]
}

func missingBundleSymbolError(r require.Requirement) error {
	resolved := bundleImportPath(r)
	alreadySuffixed := require.HasBundleAdapterSuffix(r.Import)

	if alreadySuffixed {
		return fmt.Errorf(
			"@require %s: package %q does not export Bundle.\n\n"+
				"Every Flow extension package must declare:\n"+
				"    func Bundle(opts map[string]string) compiler.Bundle\n\n"+
				"Check that %s contains library.go with a Bundle function",
			r.Import, resolved, resolved)
	}

	suggestion := r.Import + "/" + defaultAdapterDirectory

	return fmt.Errorf(
		"@require %s: package %q does not export Bundle.\n\n"+
			"The resolver appended the conventional adapter suffix:\n"+
			"    requested:  %s\n"+
			"    resolved:   %s\n\n"+
			"Check that the adapter package %q exists and declares:\n"+
			"    func Bundle(opts map[string]string) compiler.Bundle\n\n"+
			"  💡 If this repository is a Flow extension with Bundle at its root,\n"+
			"     not under /nexssflow, verify the module path in its go.mod",
		r.Import, resolved, r.Import, resolved, suggestion)
}

func tailSegment(path string) string {
	path = strings.TrimSuffix(path, "/")
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[i+1:]
	}
	return path
}

func defaultHarnessGoDirective() string {
	// NFlow cannot be built with a toolchain below its module's Go minimum, so
	// the toolchain embedded in this binary is a safe harness minimum as well.
	return goDirectiveForToolchain(runtime.Version())
}

func goDirectiveForToolchain(version string) string {
	version = strings.TrimPrefix(version, "devel ")
	version = strings.TrimPrefix(version, "go")
	if end := strings.IndexAny(version, "-+ "); end >= 0 {
		version = version[:end]
	}
	return "go " + version
}

func harnessGoVersionLine(driverRoot string) string {
	goVersion := defaultHarnessGoDirective()
	if driverRoot != "" {
		if driverMod, err := os.ReadFile(filepath.Join(driverRoot, "go.mod")); err == nil {
			for line := range strings.SplitSeq(string(driverMod), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "go ") {
					return strings.TrimSpace(line)
				}
			}
		}
	}
	return goVersion
}

func harnessGoMod(driverRoot, driverVersion, goworkPath string, reqs []require.Requirement, sourceDirs ...string) string {
	var b strings.Builder
	b.WriteString("module nflow-harness\n\n")
	b.WriteString(harnessGoVersionLine(driverRoot) + "\n\n")

	writeRequires(&b, reqs, driverVersion, driverRoot)
	replacedModules := writeReplaces(&b, driverRoot, reqs, workspaceReplacementSelectors(goworkPath))
	writeWorkspaceReplaces(&b, goworkPath, replacedModules)
	if len(sourceDirs) > 0 {
		writeCurrentModuleReplace(&b, sourceDirs[0], driverRoot, goworkPath, reqs)
	}

	return b.String()
}

// resolverGoMod is the module used only for remote provider discovery. It
// deliberately omits the driver's require list: `go get` would otherwise need
// every Flow dependency, including test-only indirect modules, to be present
// in the module cache or proxy even when resolving an unrelated remote bundle.
// Replacements are kept so workspace and driver overrides still shape the
// resolver module graph.
func resolverGoMod(driverRoot, goworkPath string) string {
	var b strings.Builder
	b.WriteString("module nflow-harness\n\n")
	b.WriteString(harnessGoVersionLine(driverRoot) + "\n\n")
	replacedModules := writeReplaces(&b, driverRoot, nil, workspaceReplacementSelectors(goworkPath))
	writeWorkspaceReplaces(&b, goworkPath, replacedModules)
	return b.String()
}

func writeRequires(b *strings.Builder, reqs []require.Requirement, driverVersion, driverRoot string) {
	versions := make(map[string]string)
	if usableDriverVersion(driverVersion) {
		versions[flowRootModulePath] = driverVersion
	} else if driverRoot != "" {
		// A local replacement makes this placeholder valid without claiming that
		// an unavailable development build is a released v0.0.0 module.
		versions[flowRootModulePath] = "v0.0.0"
	}
	if driverRoot != "" {
		if dependencies, err := readModuleRequirements(filepath.Join(driverRoot, "go.mod")); err == nil {
			for _, dependency := range dependencies {
				if dependency.path != flowRootModulePath {
					versions[dependency.path] = dependency.version
				}
			}
		}
	}

	for i := range reqs {
		addRequiredModuleVersion(versions, &reqs[i])
	}

	modules := make([]string, 0, len(versions))
	for module := range versions {
		modules = append(modules, module)
	}
	sort.Strings(modules)
	b.WriteString("require (\n")
	for _, module := range modules {
		fmt.Fprintf(b, "\t%s %s\n", module, versions[module])
	}
	b.WriteString(")\n\n")
}

func addRequiredModuleVersion(versions map[string]string, r *require.Requirement) {
	if r.IsLoose {
		return
	}
	targetID := require.NormalizeID(r.Import)
	if _, ok := compiler.Lookup(targetID); ok {
		return
	}
	if _, ok := compiler.Lookup(r.Import); ok {
		return
	}
	mod := modulePathForRequirement(*r)
	if mod == "" || mod == flowRootModulePath || mod == "nflow-harness" {
		return
	}
	firstSegment, _, _ := strings.Cut(mod, "/")
	if !strings.Contains(firstSegment, ".") {
		return
	}
	version := r.ResolvedVersion
	if version == "" {
		version = r.Version
	}
	if version == "" {
		version = "v0.0.0"
	}
	if selected := versions[mod]; selected == "" || semver.Compare(selected, version) < 0 {
		versions[mod] = version
	}
}

type replacementSelector struct {
	path    string
	version string
}

func writeReplaces(b *strings.Builder, driverRoot string, reqs []require.Requirement, workspaceReplaces map[replacementSelector]bool) map[replacementSelector]bool {
	replacedModules := make(map[replacementSelector]bool)

	if driverRoot != "" {
		fmt.Fprintf(b, "replace %s => %s\n", flowRootModulePath, driverRoot)
		replacedModules[replacementSelector{path: flowRootModulePath}] = true

		if driverMod, err := os.ReadFile(filepath.Join(driverRoot, "go.mod")); err == nil {
			for _, directive := range goModReplaceDirectives(string(driverMod)) {
				selector, ok := replacementSelectorFromDirective(directive)
				if ok && workspaceReplaces[selector] {
					continue
				}
				if ok {
					replacedModules[selector] = true
				}
				b.WriteString(absolutizeReplace(driverRoot, directive))
				b.WriteString("\n")
			}
		}
	}

	// Generated modules run with GOWORK=off, so unversioned workspace providers
	// need the same local replacement that workspace mode would have supplied.
	for i := range reqs {
		r := &reqs[i]
		if r.IsLoose || r.ModuleRoot == "" || (r.IsLocal() && r.LocalPath == "") {
			continue
		}
		if !r.IsLocal() && (r.Version != "" || r.ModulePath == "") {
			continue
		}
		mod := modulePathForRequirement(*r)
		selector := replacementSelector{path: mod}
		if !workspaceReplaces[selector] && !replacedModules[selector] {
			replacedModules[selector] = true
			fmt.Fprintf(b, "replace %s => %s\n", mod, r.ModuleRoot)
		}
	}
	return replacedModules
}

func workspaceReplacementSelectors(goworkPath string) map[replacementSelector]bool {
	selectors := make(map[replacementSelector]bool)
	for _, replacement := range parseGoWork(goworkPath).replacementDirectives {
		selectors[replacementSelector{path: replacement.oldPath, version: replacement.oldVersion}] = true
	}
	return selectors
}

func writeWorkspaceReplaces(b *strings.Builder, goworkPath string, replacedModules map[replacementSelector]bool) {
	replacesFromWork := parseGoWork(goworkPath).replacementDirectives
	if len(replacesFromWork) == 0 {
		return
	}

	sort.Slice(replacesFromWork, func(i, j int) bool {
		left, right := replacesFromWork[i], replacesFromWork[j]
		if left.oldPath != right.oldPath {
			return left.oldPath < right.oldPath
		}
		return left.oldVersion < right.oldVersion
	})

	for _, replacement := range replacesFromWork {
		selector := replacementSelector{path: replacement.oldPath, version: replacement.oldVersion}
		if replacedModules[selector] {
			continue
		}
		fmt.Fprintf(b, "replace %s", replacement.oldPath)
		if replacement.oldVersion != "" {
			fmt.Fprintf(b, " %s", replacement.oldVersion)
		}
		fmt.Fprintf(b, " => %s", formatGoModPath(replacement.newPath))
		if replacement.newVersion != "" {
			fmt.Fprintf(b, " %s", replacement.newVersion)
		}
		b.WriteByte('\n')
		replacedModules[selector] = true
	}
}

func formatGoModPath(path string) string {
	if strings.ContainsAny(path, " \t\r\n\"") {
		return strconv.Quote(path)
	}
	return path
}

func replacementSelectorFromDirective(directive string) (replacementSelector, bool) {
	parts := strings.Fields(directive)
	if len(parts) < 4 || parts[0] != "replace" {
		return replacementSelector{}, false
	}
	selector := replacementSelector{path: parts[1]}
	if parts[2] != "=>" {
		selector.version = parts[2]
	}
	return selector, selector.path != ""
}

func writeCurrentModuleReplace(b *strings.Builder, sourceDir, driverRoot, goworkPath string, reqs []require.Requirement) {
	modulePath, root := currentModuleRequirement(sourceDir, reqs)
	if modulePath == "" || moduleReplacementExists(modulePath, driverRoot, goworkPath, reqs) {
		return
	}
	fmt.Fprintf(b, "replace %s => %s\n", modulePath, root)
}

func currentModuleRequirement(sourceDir string, reqs []require.Requirement) (resolvedModulePath, resolvedRoot string) {
	if sourceDir == "" {
		return "", ""
	}
	abs, err := filepath.Abs(sourceDir)
	if err != nil {
		return "", ""
	}
	root := FindModuleRoot(abs)
	if root == "" {
		return "", ""
	}
	modulePath, err := require.ReadModuleLine(filepath.Join(root, "go.mod"))
	if err != nil || modulePath == "" {
		return "", ""
	}
	for i := range reqs {
		r := &reqs[i]
		if !r.IsLocal() && !r.IsLoose && r.Version == "" && r.ModulePath == modulePath {
			return modulePath, root
		}
	}
	return "", ""
}

func moduleReplacementExists(modulePath, driverRoot, goworkPath string, reqs []require.Requirement) bool {
	if driverRoot != "" {
		if driverPath, err := require.ReadModuleLine(filepath.Join(driverRoot, "go.mod")); err == nil && driverPath == modulePath {
			return true
		}
		if driverModuleReplaces(driverRoot, modulePath) {
			return true
		}
	}
	for i := range reqs {
		r := &reqs[i]
		if r.IsLocal() && modulePathForRequirement(*r) == modulePath {
			return true
		}
	}
	gowork := parseGoWork(goworkPath)
	if gowork.useModules[modulePath] != "" {
		return true
	}
	for _, replacement := range gowork.replacementDirectives {
		if replacement.oldPath == modulePath && replacement.oldVersion == "" {
			return true
		}
	}
	return false
}

func driverModuleReplaces(driverRoot, modulePath string) bool {
	data, err := os.ReadFile(filepath.Join(driverRoot, "go.mod"))
	if err != nil {
		return false
	}
	for _, directive := range goModReplaceDirectives(string(data)) {
		selector, ok := replacementSelectorFromDirective(directive)
		if ok && selector.path == modulePath && selector.version == "" {
			return true
		}
	}
	return false
}

type goWorkInfo struct {
	useDirs               []string
	useModules            map[string]string
	localReplaceDirs      []string
	replacementDirectives []goWorkReplace
}

type goWorkReplace struct {
	oldPath    string
	oldVersion string
	newPath    string
	newVersion string
}

func parseGoWork(goworkPath string) goWorkInfo {
	info := goWorkInfo{useModules: make(map[string]string)}
	if goworkPath == "" {
		return info
	}

	data, err := os.ReadFile(goworkPath)
	if err != nil {
		return info
	}
	baseDir := filepath.Dir(goworkPath)
	work, err := modfile.ParseWork(goworkPath, data, nil)
	if err != nil {
		return info
	}
	for _, use := range work.Use {
		if use.Path != "" {
			info.useDirs = append(info.useDirs, absolutizeDir(baseDir, use.Path))
		}
	}
	for _, replacement := range work.Replace {
		oldPath := replacement.Old.Path
		newPath := replacement.New.Path
		if oldPath == "" || newPath == "" {
			continue
		}
		resolvedNewPath := newPath
		if modfile.IsDirectoryPath(newPath) {
			resolvedNewPath = absolutizeDir(baseDir, newPath)
			info.localReplaceDirs = append(info.localReplaceDirs, resolvedNewPath)
		}
		info.replacementDirectives = append(info.replacementDirectives, goWorkReplace{
			oldPath: oldPath, oldVersion: replacement.Old.Version,
			newPath: resolvedNewPath, newVersion: replacement.New.Version,
		})
	}

	for _, dir := range info.useDirs {
		goModPath := filepath.Join(dir, "go.mod")
		if modName, err := require.ReadModuleLine(goModPath); err == nil && modName != "" {
			info.useModules[modName] = dir
		}
	}

	return info
}

func absolutizeDir(base, p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return abs
}

func findGoWork(start string) string {
	if os.Getenv("GOWORK") == "off" {
		return ""
	}
	if explicit := os.Getenv("GOWORK"); explicit != "" && explicit != "auto" {
		//nolint:gosec // GOWORK is an explicit user-selected file path and is only inspected.
		if _, err := os.Stat(explicit); err == nil {
			return explicit
		}
	}

	curr := start
	if info, err := os.Stat(curr); err == nil && !info.IsDir() {
		curr = filepath.Dir(curr)
	}
	for {
		candidate := filepath.Join(curr, "go.work")
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
		parent := filepath.Dir(curr)
		if parent == curr {
			return ""
		}
		curr = parent
	}
}

func moduleRootOf(importPath string) string {
	importPath = strings.TrimSuffix(importPath, "/")
	if importPath == "" {
		return ""
	}
	parts := strings.Split(importPath, "/")
	if len(parts) >= 3 && strings.Contains(parts[0], ".") {
		return strings.Join(parts[:3], "/")
	}
	if len(parts) >= 2 {
		return strings.Join(parts[:2], "/")
	}
	return parts[0]
}

func modulePathForRequirement(r require.Requirement) string {
	if r.ModulePath != "" {
		return r.ModulePath
	}
	if modulePath := flowModulePathForPackage(r.Import); modulePath != "" {
		return modulePath
	}
	if !r.IsLocal() && r.Version != "" {
		return r.Import
	}
	return moduleRootOf(r.Import)
}

const flowRootModulePath = "github.com/nexssp/flow"

func flowModulePathForPackage(importPath string) string {
	if importPath == flowRootModulePath || strings.HasPrefix(importPath, flowRootModulePath+"/") {
		return flowRootModulePath
	}
	return ""
}

func absolutizeReplace(dir, line string) string {
	parts := strings.Fields(line)
	switch {
	case len(parts) == 4 && parts[2] == "=>":
		if isRelPath(parts[3]) {
			parts[3] = filepath.Join(dir, parts[3])
		}
	case len(parts) == 5 && parts[2] == "=>":
		if isRelPath(parts[4]) {
			parts[4] = filepath.Join(dir, parts[4])
		}
	}
	return strings.Join(parts, " ")
}

func goModReplaceDirectives(data string) []string {
	var directives []string
	inBlock := false
	for line := range strings.SplitSeq(data, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		if inBlock {
			if trimmed == ")" {
				inBlock = false
				continue
			}
			directives = append(directives, "replace "+trimmed)
			continue
		}
		if strings.HasPrefix(trimmed, "replace (") {
			inBlock = true
			continue
		}
		if strings.HasPrefix(trimmed, "replace ") {
			directives = append(directives, trimmed)
		}
	}
	return directives
}

func isRelPath(s string) bool {
	return strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../")
}

// harnessDriverRoot is linker-injected into generated harness binaries when
// they were built from a Flow source checkout. Harness executables live under
// the cache directory, outside that checkout, so walking the executable path
// cannot recover the development driver root by itself.
var harnessDriverRoot string

func resolveDriverInfo() (root, version string) {
	if harnessDriverRoot != "" {
		return harnessDriverRoot, ""
	}
	if r, err := selfModuleRoot(); err == nil {
		return r, ""
	}
	buildVersion := ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		buildVersion = bi.Main.Version
	}
	return "", resolveDriverVersion(Version, buildVersion)
}

func resolveDriverInfoForSource(sourceDir string) (root, version string) {
	root, version = resolveDriverInfo()
	return resolveDriverInfoWithSource(root, version, sourceDir)
}

// SourceDriverRoot returns the local Flow module root when this binary was
// built from, or is running inside, a Flow source checkout (for example a
// development build started with `go run` in the Flow repository). It is
// empty for released binaries and for binaries running outside a Flow tree.
// Callers use it to tell "the Flow sources under development" apart from an
// installed development build.
func SourceDriverRoot(sourceDir string) string {
	root, _ := resolveDriverInfoForSource(sourceDir)
	return root
}

func resolveDriverInfoWithSource(driverRoot, driverVersion, sourceDir string) (resolvedRoot, resolvedVersion string) {
	if driverRoot != "" || usableDriverVersion(driverVersion) || sourceDir == "" {
		return driverRoot, driverVersion
	}
	abs, err := filepath.Abs(sourceDir)
	if err != nil {
		return driverRoot, driverVersion
	}
	resolvedRoot = FindModuleRoot(abs)
	if resolvedRoot == "" {
		return "", driverVersion
	}
	modulePath, err := require.ReadModuleLine(filepath.Join(resolvedRoot, "go.mod"))
	if err != nil || modulePath != flowRootModulePath {
		return "", driverVersion
	}
	return resolvedRoot, ""
}

func resolveDriverVersion(linkerVersion, buildVersion string) string {
	if usableDriverVersion(linkerVersion) {
		return linkerVersion
	}
	if usableDriverVersion(buildVersion) {
		return buildVersion
	}
	return ""
}

func usableDriverVersion(version string) bool {
	return version != "" && version != "dev" && version != "(devel)"
}

func validateDriverInfo(root, version string) error {
	if root != "" || usableDriverVersion(version) {
		return nil
	}
	return errors.New("harness: Flow module version is unavailable outside the source tree; run from a Flow source checkout or use a versioned build")
}

func selfModuleRoot() (string, error) {
	if exe, err := os.Executable(); err == nil {
		if root := walkForModule(exe); root != "" {
			return root, nil
		}
	}
	if wd, err := os.Getwd(); err == nil {
		if root := walkForModule(wd); root != "" {
			return root, nil
		}
	}
	return "", errors.New("harness: nexssp/flow module root not found")
}

func walkForModule(start string) string {
	current := start
	if info, err := os.Stat(current); err == nil && !info.IsDir() {
		current = filepath.Dir(current)
	}
	for {
		data, err := os.ReadFile(filepath.Join(current, "go.mod"))
		if err == nil && strings.Contains(string(data), "module github.com/nexssp/flow") {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
	}
}
