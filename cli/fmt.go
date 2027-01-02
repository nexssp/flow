package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/nexssp/kernel/xfs"

	"github.com/nexssp/flow/builder"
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
	migrate    bool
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
	ctx, rootErr := withSourceRoot(ctx, options.sourceRoot)
	if rootErr != nil {
		fmt.Fprintf(os.Stderr, "nflow fmt: %v\n", rootErr)
		return 2
	}
	if err := validateSourceRootFiles(options.sourceRoot, options.files); err != nil {
		fmt.Fprintf(os.Stderr, "nflow fmt: %v\n", err)
		return 2
	}
	// Migration must not route through the external harness: legacy
	// sources no longer compile, and the harness preflight would reject
	// them before the rewrite could run.
	if options.migrate {
		return migrateFmt(ctx, inv, options)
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
		case "--migrate":
			options.migrate = true
		default:
			value, consumed, matched, sourceRootErr := parseSourceRootFlag(args, i, &sourceRootSeen)
			if sourceRootErr != nil {
				return fmtOptions{}, sourceRootErr
			}
			if matched {
				options.sourceRoot = value
				i += consumed - 1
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

func toolchainFmtContext(ctx context.Context, args []string) (context.Context, int, bool) {
	if len(args) == 0 || args[0] != "fmt" {
		return ctx, 0, false
	}
	options, err := parseFmtOptions(args[1:])
	if err != nil || validateFmtOptions(options) != nil {
		return ctx, 0, false
	}
	ctx, err = withSourceRoot(ctx, options.sourceRoot)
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

// migrateFmt rewrites legacy @end blocks to braced form. It deliberately
// does not build a formatter first: legacy sources no longer compile, and
// migration must work on exactly those inputs. The rewrite itself is
// lexical-aware (see formatter.MigrateLegacyBlocks).
func migrateFmt(_ context.Context, _ *invocation, options fmtOptions) int {
	if isFmtStdin(options) {
		data, exceeded, err := readInputBounded(os.Stdin, maxCLIInputBytes)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nflow fmt: stdin: %v\n", err)
			return 1
		}
		if exceeded {
			fmt.Fprintf(os.Stderr, "nflow fmt: %v\n", stdinTooLargeError())
			return 1
		}
		if _, err := os.Stdout.WriteString(flowformatter.MigrateLegacyBlocks(string(data))); err != nil {
			fmt.Fprintf(os.Stderr, "nflow fmt: stdout: %v\n", err)
			return 1
		}
		return 0
	}
	code := 0
	for _, path := range options.files {
		if err := migrateFile(path, options.mode()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
		}
	}
	return code
}

func migrateFile(path string, mode fmtMode) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("nflow fmt: %s: %w", path, err)
	}
	migrated := flowformatter.MigrateLegacyBlocks(string(data))
	switch mode {
	case fmtWrite:
		if string(data) == migrated {
			return nil
		}
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("nflow fmt: %s: %w", path, err)
		}
		if err := xfs.WriteFileAtomicPreserveMode(path, []byte(migrated), info.Mode().Perm()); err != nil {
			return fmt.Errorf("nflow fmt: %s: %w", path, err)
		}
	case fmtCheck:
		if string(data) != migrated {
			return fmt.Errorf("%s: legacy @end blocks remain (run `nflow fmt --migrate --write`)", path)
		}
	case fmtToStdout:
		if _, err := os.Stdout.WriteString(migrated); err != nil {
			return fmt.Errorf("nflow fmt: stdout: %w", err)
		}
	}
	return nil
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
