package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

// SupportedShells lists the shells for which completion scripts exist.
var SupportedShells = []string{"bash", "zsh", "pwsh", "powershell"}

// Completion writes a completion script for the named shell to w.
func Completion(shell string, w io.Writer) error {
	shell = strings.ToLower(strings.TrimSpace(shell))
	switch shell {
	case "bash":
		_, err := io.WriteString(w, bashCompletionScript())
		return err
	case "zsh":
		_, err := io.WriteString(w, zshCompletionScript())
		return err
	case "pwsh", "powershell":
		_, err := io.WriteString(w, pwshCompletionScript())
		return err
	case "":
		return fmt.Errorf("completion: shell name required (one of: %s)", strings.Join(SupportedShells, ", "))
	default:
		return fmt.Errorf("completion: unsupported shell %q (supported: %s)", shell, strings.Join(SupportedShells, ", "))
	}
}

// ErrCompletionEmpty is reserved for future dynamic completions that
// may return nothing. Kept for API stability.
var ErrCompletionEmpty = errors.New("completion: nothing to complete")

type completionSubcommand struct {
	name  string
	flags []string
}

type completionSpec struct {
	name        string
	description string
	flags       []string
	values      []string
	files       bool
	dirs        bool
	subcommands []completionSubcommand
}

var completionCommands = []completionSpec{
	{name: "run", description: "run a .nflow pipeline", flags: []string{"-v", "-vv", "-vvv", "--assert=", "--approval=", "--config=", "--journal-dir=", "--execution-id=", "--preserve-stdin", "--suppress-output", "--types="}, files: true},
	{name: "test", description: "run .nflow acceptance entrypoints in a directory", dirs: true},
	{name: "build", description: "compile a .nflow into a standalone executable", flags: []string{"-o", "--output=", "--debug", "-d", "--no-trimpath", "--all-bundles", "--embedded", "--precompiled"}, files: true},
	{name: "lint", description: "check .nflow sources", flags: []string{flagSourceRoot, "--types="}, files: true},
	{name: "explain", description: "inspect a .nflow file", files: true},
	{name: "expand", description: "show macro expansions", files: true},
	{name: "catalog", description: "dump the compiler catalog"},
	{name: "list", description: "list compiler capabilities", files: true},
	{name: "show", description: "show one compiler capability"},
	{name: "init", description: "initialize a project or bundle"},
	{name: "self", description: "manage the nflow binary, run self-tests, or benchmark scenarios", subcommands: []completionSubcommand{
		{name: "bench", flags: []string{"--path", "--iterations", "--warmup", "--profile", "--cpu-profile", flagJSON, "--list"}}, {name: "test", flags: []string{"--verbose", flagJSON, "--no-color", "--syntax-only"}}, {name: "up"},
	}},
	{name: "require", description: "generate glue or manage direct @require selectors", files: true, subcommands: []completionSubcommand{
		{name: "check", flags: []string{flagPackage}}, {name: "update", flags: []string{flagPackage}}, {name: "pin", flags: []string{flagPackage}}, {name: "reset"},
	}},
	{name: "pin", description: "alias for require pin", flags: []string{flagPackage}, files: true},
	{name: "info", description: "describe a .nflow file", files: true},
	{name: "completion", description: "print a shell completion script", values: SupportedShells},
	{name: "version", description: "print build info", subcommands: []completionSubcommand{{name: "check"}}},
	{name: "update", description: "rewrite NFlow version references in this project to the running nflow release", flags: []string{"--dry-run", "-n"}, dirs: true},
	{name: "help", description: "print usage"},
	{name: "env", description: "show NFlow environment settings"},
	{name: "cache", description: "inspect or clean cached harness runners and toolchains", subcommands: []completionSubcommand{
		{name: "info"}, {name: "clean", flags: []string{"--harness", "--toolchains", "--all"}},
	}},
	{name: "fmt", description: "format .nflow source", flags: []string{"--write", "--check", "--stdin", flagSourceRoot}, files: true},
	{name: "lsp", description: "start the language server"},
	{name: "toolchain", description: "pin an NFlow release in nflow.lock"},
}

func completionNames(commands []completionSpec) []string {
	names := make([]string, len(commands))
	for index, command := range commands {
		names[index] = command.name
	}
	return names
}

func completionSubcommandNames(command completionSpec) []string {
	names := make([]string, len(command.subcommands))
	for index, subcommand := range command.subcommands {
		names[index] = subcommand.name
	}
	return names
}

func completionSelected(commands []completionSpec, include func(completionSpec) bool) []string {
	names := make([]string, 0, len(commands))
	for _, command := range commands {
		if include(command) {
			names = append(names, command.name)
		}
	}
	return names
}

