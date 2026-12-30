package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// RunOptionMode selects source-embedded CLI behavior or precompiled executable
// behavior for ParseRunOptions.
type RunOptionMode uint8

const (
	RunOptionsSource RunOptionMode = iota
	RunOptionsGenerated
)

// RunOptions is the parsed CLI option set shared by source-embedded and
// precompiled standalone executables.
type RunOptions struct {
	Opts          Opts
	Payload       map[string]any
	ShowBanner    bool
	Help          bool
	Flags         []string
	PreserveStdin bool
	GeneratedCLI  GeneratedCLIValues
}

// ParseRunOptions parses the run flags shared by source-embedded and generated
// programs. Source mode forwards workflow flags in Flags; generated mode
// rejects unsupported flags instead. cliCommandDeclared is consulted only for
// the source-mode leading "info" command.
func ParseRunOptions(args []string, mode RunOptionMode, cliCommandDeclared func(string) bool) (RunOptions, error) {
	return parseRunOptions(args, mode, cliCommandDeclared, nil)
}

// ParseRunOptionsWithCLI parses run options with a parser-free CLI binder for
// precompiled executables. The binder receives workflow flags and positionals
// after runner-owned switches are recognized, then validates required inputs
// before execution. It is only used with RunOptionsGenerated.
func ParseRunOptionsWithCLI(
	args []string,
	mode RunOptionMode,
	cliCommandDeclared func(string) bool,
	binder GeneratedCLIBinder,
) (RunOptions, error) {
	return parseRunOptions(args, mode, cliCommandDeclared, binder)
}

func parseRunOptions(
	args []string,
	mode RunOptionMode,
	cliCommandDeclared func(string) bool,
	binder GeneratedCLIBinder,
) (RunOptions, error) {
	options := RunOptions{Payload: map[string]any{}, ShowBanner: true}
	for i := 0; i < len(args); i++ {
		next, stop, err := parseRunOption(args, i, &options, mode, cliCommandDeclared, binder)
		if err != nil {
			return RunOptions{}, err
		}
		if stop {
			break
		}
		i = next
	}
	if mode == RunOptionsSource {
		options.Opts.Verbosity = CountVerbosity(options.Flags)
	}
	if mode == RunOptionsGenerated && binder != nil && options.Help {
		if active, ok := binder.(interface{ ActiveCommand() (string, bool) }); ok {
			if command, selected := active.ActiveCommand(); selected {
				options.GeneratedCLI.Command = command
			}
		}
	}
	if mode == RunOptionsGenerated && binder != nil && !options.Help && !options.Opts.Info {
		values, err := binder.Finish()
		if err != nil {
			return RunOptions{}, fmt.Errorf("run options: %w", err)
		}
		options.GeneratedCLI = values
	}
	return options, nil
}

