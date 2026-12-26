package builder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nexssp/flow/compiler"
	goactionscodegen "github.com/nexssp/flow/extensions/goactions/codegen"
	"github.com/nexssp/flow/extensions/require"
	"github.com/nexssp/flow/runner"
)

type buildOptions struct {
	output      string
	debug       bool
	noTrimpath  bool
	allBundles  bool
	precompiled bool
	help        bool
	positional  []string
}

type nativeBundleInfo struct {
	id      string
	pkg     string
	alias   string
	options map[string]string
}

func runBuild(args []string) int {
	return RunBuild(context.Background(), args, SourceRequires)
}

type BuildCompiler func(context.Context, string, string) (runner.Compilation, error)

// RunBuild builds the workflow binary using the supplied requirement resolver.
// The resolver is injected by the CLI so its active native bundle set is honored.
func RunBuild(ctx context.Context, args []string, sourceRequires func(context.Context, string) ([]require.Requirement, error)) int {
	return RunBuildWithCompiler(ctx, args, sourceRequires, nil)
}

// RunBuildWithCompiler adds the build-time Flow compiler needed by the
// opt-in --precompiled backend. The normal source-embedded build remains the
// default and does not invoke this callback.
func RunBuildWithCompiler(
	ctx context.Context,
	args []string,
	sourceRequires func(context.Context, string) ([]require.Requirement, error),
	compile BuildCompiler,
) int {
	if sourceRequires == nil {
		sourceRequires = SourceRequires
	}
	started := time.Now()
	opts, rc := parseBuildArgs(args)
	if rc != 0 {
		return rc
	}
	if opts.help {
		return 0
	}
	if len(opts.positional) < 1 {
		return fatalf("usage: nflow build <file.nflow> [-o <output>] [--debug]")
	}
	nflowPath, err := resolveInputPath(opts.positional[0])
	if err != nil {
		return fatalf("%v", err)
	}
	fmt.Fprintf(os.Stderr, "📖 nflow: reading %s\n", filepath.Base(nflowPath))
	src, err := os.ReadFile(nflowPath)
	if err != nil {
		return buildFail("read", err)
	}
	fmt.Fprintf(os.Stderr, "🔎 nflow: resolving @require directives\n")
	reqs, err := sourceRequires(ctx, nflowPath)
	if err != nil {
		return buildFail("requires", err)
	}
	printRequires(reqs)
	var generated *generatedKernelProgram
	if opts.precompiled {
		if validationErr := validatePrecompiledRequirements(reqs); validationErr != nil {
			return buildFail("precompiled requirements", validationErr)
		}
		if compile == nil {
			return buildFail("compile", errors.New("--precompiled requires the Flow CLI compiler; use the nflow build command"))
		}
		fmt.Fprintf(os.Stderr, "🧠 nflow: compiling Flow for Go generation\n")
		compiled, compileErr := compile(ctx, string(src), nflowPath)
		if compileErr != nil {
			return buildFail("compile", compileErr)
		}
		sourceName, nameErr := relativeBuildSourceName(filepath.Dir(nflowPath), nflowPath)
		if nameErr != nil {
			return buildFail("source name", nameErr)
		}
		generatedProgram, generateErr := generateKernelProgram(string(src), compiled, sourceName)
		if generateErr != nil {
			return buildFail("Go generation", generateErr)
		}
		generated = &generatedProgram
	}
	binName, err := resolveBuildOutputPath(nflowPath, opts.output)
	if err != nil {
		return fatalf("%v", err)
	}
	fmt.Fprintf(os.Stderr, "📂 nflow: output %s\n", binName)
	fmt.Fprintf(os.Stderr, "🧱 nflow: staging build directory\n")
	buildDir, err := stageBuildDirWithProgram(ctx, nflowPath, src, reqs, opts, generated)
	if err != nil {
		return buildFail("stage", err)
	}
	defer func() {
		if cleanupErr := removeBuildDir(buildDir); cleanupErr != nil {
			fmt.Fprintf(os.Stderr, "⚠ nflow: cleanup build directory %s: %v\n", buildDir, cleanupErr)
		}
	}()
	buildStart := time.Now()
	if err = linkBinary(ctx, buildDir, nflowPath, binName, opts); err != nil {
		return buildFail("build", err)
	}
	info, err := os.Stat(binName)
	if err != nil {
		return fatalf("built binary missing at %s: %v", binName, err)
	}
	fmt.Fprintf(os.Stderr, "✓ nflow: built %s (%s, linked in %s, total %s)\n",
		binName, humanBytes(info.Size()), time.Since(buildStart).Round(time.Millisecond), time.Since(started).Round(time.Millisecond))
	return 0
}

func resolveInputPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	if _, err := os.Stat(abs); err != nil {
		return "", fmt.Errorf("read %s: %w", p, err)
	}
	return abs, nil
}

func printRequires(reqs []require.Requirement) {
	if len(reqs) == 0 {
		fmt.Fprintf(os.Stderr, "   • no external modules\n")
		return
	}
	for i := range reqs {
		r := &reqs[i]
		switch {
		case r.IsLoose:
			fmt.Fprintf(os.Stderr, "   • loose package: %s\n", r.LocalPath)
		case r.IsLocal():
			fmt.Fprintf(os.Stderr, "   • local module: %s\n", r.Import)
		default:
			fmt.Fprintf(os.Stderr, "   • remote module: %s@%s\n", r.Import, r.Version)
		}
	}
}

func validatePrecompiledRequirements(reqs []require.Requirement) error {
	for i := range reqs {
		requirement := &reqs[i]
		if require.IsRegisteredInProcessRequirement(*requirement) {
			continue
		}
		return fmt.Errorf("precompiled build does not yet support external @require %q because external bundles have no parser-free runtime constructor; use nflow build without --precompiled", requirement.Import)
	}
	return nil
}

