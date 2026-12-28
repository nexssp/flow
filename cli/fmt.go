package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nexssp/kernel/xfs"

	"github.com/nexssp/flow/builder"
	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/require"
	flowformatter "github.com/nexssp/flow/formatter"
)

type fmtMode uint8

const (
	fmtToStdout fmtMode = iota
	fmtWrite
	fmtCheck
)

type fmtOptions struct {
	writeMode  bool
	checkMode  bool
	stdinMode  bool
	sourceRoot string
	files      []string
}

func runFmt(ctx context.Context, inv *invocation, args []string) int {
	if wantsHelp(args) {
		PrintCommandHelp(os.Stdout, "fmt")
		return 0
	}
	options, parseErr := parseFmtOptions(args)
	if parseErr != nil {
		fmt.Fprintf(os.Stderr, "nflow fmt: %v\n", parseErr)
		return 2
	}
	if validationErr := validateFmtOptions(options); validationErr != nil {
		fmt.Fprintf(os.Stderr, "nflow fmt: %v\n", validationErr)
		return 2
	}
	ctx, rootErr := withFmtSourceRoot(ctx, options)
	if rootErr != nil {
		fmt.Fprintf(os.Stderr, "nflow fmt: %v\n", rootErr)
		return 2
	}
	if err := validateFmtSourceRootFiles(options); err != nil {
		fmt.Fprintf(os.Stderr, "nflow fmt: %v\n", err)
		return 2
	}
	if code, handled := formatWithExternalHarness(ctx, inv, args, options); handled {
		return code
	}
	if isFmtStdin(options) {
		return formatStdin(ctx, inv)
	}
	return formatFiles(ctx, inv, options.files, options.mode())
}

func formatWithExternalHarness(ctx context.Context, inv *invocation, args []string, options fmtOptions) (int, bool) {
	return formatWithExternalHarnessUsing(ctx, inv, args, options, builder.EnsureHarnessCLIContextWithRequirements, builder.ExecHarnessWithRequirementsContext)
}

type fmtHarnessEnsurer func(
	context.Context,
	[]require.Requirement,
	...string,
) (string, []require.Requirement, error)
type fmtHarnessExecutor func(context.Context, string, []string, []require.Requirement) int

func formatWithExternalHarnessUsing(ctx context.Context, inv *invocation, args []string, options fmtOptions, ensure fmtHarnessEnsurer, execute fmtHarnessExecutor) (int, bool) {
	if inv == nil || os.Getenv(harnessEnv) != "" || isFmtStdin(options) {
		return 0, false
	}

	var requirements []require.Requirement
	var buildFiles []string
	for _, path := range options.files {
		fileRequirements, err := inv.requirementsForHarness(ctx, path)
		if err != nil {
			// Preserve fmt's per-file error handling for malformed or unreadable
			// inputs; valid files can still contribute requirements to the harness.
			continue
		}
		requirements = append(requirements, fileRequirements...)
		buildFiles = append(buildFiles, path)
	}
	if !requirementsNeedExternalHarness(inv, requirements) || len(buildFiles) == 0 {
		return 0, false
	}

	if ensure == nil {
		ensure = builder.EnsureHarnessCLIContextWithRequirements
	}
	if execute == nil {
		execute = builder.ExecHarnessWithRequirementsContext
	}
	binary, runtimeRequirements, err := ensure(ctx, requirements, buildFiles...)
	if err != nil {
		return fatalf("nflow fmt: %v", err), true
	}
	return execute(ctx, binary, append([]string{"fmt"}, args...), runtimeRequirements), true
}

func parseFmtOptions(args []string) (fmtOptions, error) {
	var options fmtOptions
	sourceRootSeen := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--write":
			options.writeMode = true
		case "--check":
			options.checkMode = true
		case "--stdin":
			options.stdinMode = true
		case "--source-root":
			if sourceRootSeen {
				return fmtOptions{}, errors.New("--source-root may only be supplied once")
			}
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "-") {
				return fmtOptions{}, errors.New("--source-root requires a directory")
			}
			sourceRootSeen = true
			options.sourceRoot = args[i+1]
			i++
		default:
			if value, ok := strings.CutPrefix(arg, "--source-root="); ok {
				if sourceRootSeen {
					return fmtOptions{}, errors.New("--source-root may only be supplied once")
				}
				if value == "" {
					return fmtOptions{}, errors.New("--source-root requires a directory")
				}
				sourceRootSeen = true
				options.sourceRoot = value
				continue
			}
			if strings.HasPrefix(arg, "-") && arg != "-" {
				return fmtOptions{}, fmt.Errorf("unknown flag %q", arg)
			}
			options.files = append(options.files, arg)
		}
	}
	return options, nil
}