//nolint:gocyclo // Flat dispatch for runner-owned option switches.
func parseRunOption(
	args []string,
	index int,
	options *RunOptions,
	mode RunOptionMode,
	cliCommandDeclared func(string) bool,
	binder GeneratedCLIBinder,
) (next int, stop bool, err error) {
	arg := args[index]
	if mode == RunOptionsGenerated && binder != nil && arg == "--" {
		for _, positional := range args[index+1:] {
			if bindErr := binder.BindArgument(positional); bindErr != nil {
				return index, false, fmt.Errorf("run options: %w", bindErr)
			}
		}
		return len(args) - 1, false, nil
	}
	switch {
	case arg == "--suppress-output":
		options.Opts.Stdout = io.Discard
		options.ShowBanner = false
		return index, false, nil
	case arg == "--info" || arg == "-info":
		options.Opts.Info = true
		options.ShowBanner = false
		if mode == RunOptionsSource {
			options.Flags = append(options.Flags, arg)
		}
		return index, false, nil
	case arg == "info" && index == 0:
		switch {
		case mode == RunOptionsSource && cliCommandDeclared != nil && cliCommandDeclared(arg):
			options.Flags = append(options.Flags, arg)
		case mode == RunOptionsGenerated && binder != nil && binder.DeclaresCommand(arg):
			if bindErr := binder.BindArgument(arg); bindErr != nil {
				return index, false, fmt.Errorf("run options: %w", bindErr)
			}
		default:
			options.Opts.Info = true
			options.ShowBanner = false
		}
		return index, false, nil
	case arg == "--json":
		options.ShowBanner = false
		if mode == RunOptionsSource {
			options.Flags = append(options.Flags, arg)
		}
		return index, false, nil
	case strings.HasPrefix(arg, "{"):
		if mode == RunOptionsGenerated && binder != nil {
			if positional, ok := binder.(interface{ AcceptsPositional(string) bool }); ok && positional.AcceptsPositional(arg) {
				return parseGeneratedRunOption(args, index, options, binder)
			}
		}
		if err := json.Unmarshal([]byte(arg), &options.Payload); err != nil {
			return index, false, fmt.Errorf("invalid JSON payload: %w", err)
		}
		return index, false, nil
	}
	if mode == RunOptionsGenerated {
		return parseGeneratedRunOption(args, index, options, binder)
	}
	return parseSourceRunOption(args, index, options)
}

//nolint:gocyclo // Flat dispatch for generated-run option switches.
func parseGeneratedRunOption(args []string, index int, options *RunOptions, binder GeneratedCLIBinder) (next int, stop bool, err error) {
	arg := args[index]
	switch {
	case arg == "--assert" || strings.HasPrefix(arg, "--assert="):
		return index, false, errors.New("❌ run: generated programs do not include Flow assertion evaluators; rebuild with --embedded")
	case arg == "--flow-banner":
		options.ShowBanner = true
	case arg == "--help" || arg == "-h" || arg == "--flow-help":
		options.Help = true
		return index, true, nil
	case arg == "--verbose":
		options.Opts.Verbosity++
	case verbosityFlagCount(arg) > 0:
		options.Opts.Verbosity += verbosityFlagCount(arg)
	case arg == "--preserve-stdin":
		options.PreserveStdin = true
	case arg == "--approval" || strings.HasPrefix(arg, "--approval="):
		token, remaining, parseErr := ParseApprovalOption(args[index:])
		if parseErr != nil {
			return index, false, fmt.Errorf("run options: %w", parseErr)
		}
		if options.Opts.ApprovalToken != "" {
			return index, false, errors.New("run options: --approval may be specified only once")
		}
		if len(remaining) != len(args[index:])-1 && options.Opts.ApprovalToken == "" {
			options.Opts.ApprovalToken = token
			return index + len(args[index:]) - len(remaining) - 1, false, nil
		}
		options.Opts.ApprovalToken = token
	case binder != nil && binder.DeclaresCommand(arg):
		if bindErr := binder.BindArgument(arg); bindErr != nil {
			return index, false, fmt.Errorf("run options: %w", bindErr)
		}
	case strings.HasPrefix(arg, "-") && !isNegativeNumber(arg):
		if binder != nil {
			return parseGeneratedWorkflowFlag(args, index, binder)
		}
		return index, false, fmt.Errorf("run options: flag %q is unsupported by the precompiled runtime; Flow @flag declarations are not included; pass input as a JSON object or rebuild with --embedded", arg)
	default:
		if binder != nil {
			if bindErr := binder.BindArgument(arg); bindErr != nil {
				return index, false, fmt.Errorf("run options: %w", bindErr)
			}
			return index, false, nil
		}
		return index, false, fmt.Errorf("run options: positional argument %q is unsupported by the precompiled runtime; pass input as a JSON object or rebuild with --embedded", arg)
	}
	return index, false, nil
}