func resolveBuildOutputPath(nflowPath, out string) (string, error) {
	binName := out
	if binName == "" {
		base := strings.TrimSuffix(filepath.Base(nflowPath), filepath.Ext(nflowPath))
		binName = base + exeSuffix()
	}

	abs, err := filepath.Abs(binName)
	if err != nil {
		return "", fmt.Errorf("resolve output path: %w", err)
	}
	if sameBuildInputOutput(nflowPath, abs) {
		return "", fmt.Errorf("output path %s refers to the input workflow; choose a different output path", abs)
	}
	abs = ensureExeSuffix(abs)

	if sameBuildInputOutput(nflowPath, abs) {
		return "", fmt.Errorf("output path %s refers to the input workflow; choose a different output path", abs)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", fmt.Errorf("create output directory %s: %w", filepath.Dir(abs), err)
	}
	return abs, nil
}

func sameBuildInputOutput(inputPath, outputPath string) bool {
	inputInfo, err := os.Stat(inputPath)
	if err != nil {
		return false
	}
	if outputInfo, statErr := os.Stat(outputPath); statErr == nil && os.SameFile(inputInfo, outputInfo) {
		return true
	}

	inputReal, err := filepath.EvalSymlinks(inputPath)
	if err != nil {
		return false
	}
	outputReal, err := filepath.EvalSymlinks(outputPath)
	if err == nil {
		return filepath.Clean(inputReal) == filepath.Clean(outputReal)
	}
	if !os.IsNotExist(err) {
		return false
	}
	parentReal, err := filepath.EvalSymlinks(filepath.Dir(outputPath))
	if err != nil {
		return false
	}
	return filepath.Clean(inputReal) == filepath.Join(parentReal, filepath.Base(outputPath))
}

func stageBuildDir(
	ctx context.Context,
	nflowPath string,
	src []byte,
	reqs []require.Requirement,
) (buildDirResult string, stageErr error) {
	return stageBuildDirWithProgram(ctx, nflowPath, src, reqs, buildOptions{}, nil)
}

func stageBuildDirWithProgram(
	ctx context.Context,
	nflowPath string,
	src []byte,
	reqs []require.Requirement,
	opts buildOptions,
	generated *generatedKernelProgram,
) (buildDirResult string, stageErr error) {
	driverRoot, driverVersion := resolveDriverInfoForSource(filepath.Dir(nflowPath))
	if err := validateDriverInfo(driverRoot, driverVersion); err != nil {
		return "", err
	}
	flowDir := filepath.Dir(nflowPath)
	goworkPath := findGoWork(flowDir)
	ctx = compiler.WithSourceLoader(ctx, buildSourceLoader{root: flowDir})
	sourceSnapshot := newBuildSourceSnapshot(flowDir)
	graphCtx := compiler.WithPreprocessObserver(ctx, sourceSnapshot.observe)
	allRequirements, sourceBundles, cleanupSources, err := buildStandaloneSourceGraph(graphCtx, nflowPath, reqs, driverRoot, driverVersion, goworkPath, flowDir)
	if err != nil {
		return "", fmt.Errorf("source graph: %w", err)
	}
	cleanupSourcesPending := cleanupSources != nil
	defer func() {
		if cleanupSourcesPending {
			if cleanupErr := cleanupSources(); cleanupErr != nil {
				stageErr = errors.Join(stageErr, fmt.Errorf("source graph cleanup: %w", cleanupErr))
			}
		}
	}()
	if sourceSnapshot.err != nil {
		return "", fmt.Errorf("source graph: %w", sourceSnapshot.err)
	}
	rootSourceName, err := relativeBuildSourceName(flowDir, nflowPath)
	if err != nil {
		return "", fmt.Errorf("source graph: root source name: %w", err)
	}
	if graphRoot, exists := sourceSnapshot.files[rootSourceName]; !exists || graphRoot != string(src) {
		return "", fmt.Errorf("build source changed during build: %s", rootSourceName)
	}
	resolvedReqs, err := resolveRequirementPackagesWithContext(ctx, allRequirements, driverRoot, driverVersion, goworkPath, flowDir)
	if err != nil {
		return "", err
	}
	packageSourceSnapshot := make(map[string]string, len(sourceSnapshot.files))
	for name, content := range sourceSnapshot.files {
		packageSourceSnapshot[name] = content
	}
	packageSourceSnapshot[rootSourceName] = rewriteEmbeddedRequires(string(src), flowDir, resolvedReqs)
	external := filterExternalRequires(resolvedReqs)
	buildDir, err := os.MkdirTemp("", "nflow-build-*")
	if err != nil {
		return "", fmt.Errorf("temp: %w", err)
	}
	keepBuildDir := false
	defer func() {
		if !keepBuildDir {
			if cleanupErr := removeBuildDir(buildDir); cleanupErr != nil {
				stageErr = errors.Join(stageErr, fmt.Errorf("build directory cleanup: %w", cleanupErr))
			}
		}
	}()
	if err := stageBuildArtifacts(ctx, buildDir, nflowPath, src, resolvedReqs, sourceBundles, external, driverRoot, driverVersion, goworkPath, flowDir, opts, generated, packageSourceSnapshot); err != nil {
		return "", err
	}
	cleanupErr := cleanupSources()
	cleanupSourcesPending = false
	if cleanupErr != nil {
		return "", fmt.Errorf("source graph cleanup: %w", cleanupErr)
	}
	keepBuildDir = true
	return buildDir, nil
}

