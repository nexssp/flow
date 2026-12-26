package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/nexssp/flow/builder"
	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/goactions"
	"github.com/nexssp/flow/extensions/require"
	"github.com/nexssp/flow/runner"
)

type LintIssue struct {
	File    string `json:"file"`
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

type lintOptions struct {
	sourceRoot  string
	targets     []string
	typesStrict bool
}

func lintIssueFromError(path, kind string, err error) LintIssue {
	issue := LintIssue{File: path, Kind: kind}
	if err == nil {
		return issue
	}
	issue.Message = err.Error()
	if position, ok := compiler.PositionOf(err); ok {
		if position.File != "" {
			issue.File = position.File
		}
		issue.Line = position.Line
		issue.Column = position.Col
	} else if position, ok := goDiagnosticPosition(err.Error()); ok {
		issue.File = position.File
		issue.Line = position.Line
		issue.Column = position.Col
	}
	return issue
}

const (
	lintIssueCompile = "compile"
	lintIssueWarning = "warning"
	lintIssueConfig  = "config"
)

func lintHarnessBuildIssue(path string, err error) LintIssue {
	kind := lintIssueConfig
	if _, ok := compiler.PositionOf(err); ok {
		kind = lintIssueCompile
	} else if _, ok := goDiagnosticPosition(err.Error()); ok {
		kind = lintIssueCompile
	}
	return lintIssueFromError(path, kind, err)
}

func goDiagnosticPosition(message string) (compiler.Position, bool) {
	const marker = ".nflow:"
	for line := range strings.SplitSeq(message, "\n") {
		index := strings.Index(line, marker)
		if index < 0 {
			continue
		}
		fileEnd := index + len(marker) - 1
		lineText, rest, ok := strings.Cut(line[fileEnd+1:], ":")
		if !ok {
			continue
		}
		lineNumber, lineErr := strconv.Atoi(lineText)
		if lineErr != nil || lineNumber < 1 {
			continue
		}
		columnNumber := 0
		if columnText, _, hasColumn := strings.Cut(strings.TrimSpace(rest), ":"); hasColumn {
			if parsedColumn, err := strconv.Atoi(columnText); err == nil && parsedColumn > 0 {
				columnNumber = parsedColumn
			}
		}
		return compiler.Position{File: line[:fileEnd], Line: lineNumber, Col: columnNumber}, true
	}
	return compiler.Position{}, false
}

func reportLintHarnessBuildFailure(path string, err error) int {
	issue := lintHarnessBuildIssue(path, err)
	if writeErr := writeJSON(os.Stdout, []LintIssue{issue}, true); writeErr != nil {
		return fatalf("encode issues: %v", writeErr)
	}
	return lintIssuesExitCode([]LintIssue{issue})
}

func runLint(args []string) int {
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		return fatalf("flow host: %v", err)
	}
	return runInvocation(context.Background(), inv, func(ctx context.Context) int {
		return runLintInInvocation(ctx, inv, args)
	})
}

func runLintInInvocation(ctx context.Context, inv *invocation, args []string) int {
	options, parseErr := parseLintOptions(args)
	if parseErr != nil {
		fmt.Fprintf(os.Stderr, "nflow lint: %v\n", parseErr)
		return 2
	}
	if len(options.targets) == 0 {
		return fatalf("usage: nflow lint <file.nflow | directory | ./...>")
	}
	ctx, rootErr := withLintSourceRoot(ctx, options)
	if rootErr != nil {
		fmt.Fprintf(os.Stderr, "nflow lint: %v\n", rootErr)
		return 2
	}
	if options.typesStrict {
		ctx = compiler.WithStrictTypesContext(ctx)
	}

	if shouldLintSingleTarget(options.targets) {
		return withHarness(ctx, inv, "lint", options.targets[0], args, runLintInProcess)
	}

	files, err := discoverLintFiles(options.targets)
	if err != nil {
		return fatalf("%v", err)
	}
	if validationErr := validateLintSourceRootFiles(options.sourceRoot, files); validationErr != nil {
		fmt.Fprintf(os.Stderr, "nflow lint: %v\n", validationErr)
		return 2
	}

	allRequirements, requirementErrors := inspectLintRequirements(ctx, inv, files)
	needsExternalHarness := requirementsNeedExternalHarness(inv, allRequirements)
	if os.Getenv(harnessEnv) != "" || !needsExternalHarness {
		return runLintBatchForInvocation(ctx, inv, files, requirementErrors)
	}
	bin, runtimeRequirements, err := builder.EnsureHarnessCLIContextWithRequirements(ctx, allRequirements, files...)
	if err != nil {
		return runLintBatchForInvocationWithHarnessError(ctx, inv, files, err, requirementErrors)
	}
	harnessArgs := []string{"lint"}
	if options.sourceRoot != "" {
		harnessArgs = append(harnessArgs, "--source-root", options.sourceRoot)
	}
	if options.typesStrict {
		harnessArgs = append(harnessArgs, "--types=strict")
	}
	harnessArgs = append(harnessArgs, files...)
	return builder.ExecHarnessWithRequirementsContext(ctx, bin, harnessArgs, runtimeRequirements)
}

