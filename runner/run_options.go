package runner

import (
	"encoding/json"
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
		arg := args[i]
		switch {
		case arg == "--assert":
			if mode == RunOptionsGenerated {
				return RunOptions{}, fmt.Errorf("❌ run: generated programs do not include Flow assertion evaluators; rebuild without --precompiled")
			}
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
				return RunOptions{}, fmt.Errorf("run options: --assert requires an expression")
			}
			i++
			options.Opts.Asserts = append(options.Opts.Asserts, args[i])
			options.Flags = append(options.Flags, arg, args[i])
		case strings.HasPrefix(arg, "--assert="):
			if mode == RunOptionsGenerated {
				return RunOptions{}, fmt.Errorf("❌ run: generated programs do not include Flow assertion evaluators; rebuild without --precompiled")
			}
			expression := strings.TrimPrefix(arg, "--assert=")
			if strings.TrimSpace(expression) == "" {
				return RunOptions{}, fmt.Errorf("run options: --assert requires an expression")
			}
			options.Opts.Asserts = append(options.Opts.Asserts, expression)
			options.Flags = append(options.Flags, arg)
		case mode == RunOptionsGenerated && (arg == "--approval" || strings.HasPrefix(arg, "--approval=")):
			return RunOptions{}, fmt.Errorf("❌ run: --approval is unavailable in precompiled executables because @approval declarations are not supported; rebuild without --precompiled")
		case arg == "--info" || arg == "-info":
			options.Opts.Info = true
			options.ShowBanner = false
			if mode == RunOptionsSource {
				options.Flags = append(options.Flags, arg)
			}
		case arg == "info" && i == 0:
			if mode == RunOptionsSource && cliCommandDeclared != nil && cliCommandDeclared(arg) {
				options.Flags = append(options.Flags, arg)
			} else {
				options.Opts.Info = true
				options.ShowBanner = false
			}
		case arg == "--json":
			options.ShowBanner = false
			if mode == RunOptionsSource {
				options.Flags = append(options.Flags, arg)
			}
		case mode == RunOptionsGenerated && arg == "--flow-banner":
			options.ShowBanner = true
		case mode == RunOptionsGenerated && (arg == "--help" || arg == "-h" || arg == "--flow-help"):
			options.Help = true
			return options, nil
		case arg == "--suppress-output":
			options.Opts.Stdout = io.Discard
			options.ShowBanner = false
		case mode == RunOptionsGenerated && arg == "--verbose":
			options.Opts.Verbosity++
		case mode == RunOptionsGenerated && generatedVerbosityFlag(arg) > 0:
			options.Opts.Verbosity += generatedVerbosityFlag(arg)
		case mode == RunOptionsGenerated && arg == "--preserve-stdin":
			return RunOptions{}, fmt.Errorf("run options: --preserve-stdin is unavailable in precompiled executables; pass workflow input as a JSON object")
		case strings.HasPrefix(arg, "{"):
			if err := json.Unmarshal([]byte(arg), &options.Payload); err != nil {
				return RunOptions{}, fmt.Errorf("invalid JSON payload: %v", err)
			}
		case mode == RunOptionsGenerated && strings.HasPrefix(arg, "-") && !generatedNegativeNumber(arg):
			return RunOptions{}, fmt.Errorf("run options: flag %q is unsupported by the precompiled runtime; Flow @flag declarations are not included; pass input as a JSON object or rebuild without --precompiled", arg)
		case mode == RunOptionsGenerated:
			return RunOptions{}, fmt.Errorf("run options: positional argument %q is unsupported by the precompiled runtime; pass input as a JSON object or rebuild without --precompiled", arg)
		default:
			if isSeparatedFlag(arg) && !isStandaloneSwitch(arg) {
				if i+1 < len(args) {
					next := args[i+1]
					if !isStandaloneSwitch(next) && !(isSwitchLike(next) && !isNegativeNumber(next)) {
						i++
						options.Flags = append(options.Flags, arg+"="+next)
						continue
					}
				}
				// A bare flag may be a boolean schema input; leave its
				// interpretation to the workflow CLI.
				options.Flags = append(options.Flags, arg)
				continue
			}
			options.Flags = append(options.Flags, arg)
		}
	}
	if mode == RunOptionsSource {
		options.Opts.Verbosity = countRunVerbosity(options.Flags)
	}
	return options, nil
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