func removeBuildDir(path string) error {
	parent, name := filepath.Dir(path), filepath.Base(path)
	root, err := os.OpenRoot(parent)
	if err != nil {
		return fmt.Errorf("open parent directory %s: %w", parent, err)
	}
	defer root.Close()
	if err := root.RemoveAll(name); err != nil {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}

func stageBuildArtifacts(
	ctx context.Context,
	buildDir, nflowPath string,
	src []byte,
	resolvedReqs []require.Requirement,
	sourceBundles []compiler.Bundle,
	external []require.Requirement,
	driverRoot, driverVersion, goworkPath, flowDir string,
	opts buildOptions,
	generated *generatedKernelProgram,
	expectedSourceSnapshot map[string]string,
) error {
	imports, err := prepareBundleImports(buildDir, external)
	if err != nil {
		return fmt.Errorf("bundles: %w", err)
	}
	buildRoot, err := os.OpenRoot(buildDir)
	if err != nil {
		return fmt.Errorf("open build directory: %w", err)
	}
	defer buildRoot.Close()
	embeddedSource := rewriteEmbeddedRequires(string(src), flowDir, resolvedReqs)
	sources, sourceFiles, err := packageBuildSourcesWithSnapshot(ctx, nflowPath, embeddedSource, resolvedReqs, expectedSourceSnapshot, sourceBundles)
	if err != nil {
		return fmt.Errorf("source graph: %w", err)
	}
	usedNative, err := nativeBundlesForSources(sources, resolvedReqs, opts.allBundles)
	if err != nil {
		return fmt.Errorf("bundle plan: %w", err)
	}
	var goActions goactionscodegen.Generated
	if generated != nil {
		goActions = generated.goActions
	} else {
		goActions, err = goActionsForRoot(sources, nflowPath)
		if err != nil {
			return err
		}
	}
	mod := harnessGoMod(driverRoot, driverVersion, goworkPath, external, flowDir)
	if importErr := validateGoActionImports(goActions, mod); importErr != nil {
		return importErr
	}
	for _, generatedFile := range goActions.Files {
		if writeErr := writeBuildFile(buildRoot, generatedFile.Path, []byte(generatedFile.Content)); writeErr != nil {
			return fmt.Errorf("generated Go actions %s: %w", generatedFile.Path, writeErr)
		}
	}
	if manifestErr := writeBuildManifest(buildRoot, sourceFiles, generated); manifestErr != nil {
		return manifestErr
	}
	sourceName, err := relativeBuildSourceName(flowDir, nflowPath)
	if err != nil {
		return fmt.Errorf("source name: %w", err)
	}
	mainSource, err := buildStageMain(buildRoot, sourceFiles, generated, usedNative, imports, sourceName, opts, mod, len(goActions.Files) != 0)
	if err != nil {
		return err
	}
	if err := writeBuildFile(buildRoot, "main.go", []byte(mainSource)); err != nil {
		return fmt.Errorf("main.go: %w", err)
	}
	if err := writeBuildFile(buildRoot, "go.mod", []byte(mod)); err != nil {
		return fmt.Errorf("go.mod: %w", err)
	}
	return nil
}

func writeBuildManifest(root *os.Root, sourceFiles map[string]string, generated *generatedKernelProgram) error {
	if generated != nil {
		return nil
	}
	manifest, err := json.Marshal(compiler.SourceMap(sourceFiles))
	if err != nil {
		return fmt.Errorf("source manifest: %w", err)
	}
	if err := writeBuildFile(root, "sources.json", manifest); err != nil {
		return fmt.Errorf("source manifest: %w", err)
	}
	return nil
}

func buildStageMain(root *os.Root, sourceFiles map[string]string, generated *generatedKernelProgram, usedNative []nativeBundleInfo, imports []bundleImport, sourceName string, opts buildOptions, mod string, hasGoActions bool) (string, error) {
	mainSource := buildMain(usedNative, imports, sourceName, hasGoActions)
	if generated == nil {
		rootSource, ok := sourceFiles[sourceName]
		if !ok {
			return "", fmt.Errorf("source graph: root source %q is missing from snapshot", sourceName)
		}
		if err := writeBuildFile(root, "workflow.nflow", []byte(rootSource)); err != nil {
			return "", fmt.Errorf("embed: %w", err)
		}
		return mainSource, nil
	}
	generated.sourceName = sourceName
	generatedBundles, err := precompiledRuntimeBundles(usedNative, opts.allBundles)
	if err != nil {
		return "", err
	}
	mainSource, err = buildGeneratedMain(generatedBundles, imports, sourceName, hasGoActions)
	if err != nil {
		return "", fmt.Errorf("main.go: %w", err)
	}
	hash := generatedArtifactHash(*generated, mainSource, mod)
	if err := writeBuildFile(root, "program_generated.go", []byte(generatedProgramSource(*generated, hash))); err != nil {
		return "", fmt.Errorf("generated program: %w", err)
	}
	return mainSource, nil
}

func buildStandaloneSourceGraph(ctx context.Context, nflowPath string, requirements []require.Requirement, driverRoot, driverVersion, goworkPath, flowDir string) ([]require.Requirement, []compiler.Bundle, func() error, error) {
	sources, allRequirements, bundles, cleanup, err := buildHarnessSourceGraphWithBundleModules(
		ctx, []string{nflowPath}, requirements, driverRoot, driverVersion, goworkPath, flowDir,
	)
	if err != nil {
		return nil, nil, nil, err
	}
	err = rejectStandaloneBuildBundleSourceRequirements(sources)
	if err != nil {
		if cleanup != nil {
			err = errors.Join(err, cleanup())
		}
		return nil, nil, nil, err
	}
	return allRequirements, bundles, cleanup, nil
}

func rejectStandaloneBuildBundleSourceRequirements(sources []compiler.BuildSource) error {
	for _, source := range sources {
		if !strings.HasPrefix(source.File, "bundle://") {
			continue
		}
		declarations := require.DirectDeclarations(source.Metadata)
		for i := range declarations {
			declaration := declarations[i]
			if !declaration.Requirement.IsLocal() {
				continue
			}
			return compiler.SourceError(
				compiler.Position{File: source.File, Line: declaration.Line},
				"standalone nflow build cannot package %q from a bundle source module: local @require directives need the original source tree at runtime; use nflow run or a versioned module",
				declaration.SourceLine,
			)
		}
	}
	return nil
}

func writeBuildFile(root *os.Root, name string, contents []byte) error {
	if directory := filepath.Dir(name); directory != "." {
		if err := root.MkdirAll(directory, 0o755); err != nil {
			return err
		}
	}
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(contents)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func rewriteEmbeddedRequires(source, flowDir string, requirements []require.Requirement) string {
	localImports := embeddedLocalImports(requirements)
	if len(localImports) == 0 {
		return source
	}

	lines := strings.SplitAfter(source, "\n")
	for i, line := range lines {
		if rewritten, ok := rewriteEmbeddedRequireLine(line, flowDir, localImports); ok {
			lines[i] = rewritten
		}
	}
	return strings.Join(lines, "")
}

func embeddedLocalImports(requirements []require.Requirement) map[string]string {
	imports := make(map[string]string)
	for i := range requirements {
		r := &requirements[i]
		if r.IsLocal() {
			imports[filepath.Clean(r.LocalPath)] = r.Import
		}
	}
	return imports
}

func rewriteEmbeddedRequireLine(line, flowDir string, localImports map[string]string) (string, bool) {
	start, end, ok := embeddedRequireTargetBounds(line)
	if !ok {
		return "", false
	}
	rawTarget := line[start:end]
	resolved, err := resolveEmbeddedRequireTarget(rawTarget, flowDir)
	if err != nil {
		return "", false
	}
	importPath, ok := localImports[resolved]
	if !ok {
		return "", false
	}
	if quote := embeddedRequireQuote(rawTarget); quote != 0 {
		importPath = string(quote) + importPath + string(quote)
	}
	return line[:start] + importPath + line[end:], true
}

func embeddedRequireTargetBounds(line string) (start, end int, ok bool) {
	trimmed := strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(trimmed, "@require") {
		return 0, 0, false
	}
	targetStart := len(line) - len(trimmed) + len("@require")
	for targetStart < len(line) && (line[targetStart] == ' ' || line[targetStart] == '\t') {
		targetStart++
	}
	targetEnd := targetStart
	for targetEnd < len(line) && !isEmbeddedRequireDelimiter(line[targetEnd]) {
		targetEnd++
	}
	return targetStart, targetEnd, targetStart != targetEnd
}

func isEmbeddedRequireDelimiter(char byte) bool {
	return char == ' ' || char == '\t' || char == '{' || char == '\n' || char == '\r'
}

func resolveEmbeddedRequireTarget(rawTarget, flowDir string) (string, error) {
	target := strings.Trim(rawTarget, `"'`)
	if !filepath.IsAbs(target) {
		target = filepath.Join(flowDir, target)
	}
	resolved, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}

func embeddedRequireQuote(rawTarget string) byte {
	if len(rawTarget) < 2 {
		return 0
	}
	quote := rawTarget[0]
	if (quote == '"' || quote == '\'') && rawTarget[len(rawTarget)-1] == quote {
		return quote
	}
	return 0
}

func linkBinary(ctx context.Context, buildDir, nflowPath, binName string, opts buildOptions) error {
	version, commit, builtAt, err := resolveBuildVersion(ctx, filepath.Dir(nflowPath))
	if err != nil {
		return fmt.Errorf("resolve build metadata: %w", err)
	}
	ldflags := linkerFlags(opts, version, commit, builtAt)

	fmt.Fprintf(os.Stderr, "🔨 nflow: linking %s%s\n",
		filepath.Base(binName),
		buildModeDescription(opts),
	)
	return runGoContext(ctx, buildDir, buildArgs(binName, opts, ldflags)...)
}

func buildArgs(binName string, opts buildOptions, ldflags string) []string {
	// The generated module intentionally has no precomputed go.sum. Resolve
	// modules as part of the final build so Go follows only the generated
	// program's import graph instead of tidying the driver's full graph.
	args := []string{"build", "-p=" + strconv.Itoa(goBuildParallelism()), "-mod=mod"}
	if opts.precompiled {
		args = append(args, "-tags=flow_precompiled")
	}

	if !opts.noTrimpath {
		args = append(args, "-trimpath")
	}
	if opts.debug {
		args = append(args, "-ldflags="+ldflags)
	} else {
		args = append(args, "-buildvcs=false", "-ldflags="+ldflags)
	}

	args = append(args, "-o", binName, ".")
	return args
}

func linkerFlags(opts buildOptions, version, commit, builtAt string) string {
	flags := []string{
		"-X main.Version=" + version,
		"-X main.Commit=" + commit,
		"-X main.BuiltAt=" + builtAt,
	}
	if !opts.debug {
		flags = append([]string{"-s", "-w"}, flags...)
	}
	return strings.Join(flags, " ")
}

func buildModeDescription(opts buildOptions) string {
	if opts.allBundles {
		return "  (all native bundles linked)"
	}
	switch {
	case opts.debug:
		return "  (debug — symbols kept)"
	case opts.noTrimpath:
		return "  (release, full paths)"
	default:
		return "  (release, tree-shaken, symbols stripped)"
	}
}

func resolveBuildVersion(ctx context.Context, flowDir string) (version, commit, builtAt string, err error) {
	version, commit, builtAt = ResolvedBuildInfo()
	if epochTime, set, epochErr := sourceDateEpochTime(); epochErr != nil {
		return "", "", "", epochErr
	} else if set {
		builtAt = epochTime
	}

	if flowDir == "" {
		return version, commit, builtAt, nil
	}

	if version == "" || version == "dev" || version == "unknown" {
		gitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if v := gitDescribe(gitCtx, flowDir); v != "" && v != "dev" {
			version = v
		}
		cancel()
	}

	if commit == "" || commit == unknownValue {
		gitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if c := gitCommit(gitCtx, flowDir); c != "" && c != unknownValue {
			commit = c
		}
		cancel()
	}

	if builtAt == "" || builtAt == unknownValue {
		builtAt = time.Now().UTC().Format(time.RFC3339)
	}

	return version, commit, builtAt, nil
}

func sourceDateEpochTime() (timestamp string, set bool, err error) {
	value, set := os.LookupEnv("SOURCE_DATE_EPOCH")
	if !set {
		return "", false, nil
	}
	if value == "" {
		return "", true, errors.New("SOURCE_DATE_EPOCH must be a non-negative base-10 integer number of seconds")
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return "", true, errors.New("SOURCE_DATE_EPOCH must be a non-negative base-10 integer number of seconds")
		}
	}
	seconds, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return "", true, fmt.Errorf("SOURCE_DATE_EPOCH is outside the supported Unix timestamp range: %w", err)
	}
	date := time.Unix(seconds, 0).UTC()
	if date.Year() < 1 || date.Year() > 9999 {
		return "", true, errors.New("SOURCE_DATE_EPOCH must represent a year from 0001 through 9999")
	}
	return date.Format(time.RFC3339), true, nil
}