func validateFmtOptions(options fmtOptions) error {
	switch {
	case options.writeMode && options.checkMode:
		return errors.New("--write and --check cannot be used together")
	case options.stdinMode && len(options.files) != 0:
		return errors.New("--stdin cannot be combined with file arguments")
	case options.stdinMode && (options.writeMode || options.checkMode):
		return errors.New("--stdin writes formatted source to stdout; use it without --write or --check")
	case options.sourceRoot != "" && isFmtStdin(options):
		return errors.New("--source-root requires named files")
	case isFmtStdin(options) && (options.writeMode || options.checkMode):
		return errors.New("--write and --check require named files")
	case len(options.files) > 1 && !options.writeMode && !options.checkMode:
		return errors.New("multiple files require --write or --check")
	default:
		return nil
	}
}

func withFmtSourceRoot(ctx context.Context, options fmtOptions) (context.Context, error) {
	if options.sourceRoot == "" {
		return ctx, nil
	}
	return compiler.WithFilesystemSourceRoot(ctx, options.sourceRoot)
}

func validateFmtSourceRootFiles(options fmtOptions) error {
	if options.sourceRoot == "" {
		return nil
	}
	root, err := filepath.Abs(options.sourceRoot)
	if err != nil {
		return fmt.Errorf("resolve filesystem source root %q: %w", options.sourceRoot, err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("resolve filesystem source root %q: %w", options.sourceRoot, err)
	}
	for _, path := range options.files {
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
			return fmt.Errorf("source file %q is outside source root %q", path, options.sourceRoot)
		}
	}
	return nil
}

func toolchainFmtContext(ctx context.Context, args []string) (context.Context, int, bool) {
	if len(args) == 0 || args[0] != "fmt" {
		return ctx, 0, false
	}
	options, err := parseFmtOptions(args[1:])
	if err != nil || validateFmtOptions(options) != nil {
		return ctx, 0, false
	}
	ctx, err = withFmtSourceRoot(ctx, options)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nflow fmt: %v\n", err)
		return ctx, 2, true
	}
	return ctx, 0, false
}

func isFmtStdin(options fmtOptions) bool {
	return options.stdinMode || len(options.files) == 0 || len(options.files) == 1 && options.files[0] == "-"
}

func (options fmtOptions) mode() fmtMode {
	if options.writeMode {
		return fmtWrite
	}
	if options.checkMode {
		return fmtCheck
	}
	return fmtToStdout
}

func formatFiles(ctx context.Context, inv *invocation, files []string, mode fmtMode) int {
	code := 0
	for _, path := range files {
		if err := formatFile(ctx, inv, path, mode); err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
		}
	}
	return code
}

func formatFile(ctx context.Context, inv *invocation, path string, mode fmtMode) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("nflow fmt: %s: %w", path, err)
	}
	formatter, err := formatterFor(ctx, inv, string(data), path)
	if err != nil {
		return err
	}
	formatted, err := formatter.Format(ctx, string(data), path)
	if err != nil {
		return err
	}
	switch mode {
	case fmtWrite:
		if string(data) == formatted {
			return nil
		}
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("nflow fmt: %s: %w", path, err)
		}
		if err := xfs.WriteFileAtomicPreserveMode(path, []byte(formatted), info.Mode().Perm()); err != nil {
			return fmt.Errorf("nflow fmt: %s: %w", path, err)
		}
	case fmtCheck:
		if string(data) != formatted {
			return fmt.Errorf("%s: not formatted", path)
		}
	case fmtToStdout:
		if _, err := os.Stdout.WriteString(formatted); err != nil {
			return fmt.Errorf("nflow fmt: stdout: %w", err)
		}
	}
	return nil
}

func formatStdin(ctx context.Context, inv *invocation) int {
	data, exceeded, err := readInputBounded(os.Stdin, maxCLIInputBytes)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nflow fmt: stdin: %v\n", err)
		return 1
	}
	if exceeded {
		fmt.Fprintf(os.Stderr, "nflow fmt: %v\n", stdinTooLargeError())
		return 1
	}
	formatter, err := formatterFor(ctx, inv, string(data), "<stdin>")
	if err != nil {
		fmt.Fprintf(os.Stderr, "nflow fmt: %v\n", err)
		return 1
	}
	formatted, err := formatter.Format(ctx, string(data), "<stdin>")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if _, err := os.Stdout.WriteString(formatted); err != nil {
		fmt.Fprintf(os.Stderr, "nflow fmt: stdout: %v\n", err)
		return 1
	}
	return 0
}

func formatterFor(ctx context.Context, inv *invocation, source, name string) (*flowformatter.Formatter, error) {
	_, metadata, cfg, err := inv.prepareRequiredSource(ctx, source, name)
	if err != nil {
		return nil, err
	}
	_, requireEnabled := cfg.Directives.ByName("require")
	return flowformatter.NewWithParserTables(cfg.Operators, cfg.PrimariesFor(metadata), requireEnabled, cfg.Directives.All()...), nil
}