func parseLintOptions(args []string) (lintOptions, error) {
	var options lintOptions
	var err error
	options.typesStrict, args, err = extractTypeModeFlags(args)
	if err != nil {
		return lintOptions{}, err
	}
	sourceRootSeen := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--source-root":
			if sourceRootSeen {
				return lintOptions{}, errors.New("--source-root may only be supplied once")
			}
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "-") {
				return lintOptions{}, errors.New("--source-root requires a directory")
			}
			sourceRootSeen = true
			options.sourceRoot = args[i+1]
			i++
		default:
			if value, ok := strings.CutPrefix(arg, "--source-root="); ok {
				if sourceRootSeen {
					return lintOptions{}, errors.New("--source-root may only be supplied once")
				}
				if value == "" {
					return lintOptions{}, errors.New("--source-root requires a directory")
				}
				sourceRootSeen = true
				options.sourceRoot = value
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return lintOptions{}, fmt.Errorf("unknown flag %q", arg)
			}
			options.targets = append(options.targets, arg)
		}
	}
	return options, nil
}

func withLintSourceRoot(ctx context.Context, options lintOptions) (context.Context, error) {
	if options.sourceRoot == "" {
		return ctx, nil
	}
	return compiler.WithFilesystemSourceRoot(ctx, options.sourceRoot)
}

func validateLintSourceRootFiles(sourceRoot string, files []string) error {
	if sourceRoot == "" {
		return nil
	}
	root, err := filepath.Abs(sourceRoot)
	if err != nil {
		return fmt.Errorf("resolve filesystem source root %q: %w", sourceRoot, err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("resolve filesystem source root %q: %w", sourceRoot, err)
	}
	for _, path := range files {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return fmt.Errorf("resolve source file %q: %w", path, err)
		}
		resolved, err := filepath.EvalSymlinks(absolute)
		if err != nil {
			return fmt.Errorf("resolve source file %q: %w", path, err)
		}
		relative, err := filepath.Rel(root, resolved)
		if err != nil || !filepath.IsLocal(relative) {
			return fmt.Errorf("source file %q is outside source root %q", path, sourceRoot)
		}
	}
	return nil
}

func shouldLintSingleTarget(args []string) bool {
	if len(args) != 1 || isRecursiveLintPattern(args[0]) {
		return false
	}
	info, err := os.Stat(args[0])
	if err != nil || !info.IsDir() {
		return true
	}
	return false
}

func inspectLintRequirements(ctx context.Context, inv *invocation, files []string) (allRequirements []require.Requirement, requirementErrors map[string]error) {
	requirementErrors = make(map[string]error)
	for _, path := range files {
		reqs, requireErr := inv.requirementsForHarness(ctx, path)
		if requireErr != nil {
			requirementErrors[path] = requireErr
			continue
		}
		allRequirements = append(allRequirements, reqs...)
	}
	return allRequirements, requirementErrors
}

func lintGoActionHandlers(ctx context.Context, inv *invocation, path string, metadata map[string]any) error {
	if inv.hasGeneratedGoActions() || !goactions.HasActionsInSourceGraph(metadata) {
		return nil
	}
	requirements, err := require.SourceRequirements(metadata)
	if err != nil {
		return fmt.Errorf("resolve @go handler requirements: %w", err)
	}
	if _, _, err := builder.EnsureHarnessCLIContextWithRequirements(ctx, requirements, path); err != nil {
		return fmt.Errorf("compile @go handlers: %w", err)
	}
	return nil
}

var lintDiscoveryExcludedDirs = map[string]struct{}{
	".git":         {},
	".hg":          {},
	".svn":         {},
	"vendor":       {},
	"node_modules": {},
	"testdata":     {},
}

func isRecursiveLintPattern(target string) bool {
	return target == "..." || strings.HasSuffix(target, "/...") ||
		(filepath.Separator == '\\' && strings.HasSuffix(target, `\...`))
}