func ensureExeSuffix(path string) string {
	if runtime.GOOS != "windows" {
		return path
	}
	if strings.EqualFold(filepath.Ext(path), ".exe") {
		return path
	}
	return path + ".exe"
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for nn := n / unit; nn >= unit; nn /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func buildOptionValue(args []string, index int) (string, bool) {
	if index < 0 || index >= len(args) {
		return "", false
	}
	return args[index], true
}

func parseBuildArgs(args []string) (opts buildOptions, rc int) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-o" || a == "--output":
			value, ok := buildOptionValue(args, i+1)
			if !ok || value == "" || strings.HasPrefix(value, "-") {
				return opts, fatalf("build: flag %s requires a value", a)
			}
			i++
			opts.output = value
		case strings.HasPrefix(a, "-o="):
			opts.output = strings.TrimPrefix(a, "-o=")
			if opts.output == "" {
				return opts, fatalf("build: flag -o requires a value")
			}
		case strings.HasPrefix(a, "--output="):
			opts.output = strings.TrimPrefix(a, "--output=")
			if opts.output == "" {
				return opts, fatalf("build: flag --output requires a value")
			}

		case a == "--debug" || a == "-d":
			opts.debug = true
		case a == "--no-trimpath":
			opts.noTrimpath = true
		case a == "--all-bundles":
			opts.allBundles = true
		case a == "--precompiled":
			opts.precompiled = true

		case a == flagHelp || a == flagHelpShort:
			opts.help = true
			printBuildHelp()
			return opts, 0

		case strings.HasPrefix(a, "-"):
			return opts, fatalf("build: unknown flag %s", a)

		default:
			opts.positional = append(opts.positional, a)
		}
	}
	return opts, 0
}