func bashCompletionScript() string {
	var out strings.Builder
	out.WriteString(`# nflow bash completion: nflow completion bash > ~/.local/share/bash-completion/completions/nflow
_nflow() {
    local cur prev sub op flags
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"
    subcommands="`)
	out.WriteString(strings.Join(completionNames(completionCommands), " "))
	out.WriteString(`"
    if [ "$COMP_CWORD" -eq 1 ]; then
        COMPREPLY=($(compgen -W "$subcommands" -- "$cur"))
        return
    fi
    sub="${COMP_WORDS[1]}"
    op="${COMP_WORDS[2]}"
    flags=""
    case "$sub" in
`)
	for _, command := range completionCommands {
		switch {
		case len(command.subcommands) > 0:
			fmt.Fprintf(&out, "        %s)\n", command.name)
			fmt.Fprintf(&out, "            if [ \"$COMP_CWORD\" -eq 2 ]; then COMPREPLY=($(compgen -W \"%s\" -- \"$cur\")); return; fi\n", strings.Join(completionSubcommandNames(command), " "))
			out.WriteString("            case \"$op\" in\n")
			for _, subcommand := range command.subcommands {
				if len(subcommand.flags) > 0 {
					fmt.Fprintf(&out, "                %s) flags=\"%s\" ;;\n", subcommand.name, strings.Join(subcommand.flags, " "))
				}
			}
			out.WriteString("            esac ;;\n")
		case len(command.flags) > 0 || len(command.values) > 0:
			flags := append(append([]string(nil), command.flags...), command.values...)
			fmt.Fprintf(&out, "        %s) flags=\"%s\" ;;\n", command.name, strings.Join(flags, " "))
		}
	}
	out.WriteString(`        *) flags="" ;;
    esac
    if [[ ( "$sub" == "lint" || "$sub" == "fmt" ) && "$prev" == "--source-root" ]]; then
        COMPREPLY=($(compgen -d -- "$cur"))
        return
    fi
    if [[ "$sub" == "self" && "$op" == "bench" && ( "$prev" == "--path" || "$prev" == "--iterations" || "$prev" == "--warmup" || "$prev" == "--cpu-profile" ) ]]; then
        COMPREPLY=()
        return
    fi
    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "$flags" -- "$cur"))
        return
    fi
    case "$sub" in
`)
	for _, command := range completionCommands {
		switch {
		case len(command.values) > 0:
			fmt.Fprintf(&out, "        %s) COMPREPLY=($(compgen -W \"%s\" -- \"$cur\")) ;;\n", command.name, strings.Join(command.values, " "))
		case command.dirs:
			fmt.Fprintf(&out, "        %s) COMPREPLY=($(compgen -d -- \"$cur\")) ;;\n", command.name)
		case command.files:
			fmt.Fprintf(&out, "        %s) COMPREPLY=($(compgen -f -X '!*.nflow' -- \"$cur\")) ;;\n", command.name)
		}
	}
	out.WriteString(`        *) COMPREPLY=() ;;
    esac
}
complete -F _nflow nflow
`)
	return out.String()
}

func zshFlagSpec(flag string) string {
	specs := map[string]string{
		flagSourceRoot: "'--source-root=[confine filesystem @include paths to this directory]:directory:_files -/'", "--types=": "'--types=[strict compile-time type analysis]:mode:(strict default)'",
		"-o": "'-o:output file:_files'", "--output=": "'--output=:output file:_files'", flagPackage: "'--package=[select requirements by exact import or glob]:pattern:'",
	}
	if spec, ok := specs[flag]; ok {
		return spec
	}
	return "'" + flag + "'"
}

func zshArgumentSpecs(flags []string, files, dirs bool) []string {
	specs := make([]string, 0, len(flags)+1)
	for _, flag := range flags {
		specs = append(specs, zshFlagSpec(flag))
	}
	if files {
		specs = append(specs, `'1:flow file:_files -g "*.nflow"'`)
	}
	if dirs {
		specs = append(specs, `'1:directory:_files -/'`)
	}
	return specs
}

func zshCompletionScript() string {
	var out strings.Builder
	out.WriteString(`#compdef nflow
# nflow zsh completion.
# Install: nflow completion zsh > "${fpath[1]}/_nflow"
_nflow() {
    local -a subcommands
    subcommands=(
`)
	for _, command := range completionCommands {
		fmt.Fprintf(&out, "        '%s:%s'\n", command.name, command.description)
	}
	out.WriteString(`    )
    if (( CURRENT == 2 )); then
        _describe -t commands 'nflow command' subcommands
        return
    fi
    local sub="${words[2]}"
    case "$sub" in
`)
	for _, command := range completionCommands {
		fmt.Fprintf(&out, "        %s)\n", command.name)
		if len(command.subcommands) > 0 {
			fmt.Fprintf(&out, "            if (( CURRENT == 3 )); then\n                _values 'operation' %s\n", strings.Join(completionSubcommandNames(command), " "))
			for _, subcommand := range command.subcommands {
				specs := zshArgumentSpecs(subcommand.flags, command.files, false)
				if len(specs) > 0 {
					fmt.Fprintf(&out, "            elif [[ \"${words[3]}\" == \"%s\" ]]; then\n                _arguments %s\n", subcommand.name, strings.Join(specs, " "))
				}
			}
			out.WriteString("            fi\n")
		} else if len(command.values) > 0 {
			fmt.Fprintf(&out, "            _values 'shell' %s\n", strings.Join(command.values, " "))
		} else if specs := zshArgumentSpecs(command.flags, command.files, command.dirs); len(specs) > 0 {
			fmt.Fprintf(&out, "            _arguments %s\n", strings.Join(specs, " "))
		}
		out.WriteString("            ;;\n")
	}
	out.WriteString(`    esac
}
_nflow "$@"
`)
	return out.String()
}