func discoverLintFiles(targets []string) ([]string, error) {
	seen := make(map[string]struct{})
	files := make([]string, 0)
	add := func(path string) {
		clean := filepath.Clean(path)
		identity, err := filepath.Abs(clean)
		if err != nil {
			identity = clean
		}
		if _, ok := seen[identity]; ok {
			return
		}
		seen[identity] = struct{}{}
		files = append(files, clean)
	}

	for _, target := range targets {
		if isRecursiveLintPattern(target) {
			root := strings.TrimSuffix(target, "...")
			root = strings.TrimRight(root, `/\`)
			if root == "" {
				root = "."
			}
			info, err := os.Stat(root)
			if err != nil {
				return nil, fmt.Errorf("lint: target %q: %w", target, err)
			}
			if !info.IsDir() {
				return nil, fmt.Errorf("lint: target %q is not a directory", target)
			}
			found, err := walkLintSources(root, add)
			if err != nil {
				return nil, fmt.Errorf("lint: walk %q: %w", root, err)
			}
			if found == 0 {
				return nil, fmt.Errorf("lint: no .nflow files found for target %q", target)
			}
			continue
		}

		info, err := os.Stat(target)
		if err != nil {
			return nil, fmt.Errorf("lint: target %q: %w", target, err)
		}
		if !info.IsDir() {
			add(target)
			continue
		}
		found, err := walkLintSources(target, add)
		if err != nil {
			return nil, fmt.Errorf("lint: walk %q: %w", target, err)
		}
		if found == 0 {
			return nil, fmt.Errorf("lint: no .nflow files found in directory %q", target)
		}
	}

	sort.Strings(files)
	return files, nil
}

func walkLintSources(root string, add func(string)) (int, error) {
	cleanRoot := filepath.Clean(root)
	if cleanRoot != "." {
		if _, excluded := lintDiscoveryExcludedDirs[filepath.Base(cleanRoot)]; excluded {
			return 0, nil
		}
	}
	found := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != root {
				name := entry.Name()
				// Skip hidden dirs, vendor/git, and dirs starting with underscore (partials)
				if _, skip := lintDiscoveryExcludedDirs[name]; skip || strings.HasPrefix(name, "_") {
					return filepath.SkipDir
				}
			}
			return nil
		}
		// Skip non-.nflow, symlinks, partials (_*.nflow), and flat companion files (*--*.nflow)
		name := entry.Name()
		if entry.Type()&fs.ModeSymlink != 0 ||
			!strings.HasSuffix(name, ".nflow") ||
			strings.HasPrefix(name, "_") ||
			isLintFlatFixtureCompanion(path) {
			return nil
		}
		found++
		add(path)
		return nil
	})
	return found, err
}

func isLintFlatFixtureCompanion(path string) bool {
	name := strings.TrimSuffix(filepath.Base(path), ".nflow")
	for name != "" {
		separator := strings.Index(name, "--")
		if separator < 0 {
			return false
		}
		fixture := filepath.Join(filepath.Dir(path), name[:separator]+".nflow")
		if info, err := os.Stat(fixture); err == nil && !info.IsDir() {
			return true
		}
		name = name[separator+2:]
	}
	return false
}

func runLintInProcess(ctx context.Context, inv *invocation, args []string) int {
	options, parseErr := parseLintOptions(args)
	if parseErr != nil {
		return fatalf("nflow lint: %v", parseErr)
	}
	if len(options.targets) < 1 {
		return fatalf("usage: nflow lint <file.nflow>")
	}
	ctx, rootErr := withLintSourceRoot(ctx, options)
	if rootErr != nil {
		return fatalf("nflow lint: %v", rootErr)
	}
	if options.typesStrict {
		ctx = compiler.WithStrictTypesContext(ctx)
	}
	path := options.targets[0]

	src, err := readSourceFile(path)
	if err != nil {
		return fatalf("%v", err)
	}

	_, metadata, cfg, err := inv.prepareRequiredSource(ctx, string(src), path)
	if err != nil {
		return fatalf("requires: %v", err)
	}

	issues := lintFileWithContext(ctx, path, string(src), cfg)
	if lintIssuesExitCode(issues) == 0 {
		if err := lintGoActionHandlers(ctx, inv, path, metadata); err != nil {
			issues = append(issues, lintHarnessBuildIssue(path, err))
		}
	}

	if len(issues) == 0 {
		fmt.Fprintln(os.Stdout, "ok")
		return 0
	}

	if err := writeJSON(os.Stdout, issues, true); err != nil {
		return fatalf("encode issues: %v", err)
	}
	return lintIssuesExitCode(issues)
}

func runLintBatchInProcessWithHarnessError(paths []string, harnessErr error) int {
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		return fatalf("flow host: %v", err)
	}
	return runInvocation(context.Background(), inv, func(ctx context.Context) int {
		return runLintBatchForInvocationWithHarnessError(ctx, inv, paths, harnessErr, nil)
	})
}

func runLintBatchForInvocation(ctx context.Context, inv *invocation, paths []string, requirementErrors map[string]error) int {
	return runLintBatchForInvocationWithHarnessError(ctx, inv, paths, nil, requirementErrors)
}

func runLintBatchForInvocationWithHarnessError(ctx context.Context, inv *invocation, paths []string, harnessErr error, requirementErrors map[string]error) int {
	var issues []LintIssue
	for _, path := range paths {
		src, err := os.ReadFile(path)
		if err != nil {
			issues = append(issues, LintIssue{File: path, Kind: "read", Message: err.Error()})
			continue
		}

		if reqErr, ok := requirementErrors[path]; ok {
			issues = append(issues, LintIssue{File: path, Kind: lintIssueCompile, Message: reqErr.Error()})
			continue
		}
		reqs, reqErr := inv.requirementsForHarness(ctx, path)
		if reqErr != nil {
			issues = append(issues, LintIssue{File: path, Kind: lintIssueCompile, Message: reqErr.Error()})
			continue
		}
		if harnessErr != nil && requirementsNeedExternalHarness(inv, reqs) {
			issue := lintHarnessBuildIssue(path, harnessErr)
			if issue.Kind == lintIssueConfig {
				issue.Message = fmt.Sprintf("external harness unavailable: %v", harnessErr)
			}
			issues = append(issues, issue)
			continue
		}
		if _, configErr := inv.buildConfig(reqs); configErr != nil {
			issues = append(issues, LintIssue{File: path, Kind: "config", Message: configErr.Error()})
			continue
		}
		_, metadata, cfg, err := inv.prepareRequiredSource(ctx, string(src), path)
		if err != nil {
			issues = append(issues, LintIssue{File: path, Kind: lintIssueCompile, Message: err.Error()})
			continue
		}
		fileIssues := lintFileWithContext(ctx, path, string(src), cfg)
		issues = append(issues, fileIssues...)
		if lintIssuesExitCode(fileIssues) == 0 {
			if err := lintGoActionHandlers(ctx, inv, path, metadata); err != nil {
				issues = append(issues, lintHarnessBuildIssue(path, err))
			}
		}
	}

	if len(issues) == 0 {
		fmt.Fprintf(os.Stdout, "ok (%d files)\n", len(paths))
		return 0
	}
	if err := writeJSON(os.Stdout, issues, true); err != nil {
		return fatalf("encode issues: %v", err)
	}
	return lintIssuesExitCode(issues)
}

func computeLineMods(cfg runner.Config, meta map[string]any) []compiler.LineLookup {
	opts := append([]compiler.CompileOption(nil), cfg.CompileOpts...)
	contribs := compiler.PreprocessContributionsFromMeta(meta, cfg.CompileOpts...)
	opts = append(opts, contribs.CompileOpts...)
	return compiler.LineModifiersFromOptions(cfg.Modifiers, opts)
}

func lintFile(path, src string, cfg runner.Config) []LintIssue {
	return lintFileWithContext(context.Background(), path, src, cfg)
}

func lintFileWithContext(ctx context.Context, path, src string, cfg runner.Config) []LintIssue {
	var warnings []compiler.CompileWarning
	ctx = compiler.WithCompileWarningObserver(ctx, func(warning compiler.CompileWarning) {
		warnings = append(warnings, warning)
	})
	if _, err := runner.Compile(ctx, cfg, src, path); err != nil {
		return []LintIssue{lintIssueFromError(path, lintIssueCompile, err)}
	}
	issues := lintStringReduceIssues(path, src)
	seen := make(map[string]struct{}, len(issues)+len(warnings))
	for _, issue := range issues {
		seen[fmt.Sprintf("%s:%d:%d:%s", issue.File, issue.Line, issue.Column, issue.Message)] = struct{}{}
	}
	for _, warning := range warnings {
		file := path
		if warning.Position.File != "" {
			file = warning.Position.File
		}
		key := fmt.Sprintf("%s:%d:%d:%s", file, warning.Position.Line, warning.Position.Col, warning.Message)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		issues = append(issues, LintIssue{
			File:    file,
			Line:    warning.Position.Line,
			Column:  warning.Position.Col,
			Kind:    lintIssueWarning,
			Message: warning.Message,
		})
	}
	return issues
}

func lintIssuesExitCode(issues []LintIssue) int {
	for _, issue := range issues {
		if issue.Kind != lintIssueWarning {
			return 1
		}
	}
	return 0
}

func toolchainLintContext(ctx context.Context, args []string) (context.Context, int, bool) {
	if len(args) == 0 || args[0] != "lint" {
		return ctx, 0, false
	}
	options, err := parseLintOptions(args[1:])
	if err != nil {
		return ctx, 0, false
	}
	ctx, err = withLintSourceRoot(ctx, options)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nflow lint: %v\n", err)
		return ctx, 2, true
	}
	return ctx, 0, false
}