const buildHelpText = `Usage: nflow build <file.nflow> [-o <output>] [--debug] [--no-trimpath] [--all-bundles] [--precompiled]

Build a standalone executable with the workflow source embedded. The generated
program includes Flow's compiler and runner and compiles the embedded workflow
at startup. By default, the builder links only native bundles used by the
workflow. Binary size varies with the workflow, bundles, target platform, and
Go toolchain.

The opt-in --precompiled mode generates Go for a deliberately limited subset
of Flow pipelines. It excludes the .nflow source and skips Flow parsing and
compilation at startup. Unsupported syntax fails the build with a diagnostic.

Flags:
  -o, --output <path>   Output binary path. Defaults to the source
                        filename; on Windows, ".exe" is appended
                        automatically if missing.

  --debug, -d           Keep symbols and DWARF debug info. Larger
                        binary (typically +30-40%), real stack traces.

  --no-trimpath         Keep full source paths in the binary. Off by
                        default; useful when the binary and its source
                        tree live on the same machine.

  --all-bundles         Link all native bundles, not only those selected for
                        the workflow.

  --precompiled         Generate a source-free executable for supported bare
                        action pipelines. Experimental; default build is unchanged.

Release builds strip symbols (-s -w), use trimpath, and disable buildvcs
metadata. Go's linker removes unreachable code.
`

func printBuildHelp() {
	fmt.Fprint(os.Stderr, buildHelpText)
}

func buildFail(step string, err error) int {
	fmt.Fprintf(os.Stderr, "✗ nflow: %s: %v\n", step, err)
	return 1
}

func writeStandaloneNativeBundle(builder *strings.Builder, bundle nativeBundleInfo, index int) {
	if len(bundle.options) == 0 && bundle.alias == "" {
		fmt.Fprintf(builder, "\t\tnative%d.Bundle(nil),\n", index)
		return
	}

	fmt.Fprintf(builder, "\t\tfunc() compiler.Bundle {\n\t\t\tbundle := native%d.Bundle(%s)\n", index, goStringMapLiteral(bundle.options))
	if bundle.alias != "" {
		fmt.Fprintf(builder, "\t\t\tbundle.Alias = %s\n", strconv.Quote(bundle.alias))
	}
	builder.WriteString("\t\t\treturn bundle\n\t\t}(),\n")
}

