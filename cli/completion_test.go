package cli

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func TestCompletionRegistersNflowBinary(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "pwsh", "powershell"} {
		t.Run(shell, func(t *testing.T) {
			var script bytes.Buffer
			if err := Completion(shell, &script); err != nil {
				t.Fatalf("Completion(%q): %v", shell, err)
			}
			if !strings.Contains(script.String(), "nflow") {
				t.Fatalf("completion script for %q does not mention nflow", shell)
			}
			if strings.Contains(script.String(), "nexssflow") {
				t.Fatalf("completion script for %q refers to the wrong executable:\n%s", shell, script.String())
			}
		})
	}
}

func TestCompletionIncludesTestCommand(t *testing.T) {
	for _, shell := range SupportedShells {
		t.Run(shell, func(t *testing.T) {
			var script bytes.Buffer
			if err := Completion(shell, &script); err != nil {
				t.Fatalf("Completion(%q): %v", shell, err)
			}
			if !completionIncludesCommand(shell, script.String(), "test") {
				t.Fatalf("completion script for %q does not expose the test command", shell)
			}
		})
	}
}

func TestCompletionOmitsStandaloneServeCommand(t *testing.T) {
	for _, shell := range SupportedShells {
		t.Run(shell, func(t *testing.T) {
			var script bytes.Buffer
			if err := Completion(shell, &script); err != nil {
				t.Fatalf("Completion(%q): %v", shell, err)
			}
			if completionIncludesCommand(shell, script.String(), "serve") {
				t.Fatalf("completion script for %q still exposes the standalone serve command", shell)
			}
		})
	}
}

func TestFmtCompletionIncludesOptions(t *testing.T) {
	for _, shell := range SupportedShells {
		t.Run(shell, func(t *testing.T) {
			var script bytes.Buffer
			if err := Completion(shell, &script); err != nil {
				t.Fatalf("Completion(%q): %v", shell, err)
			}
			for _, option := range []string{"--write", "--check", "--stdin", "--source-root"} {
				if !strings.Contains(script.String(), option) {
					t.Errorf("completion script for %q does not advertise fmt option %q", shell, option)
				}
			}
		})
	}
}

func TestBuildCompletionIncludesPrecompiledOption(t *testing.T) {
	for _, shell := range SupportedShells {
		t.Run(shell, func(t *testing.T) {
			var script bytes.Buffer
			if err := Completion(shell, &script); err != nil {
				t.Fatalf("Completion(%q): %v", shell, err)
			}
			for _, option := range []string{"--precompiled", "--embedded"} {
				if !strings.Contains(script.String(), option) {
					t.Fatalf("completion script for %q does not advertise the build %s option", shell, option)
				}
			}
		})
	}
}

func TestCompletionIncludesRegisteredCommands(t *testing.T) {
	for _, shell := range SupportedShells {
		t.Run(shell, func(t *testing.T) {
			var script bytes.Buffer
			if err := Completion(shell, &script); err != nil {
				t.Fatalf("Completion(%q): %v", shell, err)
			}
			for _, command := range []string{"fmt", "lsp", "toolchain"} {
				if !completionIncludesCommand(shell, script.String(), command) {
					t.Errorf("completion script for %q does not expose registered command %q", shell, command)
				}
			}
			for _, unsupported := range []string{"--budget=", "--max-tokens="} {
				if strings.Contains(script.String(), unsupported) {
					t.Errorf("completion script for %q advertises unsupported option %q", shell, unsupported)
				}
			}
		})
	}
}

func completionIncludesCommand(shell, script, command string) bool {
	for line := range strings.SplitSeq(script, "\n") {
		line = strings.TrimSpace(line)
		switch shell {
		case "bash":
			commands, found := strings.CutPrefix(line, "subcommands=")
			if found {
				if slices.Contains(strings.Fields(strings.Trim(commands, `"`)), command) {
					return true
				}
			}
		case "zsh":
			entry := strings.Trim(line, "'")
			name, _, found := strings.Cut(entry, ":")
			if found && name == command {
				return true
			}
		case "pwsh", "powershell":
			if !strings.Contains(line, "$subcommands") {
				continue
			}
			values, found := strings.CutPrefix(line, "$subcommands = @(")
			if !found {
				continue
			}
			values = strings.TrimSuffix(values, ")")
			for candidate := range strings.SplitSeq(values, ",") {
				if strings.Trim(strings.TrimSpace(candidate), "'") == command {
					return true
				}
			}
		}
	}
	return false
}
