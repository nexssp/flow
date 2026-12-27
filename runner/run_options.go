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
	Opts       Opts
	Payload    map[string]any
	ShowBanner bool
	Help       bool
	Flags      []string
}

// ParseRunOptions parses the run flags shared by source-embedded and generated
// programs. Source mode forwards workflow flags in Flags; generated mode
// rejects unsupported flags instead. cliCommandDeclared is consulted only for
// the source-mode leading "info" command.
func ParseRunOptions(args []string, mode RunOptionMode, cliCommandDeclared func(string) bool) (RunOptions, error) {
	options := RunOptions{Payload: map[string]any{}, ShowBanner: true}
	for i := 0; i < len(args); i++ {
		next, stop, err := parseRunOption(args, i, &options, mode, cliCommandDeclared)
		if err != nil {
			return RunOptions{}, err
		}
		if stop {
			return options, nil
		}
		i = next
	}
	if mode == RunOptionsSource {
		options.Opts.Verbosity = countRunVerbosity(options.Flags)
	}
	return options, nil
}

func parseRunOption(args []string, index int, options *RunOptions, mode RunOptionMode, cliCommandDeclared func(string) bool) (next int, stop bool, err error) {
	arg := args[index]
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
		if mode == RunOptionsSource && cliCommandDeclared != nil && cliCommandDeclared(arg) {
			options.Flags = append(options.Flags, arg)
		} else {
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
		if err := json.Unmarshal([]byte(arg), &options.Payload); err != nil {
			return index, false, fmt.Errorf("invalid JSON payload: %w", err)
		}
		return index, false, nil
	}
	if mode == RunOptionsGenerated {
		return parseGeneratedRunOption(args, index, options)
	}
	return parseSourceRunOption(args, index, options)
}

func parseGeneratedRunOption(args []string, index int, options *RunOptions) (next int, stop bool, err error) {
	arg := args[index]
	switch {
	case arg == "--assert" || strings.HasPrefix(arg, "--assert="):
		return index, false, errors.New("❌ run: generated programs do not include Flow assertion evaluators; rebuild without --precompiled")
	case arg == approvalFlag || strings.HasPrefix(arg, approvalFlag+"="):
		return index, false, errors.New("❌ run: --approval is unavailable in precompiled executables because @approval declarations are not supported; rebuild without --precompiled")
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
		return index, false, errors.New("run options: --preserve-stdin is unavailable in precompiled executables; pass workflow input as a JSON object")
	case strings.HasPrefix(arg, "-") && !isNegativeNumber(arg):
		return index, false, fmt.Errorf("run options: flag %q is unsupported by the precompiled runtime; Flow @flag declarations are not included; pass input as a JSON object or rebuild without --precompiled", arg)
	default:
		return index, false, fmt.Errorf("run options: positional argument %q is unsupported by the precompiled runtime; pass input as a JSON object or rebuild without --precompiled", arg)
	}
	return index, false, nil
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

func countRunVerbosity(flags []string) int {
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
		"--journal-dir", "--execution-id", "--approval":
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