func writeStandaloneRuntimeBundle(builder *strings.Builder, bundle nativeBundleInfo, index int) {
	constructor := runtimeBundleConstructor(bundle.pkg)
	if len(bundle.options) == 0 && bundle.alias == "" {
		fmt.Fprintf(builder, "\t\tnative%d.%s(nil),\n", index, constructor)
		return
	}

	fmt.Fprintf(builder, "\t\tfunc() compiler.RuntimeBundle {\n\t\t\tbundle := native%d.%s(%s)\n", index, constructor, goStringMapLiteral(bundle.options))
	if bundle.alias != "" {
		fmt.Fprintf(builder, "\t\t\tbundle.Alias = %s\n", strconv.Quote(bundle.alias))
	}
	builder.WriteString("\t\t\treturn bundle\n\t\t}(),\n")
}

func runtimeBundleConstructor(packagePath string) string {
	if packagePath == "github.com/nexssp/flow/extensions/runtime" {
		return "PrecompiledBundle"
	}
	return "RuntimeBundle"
}

func goStringMapLiteral(values map[string]string) string {
	if len(values) == 0 {
		return "nil"
	}

	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var literal strings.Builder
	literal.WriteString("map[string]string{")
	for _, key := range keys {
		fmt.Fprintf(&literal, "%s: %s,", strconv.Quote(key), strconv.Quote(values[key]))
	}
	literal.WriteByte('}')
	return literal.String()
}

func buildMain(usedBundles []nativeBundleInfo, imports []bundleImport, sourceName string, hasGoActions bool) string {
	var b strings.Builder
	b.WriteString(`package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/runner"
`)

	for i, bundle := range usedBundles {
		fmt.Fprintf(&b, "\tnative%d %q\n", i, bundle.pkg)
	}
	writeBundleImports(&b, imports)
	if hasGoActions {
		fmt.Fprintf(&b, "\tgoactionsgen %q\n", goactionscodegen.GeneratedImportPath)
	}

	b.WriteString(")\n")
	fmt.Fprintf(&b, "const sourceName = %q\n", sourceName)
	b.WriteString(`
//go:embed workflow.nflow
var embedded string

//go:embed sources.json
var sourceManifest []byte

var (
	Version = "dev"
	Commit  = "unknown"
	BuiltAt = "unknown"
)

func main() {
	var sourceFiles compiler.SourceMap
	if err := json.Unmarshal(sourceManifest, &sourceFiles); err != nil {
		fmt.Fprintf(os.Stderr, "source manifest: %v\n", err)
		os.Exit(2)
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version":
			if !embeddedDeclaresCLICommand(sourceFiles, os.Args[1]) {
				fmt.Printf("flow binary (version: %s, commit: %s, built at: %s)\n", Version, Commit, BuiltAt)
				os.Exit(0)
			}
		}
	}

	durability, runArgs, err := runner.ParseDurabilityOptions(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "run options: %v\n", err)
			os.Exit(2)
		}
		approvalToken, runArgs, err := runner.ParseApprovalOption(runArgs)
		if err != nil {
			fmt.Fprintf(os.Stderr, "run options: %v\n", err)
			os.Exit(2)
		}
		payload := map[string]any{}
		var flags []string
		opts := runner.Opts{ApprovalToken: approvalToken}
		showBanner := true
		for i := 0; i < len(runArgs); i++ {
			arg := runArgs[i]
			switch {
			case arg == "--assert":
				if i+1 >= len(runArgs) || strings.HasPrefix(runArgs[i+1], "--") {
					fmt.Fprintln(os.Stderr, "run options: --assert requires an expression")
					os.Exit(2)
				}
				i++
				opts.Asserts = append(opts.Asserts, runArgs[i])
				flags = append(flags, arg, runArgs[i])
			case strings.HasPrefix(arg, "--assert="):
				expression := strings.TrimPrefix(arg, "--assert=")
				if strings.TrimSpace(expression) == "" {
					fmt.Fprintln(os.Stderr, "run options: --assert requires an expression")
					os.Exit(2)
				}
				opts.Asserts = append(opts.Asserts, expression)
				flags = append(flags, arg)
			case arg == "--info" || arg == "-info":
				opts.Info = true
				showBanner = false
				flags = append(flags, arg)
		case arg == "info" && i == 0:
			if embeddedDeclaresCLICommand(sourceFiles, arg) {
				flags = append(flags, arg)
			} else {
					opts.Info = true
					showBanner = false
				}
			case arg == "--json":
				showBanner = false
				flags = append(flags, arg)
			case arg == "--suppress-output":
				opts.Stdout = io.Discard
				showBanner = false
			case strings.HasPrefix(arg, "{"):
				if err := json.Unmarshal([]byte(arg), &payload); err != nil {
					fmt.Fprintf(os.Stderr, "invalid JSON payload: %v\n", err)
					os.Exit(2)
				}
			default:
				if isSeparatedFlag(arg) && !isStandaloneSwitch(arg) {
					if i+1 < len(runArgs) {
						next := runArgs[i+1]
						if !isStandaloneSwitch(next) && !(isSwitchLike(next) && !isNegativeNumber(next)) {
							i++
							flags = append(flags, arg+"="+next)
							continue
						}
					}
					// A bare flag may be a boolean schema input; leave its
					// interpretation to the workflow CLI.
					flags = append(flags, arg)
					continue
				}
				flags = append(flags, arg)
			}
		}
	if showBanner {
		fmt.Fprintf(os.Stderr, "nexssflow %s (built %s)\n", Version, BuiltAt)
	}

	bundles := []compiler.Bundle{
`)
	for i := range usedBundles {
		writeStandaloneNativeBundle(&b, usedBundles[i], i)
	}
	if hasGoActions {
		b.WriteString("\tgoactionsgen.Bundle(),\n")
	}
	b.WriteString(`	}

		host := runner.NewHost()
		closeHost := func() error { return host.Shutdown(context.Background()) }
		if err := host.OwnAll(bundles); err != nil {
			fmt.Fprintf(os.Stderr, "host error: %v\n", err)
			if shutdownErr := closeHost(); shutdownErr != nil {
				fmt.Fprintf(os.Stderr, "host shutdown: %v\n", shutdownErr)
			}
			os.Exit(2)
	}
`)

	if len(imports) > 0 {
		b.WriteString(`
	adopt := func(bundle compiler.Bundle) error {
		if err := host.Own(bundle); err != nil {
			return err
		}
		bundles = append(bundles, bundle)
		return nil
	}

	constructExternal := func() error {
`)
		writeBundleConstruction(&b, imports)
		b.WriteString(`		return nil
	}
		if err := constructExternal(); err != nil {
			fmt.Fprintf(os.Stderr, "bundle error: %v\n", err)
			if shutdownErr := closeHost(); shutdownErr != nil {
				fmt.Fprintf(os.Stderr, "host shutdown: %v\n", shutdownErr)
			}
			os.Exit(2)
	}
`)
	}

	b.WriteString(`
	cfg, err := runner.BuildConfig(bundles)
		if err != nil {
			fmt.Fprintf(os.Stderr, "config error: %v\n", err)
			if shutdownErr := closeHost(); shutdownErr != nil {
				fmt.Fprintf(os.Stderr, "host shutdown: %v\n", shutdownErr)
			}
			os.Exit(2)
		}

		opts.Verbosity = countVerbosity(flags)
		opts.VerboseToStderr = true
		opts.JournalDir = durability.JournalDir
		opts.ExecutionID = durability.ExecutionID
		cfg.CompileOpts = append(cfg.CompileOpts, compiler.WithCLIArgs(flags))
		 ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		 ctx = compiler.WithSourceLoader(ctx,sourceFiles)
		 exitCode := runner.RunSource(ctx, cfg, embedded, sourceName, payload, opts)
		 stop()
		 if shutdownErr := closeHost(); shutdownErr != nil {
	  fmt.Fprintf(os.Stderr, "host shutdown: %v\n", shutdownErr)
	  if exitCode == 0 { exitCode = 1 }
	 }
	 os.Exit(exitCode)
}

func countVerbosity(flags []string) int {
	n := 0
	for _, f := range flags {
		if f == "--verbose" {
			n++
			continue
		}
		if strings.HasPrefix(f, "-") && !strings.HasPrefix(f, "--") {
			vCount := strings.Count(f, "v")
			if vCount > 0 && vCount == len(f)-1 {
				n += vCount
			}
		}
	}
	return n
}

func embeddedDeclaresCLICommand(sources compiler.SourceMap, command string) bool {
	return compiler.SourceDeclaresCLICommand(sources, command)
}

// Keep separated-value forwarding aligned with transport/tcli/binder.go.
// The standalone executable groups argv but leaves flag interpretation to the workflow.
func isSeparatedFlag(arg string) bool {
	if strings.Contains(arg, "=") || arg == "-" {
		return false
	}
	if strings.HasPrefix(arg, "--") {
		return len(arg) > 2
	}
	return len(arg) > 1 && strings.HasPrefix(arg, "-") && (arg[1] < '0' || arg[1] > '9')
}

func isStandaloneSwitch(arg string) bool {
	switch arg {
	case "--assert", "--info", "-info", "--json", "--suppress-output",
		"--verbose", "--help", "-h", "--flow-help", "--flow-banner",
		"--journal-dir", "--execution-id", "--approval":
		return true
	default:
		return isVerbosityFlag(arg)
	}
}

func isVerbosityFlag(arg string) bool {
	if len(arg) < 2 || arg[0] != '-' || arg[1] != 'v' {
		return false
	}
	for _, char := range arg[1:] {
		if char != 'v' {
			return false
		}
	}
	return true
}

func isSwitchLike(arg string) bool {
	return len(arg) > 1 && strings.HasPrefix(arg, "-")
}

func isNegativeNumber(arg string) bool {
	if len(arg) < 2 || arg[0] != '-' {
		return false
	}
	if arg[1] == '.' {
		return true
	}
	return arg[1] >= '0' && arg[1] <= '9'
}
		`)
	return b.String()
}