func parseGeneratedWorkflowFlag(args []string, index int, binder GeneratedCLIBinder) (next int, stop bool, err error) {
	arg := args[index]
	key, value, hasEquals := splitGeneratedFlagToken(arg)
	if key == "" {
		return index, false, fmt.Errorf("run options: flag %q is unsupported by the precompiled runtime", arg)
	}
	_, isBool, known := binder.LookupFlag(key)
	if !known {
		return index, false, fmt.Errorf("run options: unknown flag: -%s", key)
	}
	if hasEquals {
		if isBool && value == "" {
			value = "true"
		}
		if bindErr := binder.BindFlag(key, value); bindErr != nil {
			return index, false, fmt.Errorf("run options: %w", bindErr)
		}
		return index, false, nil
	}
	if isBool {
		if index+1 < len(args) && (args[index+1] == "true" || args[index+1] == "false") {
			if bindErr := binder.BindFlag(key, args[index+1]); bindErr != nil {
				return index, false, fmt.Errorf("run options: %w", bindErr)
			}
			return index + 1, false, nil
		}
		if bindErr := binder.BindFlag(key, "true"); bindErr != nil {
			return index, false, fmt.Errorf("run options: %w", bindErr)
		}
		return index, false, nil
	}
	if index+1 < len(args) && (!strings.HasPrefix(args[index+1], "-") || isNegativeNumber(args[index+1])) {
		if bindErr := binder.BindFlag(key, args[index+1]); bindErr != nil {
			return index, false, fmt.Errorf("run options: %w", bindErr)
		}
		return index + 1, false, nil
	}
	return index, false, fmt.Errorf("run options: flag -%s requires a value", key)
}

func splitGeneratedFlagToken(arg string) (key, value string, hasEquals bool) {
	switch {
	case strings.HasPrefix(arg, "--") && len(arg) > 2:
		key, value, hasEquals = strings.Cut(arg[2:], "=")
		return key, value, hasEquals
	case strings.HasPrefix(arg, "-") && len(arg) > 1:
		key, value, hasEquals = strings.Cut(arg[1:], "=")
		return key, value, hasEquals
	default:
		return "", "", false
	}
}

func parseSourceRunOption(args []string, index int, options *RunOptions) (next int, stop bool, err error) {
	arg := args[index]
	switch {
	case arg == "--assert":
		if index+1 >= len(args) {
			return index, false, errors.New("run options: --assert requires an expression")
		}
		expression := args[index+1]
		if strings.HasPrefix(expression, "--") {
			return index, false, errors.New("run options: --assert requires an expression")
		}
		options.Opts.Asserts = append(options.Opts.Asserts, expression)
		options.Flags = append(options.Flags, arg, expression)
		return index + 1, false, nil
	case strings.HasPrefix(arg, "--assert="):
		expression := strings.TrimPrefix(arg, "--assert=")
		if strings.TrimSpace(expression) == "" {
			return index, false, errors.New("run options: --assert requires an expression")
		}
		options.Opts.Asserts = append(options.Opts.Asserts, expression)
		options.Flags = append(options.Flags, arg)
		return index, false, nil
	default:
		if isSeparatedFlag(arg) && !isStandaloneSwitch(arg) {
			if index+1 < len(args) {
				nextArg := args[index+1]
				if !isStandaloneSwitch(nextArg) && (!isSwitchLike(nextArg) || isNegativeNumber(nextArg)) {
					options.Flags = append(options.Flags, arg+"="+nextArg)
					return index + 1, false, nil
				}
			}
			// A bare flag may be a boolean schema input; leave its
			// interpretation to the workflow CLI.
			options.Flags = append(options.Flags, arg)
			return index, false, nil
		}
		options.Flags = append(options.Flags, arg)
		return index, false, nil
	}
}

// CountVerbosity counts --verbose and clustered -v flags in parsed run flags.
func CountVerbosity(flags []string) int {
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
		"--journal-dir", "--execution-id", "--approval", "--preserve-stdin":
		return true
	default:
		return verbosityFlagCount(arg) > 0
	}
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

func verbosityFlagCount(arg string) int {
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