func powerShellQuoted(values []string) string {
	quoted := make([]string, len(values))
	for index, value := range values {
		quoted[index] = "'" + value + "'"
	}
	return strings.Join(quoted, ", ")
}

func pwshCompletionScript() string {
	var out strings.Builder
	out.WriteString(`# nflow PowerShell completion: nflow completion pwsh >> $PROFILE
Register-ArgumentCompleter -Native -CommandName nflow -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)
`)
	fmt.Fprintf(&out, "    $subcommands = @(%s)\n", powerShellQuoted(completionNames(completionCommands)))
	fmt.Fprintf(&out, "    $shells = @(%s)\n", powerShellQuoted(SupportedShells))
	out.WriteString(`
    function emit([string[]]$values, [string]$kind) {
        foreach ($v in $values) {
            if ($v -like "$wordToComplete*") {
                [System.Management.Automation.CompletionResult]::new($v, $v, $kind, $v)
            }
        }
    }
    function emitPaths([bool]$directories) {
        $items = if ($directories) { Get-ChildItem -Directory -ErrorAction SilentlyContinue } else {
            $pattern = if ($wordToComplete) { "$wordToComplete*.nflow" } else { "*.nflow" }
            Get-ChildItem -Filter $pattern -File -ErrorAction SilentlyContinue
        }
        $items | Where-Object { $_.Name -like "$wordToComplete*" } | ForEach-Object {
            [System.Management.Automation.CompletionResult]::new(
                $_.Name, $_.Name, 'ProviderItem', $_.FullName)
        }
    }
    $tokens = $commandAst.CommandElements
    if ($tokens.Count -le 1 -or
        ($tokens.Count -eq 2 -and $cursorPosition -le $tokens[1].Extent.EndOffset)) {
        emit $subcommands 'ParameterValue'
        return
    }
    $sub = $tokens[1].ToString()
    if ($sub -eq 'completion') {
        emit $shells 'ParameterValue'
        return
    }
    if (($sub -eq 'lint' -or $sub -eq 'fmt') -and $tokens.Count -ge 3 -and $tokens[-2].ToString() -eq '--source-root') {
        emitPaths $true
        return
    }
    if ($sub -eq 'self' -and $tokens.Count -ge 4 -and
        $tokens[-2].ToString() -in @('--path', '--iterations', '--warmup', '--cpu-profile')) {
        return
    }
`)
	for _, command := range completionCommands {
		if len(command.subcommands) == 0 {
			continue
		}
		subcommands := powerShellQuoted(completionSubcommandNames(command))
		fmt.Fprintf(&out, `
    if ($sub -eq '%s' -and ($tokens.Count -le 2 -or
        ($tokens.Count -eq 3 -and $tokens[2].ToString() -notin @(%s)))) {
        emit @(%s) 'ParameterValue'
        return
    }
`, command.name, subcommands, subcommands)
	}
	out.WriteString(`
    $flags = switch ($sub) {
`)
	for _, command := range completionCommands {
		switch {
		case len(command.flags) > 0:
			fmt.Fprintf(&out, "        '%s' { @(%s) }\n", command.name, powerShellQuoted(command.flags))
		case len(command.subcommands) > 0:
			hasFlags := false
			for _, subcommand := range command.subcommands {
				hasFlags = hasFlags || len(subcommand.flags) > 0
			}
			if !hasFlags {
				continue
			}
			fmt.Fprintf(&out, "        '%s' { ", command.name)
			first := true
			for _, subcommand := range command.subcommands {
				if len(subcommand.flags) == 0 {
					continue
				}
				keyword := "elseif"
				if first {
					keyword = "if"
					first = false
				}
				fmt.Fprintf(&out, "%s ($tokens.Count -ge 3 -and $tokens[2].ToString() -eq '%s') { @(%s) } ", keyword, subcommand.name, powerShellQuoted(subcommand.flags))
			}
			out.WriteString("else { @() } }\n")
		}
	}
	out.WriteString(`        default { @() }
    }
    if ($wordToComplete -like '-*') {
        emit $flags 'ParameterName'
        return
    }
`)
	dirs := completionSelected(completionCommands, func(command completionSpec) bool { return command.dirs })
	fmt.Fprintf(&out, `
    if ($sub -in @(%s)) {
        emitPaths $true
        return
    }
    if ($sub -in @(%s)) {
        emitPaths $false
    }
}
`, powerShellQuoted(dirs), powerShellQuoted(completionSelected(completionCommands, func(command completionSpec) bool { return command.files })))
	return out.String()
}