func buildGeneratedMain(usedBundles []nativeBundleInfo, imports []bundleImport, sourceName string, hasGoActions bool) (string, error) {
	if len(imports) != 0 {
		return "", errors.New("precompiled build does not yet support external bundles because they do not expose parser-free runtime constructors; use nflow build without --precompiled")
	}
	var source strings.Builder
	source.WriteString(`package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/runner"
`)
	for i, bundle := range usedBundles {
		fmt.Fprintf(&source, "\tnative%d %q\n", i, bundle.pkg)
	}
	if hasGoActions {
		fmt.Fprintf(&source, "\tgoactionsgen %q\n", goactionscodegen.GeneratedImportPath)
	}
	source.WriteString(`)

`)
	fmt.Fprintf(&source, "const generatedSourceName = %q\n\n", sourceName)
	source.WriteString(`var (
	Version = "dev"
	Commit  = "unknown"
	BuiltAt = "unknown"
)

func main() {
	os.Exit(run())
}

func run() (exitCode int) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version":
			fmt.Printf("flow binary (version: %s, commit: %s, built at: %s)\n", Version, Commit, BuiltAt)
			return 0
		case "help", "--help", "-h", "--flow-help":
			printGeneratedHelp()
			return 0
		}
	}

	durability, runArgs, err := runner.ParseDurabilityOptions(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "run options: %v\n", err)
		return 2
	}
	approvalToken, runArgs, err := runner.ParseApprovalOption(runArgs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "run options: %v\n", err)
		return 2
	}

	payload := map[string]any{}
	opts := runner.Opts{ApprovalToken: approvalToken}
	showBanner := true
	for i := 0; i < len(runArgs); i++ {
		arg := runArgs[i]
		switch {
		case arg == "--assert":
			if i+1 >= len(runArgs) || strings.HasPrefix(runArgs[i+1], "--") {
				fmt.Fprintln(os.Stderr, "run options: --assert requires an expression")
				return 2
			}
			i++
			opts.Asserts = append(opts.Asserts, runArgs[i])
		case strings.HasPrefix(arg, "--assert="):
			expression := strings.TrimPrefix(arg, "--assert=")
			if strings.TrimSpace(expression) == "" {
				fmt.Fprintln(os.Stderr, "run options: --assert requires an expression")
				return 2
			}
			opts.Asserts = append(opts.Asserts, expression)
		case arg == "--info" || arg == "-info" || (arg == "info" && i == 0):
			opts.Info = true
			showBanner = false
		case arg == "--help" || arg == "-h" || arg == "--flow-help":
			printGeneratedHelp()
			return 0
		case arg == "--json":
			showBanner = false
		case arg == "--flow-banner":
			showBanner = true
		case arg == "--suppress-output":
			opts.Stdout = io.Discard
			showBanner = false
		case arg == "--verbose":
			opts.Verbosity++
		case generatedVerbosityFlag(arg) > 0:
			opts.Verbosity += generatedVerbosityFlag(arg)
		case arg == "--preserve-stdin":
			fmt.Fprintln(os.Stderr, "run options: --preserve-stdin is unavailable in precompiled executables; pass workflow input as a JSON object")
			return 2
		case strings.HasPrefix(arg, "{"):
			if err := json.Unmarshal([]byte(arg), &payload); err != nil {
				fmt.Fprintf(os.Stderr, "invalid JSON payload: %v\n", err)
				return 2
			}
		case strings.HasPrefix(arg, "-") && !generatedNegativeNumber(arg):
			fmt.Fprintf(os.Stderr, "run options: flag %q is unsupported by the precompiled runtime; Flow @flag declarations are not included; pass input as a JSON object or rebuild without --precompiled\n", arg)
			return 2
		default:
			fmt.Fprintf(os.Stderr, "run options: positional argument %q is unsupported by the precompiled runtime; pass input as a JSON object or rebuild without --precompiled\n", arg)
			return 2
		}
	}
	if showBanner {
		fmt.Fprintf(os.Stderr, "nexssflow %s (built %s)\n", Version, BuiltAt)
	}

	bundles := []compiler.RuntimeBundle{
`)
	for i := range usedBundles {
		writeStandaloneRuntimeBundle(&source, usedBundles[i], i)
	}
	if hasGoActions {
		source.WriteString("\tgoactionsgen.RuntimeBundle(),\n")
	}
	source.WriteString(`	}

	host := runner.NewHost()
	defer func() {
		if shutdownErr := host.Shutdown(context.Background()); shutdownErr != nil {
			fmt.Fprintf(os.Stderr, "host shutdown: %v\n", shutdownErr)
			if exitCode == 0 {
				exitCode = 1
			}
		}
	}()
	if err := host.OwnAllRuntime(bundles); err != nil {
		fmt.Fprintf(os.Stderr, "host error: %v\n", err)
		return 2
	}

	cfg, err := runner.BuildGeneratedConfig(bundles)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return 2
	}
	opts.JournalDir = durability.JournalDir
	opts.ExecutionID = durability.ExecutionID
	opts.VerboseToStderr = true
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	generatedProgram, programErr := buildGeneratedProgram(cfg)
	if programErr != nil {
		fmt.Fprintf(os.Stderr, "generated program: %v\n", programErr)
		return 2
	}
	return runner.RunGeneratedProgram(ctx, cfg, generatedProgram, payload, opts)
}

func printGeneratedHelp() {
	fmt.Fprintf(os.Stdout, "Precompiled Flow program: %s\n", generatedSourceName)
	fmt.Fprintln(os.Stdout, "Usage: [options] [JSON-object]")
	fmt.Fprintln(os.Stdout, "Options: --info, --json, --suppress-output, --journal-dir, --execution-id, -v/-vv/-vvv, --help, --version")
	fmt.Fprintln(os.Stdout, "Workflow-specific flags, positional values, and stdin transport are not included in this build.")
}

func generatedVerbosityFlag(arg string) int {
	if len(arg) < 2 || arg[0] != '-' || arg[1] != 'v' {
		return 0
	}
	for _, char := range arg[1:] {
		if char != 'v' {
			return 0
		}
	}
	return len(arg) - 1
}

func generatedNegativeNumber(arg string) bool {
	if len(arg) < 2 || arg[0] != '-' {
		return false
	}
	return arg[1] == '.' || (arg[1] >= '0' && arg[1] <= '9')
}
`)
	formatted, err := format.Source([]byte(source.String()))
	if err != nil {
		return "", fmt.Errorf("format generated main: %w", err)
	}
	return string(formatted), nil
}

func generatedArtifactHash(program generatedKernelProgram, mainSource, moduleSource string) string {
	const placeholder = "0000000000000000000000000000000000000000000000000000000000000000"
	artifact := strings.Join([]string{
		program.sourceHash,
		generatedActionsIdentity(program.goActions.Files),
		mainSource,
		moduleSource,
		generatedProgramSource(program, placeholder),
	}, "\x00")
	digest := sha256.Sum256([]byte(artifact))
	return hex.EncodeToString(digest[:])
}

func generatedActionsIdentity(files []goactionscodegen.File) string {
	ordered := append([]goactionscodegen.File(nil), files...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Path < ordered[j].Path })
	var identity strings.Builder
	for _, file := range ordered {
		fmt.Fprintf(&identity, "%d:%s%d:%s", len(file.Path), file.Path, len(file.Content), file.Content)
	}
	return identity.String()
}
