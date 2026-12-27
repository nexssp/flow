package builder

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/nexssp/flow/compiler"
	flowconfig "github.com/nexssp/flow/extensions/config"
)

const (
	generatedCLIKindFlag    = "flag"
	generatedCLIKindArg     = "arg"
	generatedCLIKindConfig  = "config"
	generatedCLITypeString  = "string"
	generatedCLITypeFloat64 = "float64"
	generatedApprovalName   = "approval"
)

type generatedCLIFlag struct {
	Name       string
	Aliases    []string
	Type       string
	Usage      string
	Default    string
	Required   bool
	FromConfig bool
}

type generatedCLICommand struct {
	Name         string
	Aliases      []string
	Description  string
	Default      bool
	PipelineName string
	Position     compiler.Position
}

type generatedCLIArgument struct {
	Index    int
	Required bool
	Default  string
}

type generatedCLIProgram struct {
	Flags     []generatedCLIFlag
	Commands  []generatedCLICommand
	Arguments []generatedCLIArgument
}

func (program *generatedCLIProgram) needsBinder() bool {
	return len(program.Flags) != 0 || len(program.Commands) != 0 || len(program.Arguments) != 0
}

func (program *generatedCLIProgram) configDefaults() map[string]string {
	defaults := make(map[string]string)
	for _, flag := range program.Flags {
		if flag.FromConfig {
			defaults[flag.Name] = flag.Default
		}
	}
	return defaults
}

func (program *generatedCLIProgram) flagIndex(name string) int {
	for index := range program.Flags {
		if program.Flags[index].Name == name {
			return index
		}
	}
	return -1
}

func (program *generatedCLIProgram) declareFlag(name string, required bool) {
	if name == "" {
		return
	}
	index := program.flagIndex(name)
	if index < 0 {
		program.Flags = append(program.Flags, generatedCLIFlag{
			Name:     name,
			Aliases:  []string{name},
			Type:     generatedCLITypeString,
			Required: required,
		})
		return
	}
	if required {
		program.Flags[index].Required = true
	}
	if len(program.Flags[index].Aliases) == 0 {
		program.Flags[index].Aliases = []string{name}
	}
}

func (program *generatedCLIProgram) declareConfigFlag(key string, info flowconfig.CLIFlag, defaultValue string) {
	if key == "" {
		return
	}
	aliases := make([]string, 0, len(info.Aliases)+1)
	add := func(alias string) {
		alias = strings.TrimSpace(alias)
		if alias != "" && !slices.Contains(aliases, alias) {
			aliases = append(aliases, alias)
		}
	}
	add(key)
	for _, alias := range info.Aliases {
		add(alias)
	}
	index := program.flagIndex(key)
	if index < 0 {
		program.Flags = append(program.Flags, generatedCLIFlag{
			Name:       key,
			Aliases:    aliases,
			Type:       generatedCLIFlagType(defaultValue),
			Usage:      info.Usage,
			Default:    defaultValue,
			FromConfig: true,
		})
		return
	}
	flag := &program.Flags[index]
	for _, alias := range aliases {
		if !slices.Contains(flag.Aliases, alias) {
			flag.Aliases = append(flag.Aliases, alias)
		}
	}
	if flag.Usage == "" {
		flag.Usage = info.Usage
	}
	if flag.Default == "" {
		flag.Default = defaultValue
	}
	flag.FromConfig = true
}

func (program *generatedCLIProgram) declareArgument(index int, required bool, fallback string) {
	if index < 1 {
		return
	}
	for i := range program.Arguments {
		if program.Arguments[i].Index != index {
			continue
		}
		if required {
			program.Arguments[i].Required = true
		}
		if program.Arguments[i].Default == "" {
			program.Arguments[i].Default = fallback
		}
		return
	}
	program.Arguments = append(program.Arguments, generatedCLIArgument{
		Index:    index,
		Required: required,
		Default:  fallback,
	})
}

func generatedCLIFlagType(defaultValue string) string {
	trimmed := strings.TrimSpace(defaultValue)
	if strings.EqualFold(trimmed, "true") || strings.EqualFold(trimmed, "false") {
		return "bool"
	}
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		return "[]string"
	}
	if _, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return "int"
	}
	if strings.ContainsAny(trimmed, ".eE") {
		if _, err := strconv.ParseFloat(trimmed, 64); err == nil {
			return generatedCLITypeFloat64
		}
	}
	return generatedCLITypeString
}

func generatedConfigCLIFromMeta(meta map[string]any) map[string]flowconfig.CLIFlag {
	result := make(map[string]flowconfig.CLIFlag)
	var collect func(map[string]any)
	collect = func(current map[string]any) {
		if current == nil {
			return
		}
		for key, flag := range flowconfig.CLIFlagsFromMeta(current) {
			if _, exists := result[key]; !exists {
				result[key] = flag
			}
		}
		for _, imported := range compiler.SourceImports(current) {
			if imported.Source != nil {
				collect(imported.Source.MetadataReadOnly())
			}
		}
	}
	collect(meta)
	return result
}

func generatedConfigValuesFromMeta(meta map[string]any) map[string]string {
	result := make(map[string]string)
	var collect func(map[string]any)
	collect = func(current map[string]any) {
		if current == nil {
			return
		}
		if values, ok := current["config"].(map[string]string); ok {
			for key, value := range values {
				if _, exists := result[key]; !exists {
					result[key] = value
				}
			}
		}
		for _, imported := range compiler.SourceImports(current) {
			if imported.Source != nil {
				collect(imported.Source.MetadataReadOnly())
			}
		}
	}
	collect(meta)
	return result
}

func (program *generatedCLIProgram) collectConfigFlags(meta map[string]any) {
	configValues := generatedConfigValuesFromMeta(meta)
	for key, flag := range generatedConfigCLIFromMeta(meta) {
		program.declareConfigFlag(key, flag, configValues[key])
	}
}

func (program *generatedCLIProgram) collectCommands(pipelines map[string]generatedPipelineDefinition) {
	names := make([]string, 0, len(pipelines))
	for name := range pipelines {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, raw := range pipelines[name].Modifiers {
			key, value, hasValue := strings.Cut(raw, "=")
			if !hasValue {
				continue
			}
			switch strings.TrimSpace(key) {
			case "cli":
				commandSpec, description, _ := strings.Cut(value, ":")
				commandNames := strings.Split(commandSpec, "|")
				if len(commandNames) == 0 {
					continue
				}
				commandName := strings.TrimSpace(commandNames[0])
				if commandName == "" {
					continue
				}
				aliases := make([]string, 0, len(commandNames)-1)
				for _, alias := range commandNames[1:] {
					if alias = strings.TrimSpace(alias); alias != "" {
						aliases = append(aliases, alias)
					}
				}
				program.Commands = append(program.Commands, generatedCLICommand{
					Name:         commandName,
					Aliases:      aliases,
					Description:  strings.TrimSpace(description),
					PipelineName: name,
					Position:     pipelines[name].Position,
				})
			case "cli-root":
				program.Commands = append(program.Commands, generatedCLICommand{
					Description:  strings.TrimSpace(value),
					Default:      true,
					PipelineName: name,
					Position:     pipelines[name].Position,
				})
			}
		}
	}
}

// validate rejects aliases that would be shadowed by runner-owned options or
// assigned to two different workflow flags/commands. Keeping this check at
// build time gives a positioned diagnostic instead of a binary that fails
// every invocation.
func (program *generatedCLIProgram) validate() error {
	flags := append([]generatedCLIFlag(nil), program.Flags...)
	sort.Slice(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })
	aliasOwners := make(map[string]string)
	for _, flag := range flags {
		for _, raw := range append([]string{flag.Name}, flag.Aliases...) {
			alias := strings.TrimLeft(strings.TrimSpace(raw), "-")
			if alias == "" {
				continue
			}
			if generatedReservedCLIFlagAlias(alias) {
				return fmt.Errorf("CLI flag %q alias %q conflicts with a built-in nflow option", flag.Name, alias)
			}
			if previous, exists := aliasOwners[alias]; exists && previous != flag.Name {
				return fmt.Errorf("CLI flag aliases conflict: -%s is assigned to both %q and %q", alias, previous, flag.Name)
			}
			aliasOwners[alias] = flag.Name
		}
	}
	commandOwners := make(map[string]string)
	for _, command := range program.Commands {
		for _, raw := range append([]string{command.Name}, command.Aliases...) {
			alias := strings.TrimLeft(strings.TrimSpace(raw), "-")
			if alias == "" {
				continue
			}
			if previous, exists := commandOwners[alias]; exists && previous != command.Name {
				return fmt.Errorf("CLI command aliases conflict: %q is assigned to both %q and %q", alias, previous, command.Name)
			}
			commandOwners[alias] = command.Name
		}
	}
	return nil
}

// validateCommandDispatch fails closed when declared :cli commands cannot be
// dispatched by a precompiled executable. Generated binaries contain only the
// top-level program graph, so multiple named commands or a command declared on
// a non-root pipeline would otherwise execute the wrong workflow.
func (program *generatedCLIProgram) validateCommandDispatch(rootPipeline string) error {
	named := 0
	for _, command := range program.Commands {
		if command.Default {
			continue
		}
		named++
		if named > 1 {
			return compiler.SourceError(command.Position,
				"precompiled build does not support multiple :cli commands (including %q); declare one command on the top-level pipeline or use nflow build --embedded",
				command.Name)
		}
		if rootPipeline == "" || (command.PipelineName != "" && command.PipelineName != rootPipeline) {
			return compiler.SourceError(command.Position,
				"precompiled build cannot dispatch :cli command %q to pipeline %q; declare the command on the top-level pipeline or use nflow build --embedded",
				command.Name, command.PipelineName)
		}
	}
	return nil
}

func generatedReservedCLIFlagAlias(alias string) bool {
	switch alias {
	case "json", "info", "suppress-output", "flow-banner", "help", "h", "flow-help",
		"verbose", "preserve-stdin", "assert", "journal-dir", "execution-id", generatedApprovalName:
		return true
	}
	return alias != "" && strings.Trim(alias, "v") == ""
}

type generatedCLIReference struct {
	Kind        string
	Name        string
	Index       int
	Fallback    string
	HasFallback bool
	Required    bool
}

func generatedCLIReferenceFromString(raw string) (generatedCLIReference, bool) {
	if !strings.HasPrefix(raw, "@") {
		return generatedCLIReference{}, false
	}
	expression := raw
	fallback := ""
	hasFallback := false
	if left, right, ok := strings.Cut(raw, "??"); ok {
		expression = strings.TrimSpace(left)
		candidate := compiler.TrimQuotes(strings.TrimSpace(right))
		if strings.TrimSpace(candidate) != "" {
			fallback = candidate
			hasFallback = true
		}
	}
	if name, ok := strings.CutPrefix(expression, "@flag."); ok {
		name = strings.TrimSpace(name)
		if name == "" || strings.ContainsAny(name, " \t") {
			return generatedCLIReference{}, false
		}
		return generatedCLIReference{Kind: generatedCLIKindFlag, Name: name, Fallback: fallback, HasFallback: hasFallback, Required: !hasFallback}, true
	}
	if indexText, ok := strings.CutPrefix(expression, "@arg."); ok {
		index, err := strconv.Atoi(strings.TrimSpace(indexText))
		if err != nil || index < 1 {
			return generatedCLIReference{}, false
		}
		return generatedCLIReference{Kind: generatedCLIKindArg, Index: index, Fallback: fallback, HasFallback: hasFallback, Required: !hasFallback}, true
	}
	if key, ok := strings.CutPrefix(expression, "@config."); ok {
		key = strings.TrimSpace(key)
		if key == "" || strings.ContainsAny(key, " \t") {
			return generatedCLIReference{}, false
		}
		return generatedCLIReference{Kind: generatedCLIKindConfig, Name: key, Fallback: fallback, HasFallback: hasFallback, Required: !hasFallback}, true
	}
	return generatedCLIReference{}, false
}

func generatedCLIReferenceFromRef(ref string) (generatedCLIReference, bool) {
	return generatedCLIReferenceFromString("@" + ref)
}

func (state *generatedLoweringState) cliReferenceExpression(reference generatedCLIReference) string {
	switch reference.Kind {
	case generatedCLIKindFlag:
		if state.cli != nil {
			state.cli.declareFlag(reference.Name, reference.Required)
		}
		return fmt.Sprintf("runner.GeneratedCLIFlag(ctx, %s, %s)", strconv.Quote(reference.Name), strconv.Quote(reference.Fallback))
	case generatedCLIKindArg:
		if state.cli != nil {
			state.cli.declareArgument(reference.Index, reference.Required, reference.Fallback)
		}
		return fmt.Sprintf("runner.GeneratedCLIArgument(ctx, %d, %s)", reference.Index, strconv.Quote(reference.Fallback))
	case generatedCLIKindConfig:
		configValues := generatedConfigValuesFromMeta(state.meta)
		value := configValues[reference.Name]
		if value == "" && reference.HasFallback {
			value = reference.Fallback
		}
		if state.cli != nil {
			if index := state.cli.flagIndex(reference.Name); index >= 0 && state.cli.Flags[index].FromConfig {
				return fmt.Sprintf("runner.GeneratedCLIConfigValue(ctx, %s, %s)", strconv.Quote(reference.Name), strconv.Quote(value))
			}
		}
		return strconv.Quote(value)
	default:
		return "nil"
	}
}

func (program *generatedCLIProgram) goLiteral() string {
	sortedFlags := append([]generatedCLIFlag(nil), program.Flags...)
	sort.Slice(sortedFlags, func(i, j int) bool { return sortedFlags[i].Name < sortedFlags[j].Name })
	sortedCommands := append([]generatedCLICommand(nil), program.Commands...)
	sort.SliceStable(sortedCommands, func(i, j int) bool {
		if sortedCommands[i].Default != sortedCommands[j].Default {
			return sortedCommands[i].Default
		}
		return sortedCommands[i].Name < sortedCommands[j].Name
	})
	sortedArguments := append([]generatedCLIArgument(nil), program.Arguments...)
	sort.Slice(sortedArguments, func(i, j int) bool { return sortedArguments[i].Index < sortedArguments[j].Index })

	var source strings.Builder
	source.WriteString("generatedcli.Definition{\n")
	if len(sortedFlags) != 0 {
		source.WriteString("Flags: []generatedcli.Flag{\n")
		for _, flag := range sortedFlags {
			fmt.Fprintf(&source, "{Name: %s, Aliases: []string{", strconv.Quote(flag.Name))
			for _, alias := range flag.Aliases {
				source.WriteString(strconv.Quote(alias))
				source.WriteByte(',')
			}
			fmt.Fprintf(&source, "}, Type: %s, Usage: %s, Default: %s, Required: %t, Config: %t},\n",
				strconv.Quote(flag.Type), strconv.Quote(flag.Usage), strconv.Quote(flag.Default), flag.Required, flag.FromConfig)
		}
		source.WriteString("},\n")
	}
	if len(sortedCommands) != 0 {
		source.WriteString("Commands: []generatedcli.Command{\n")
		for _, command := range sortedCommands {
			fmt.Fprintf(&source, "{Name: %s, Aliases: []string{", strconv.Quote(command.Name))
			for _, alias := range command.Aliases {
				source.WriteString(strconv.Quote(alias))
				source.WriteByte(',')
			}
			fmt.Fprintf(&source, "}, Description: %s, Default: %t},\n",
				strconv.Quote(command.Description), command.Default)
		}
		source.WriteString("},\n")
	}
	if len(sortedArguments) != 0 {
		source.WriteString("Arguments: []generatedcli.Argument{\n")
		for _, argument := range sortedArguments {
			fmt.Fprintf(&source, "{Index: %d, Required: %t, Default: %s},\n",
				argument.Index, argument.Required, strconv.Quote(argument.Default))
		}
		source.WriteString("},\n")
	}
	source.WriteString("}")
	return source.String()
}

//nolint:gocyclo // Emits grouped static help sections.
func (program *generatedCLIProgram) helpLines(sourceName string) []string {
	usage := "Usage: [options] [JSON-object]"
	if len(program.Commands) != 0 {
		usage += " [command]"
	}
	if len(program.Arguments) != 0 {
		usage += " [arguments]"
	}
	lines := []string{
		"Precompiled Flow program: " + sourceName,
		usage,
	}
	if len(program.Commands) != 0 {
		lines = append(lines, "", "Commands:")
		sorted := append([]generatedCLICommand(nil), program.Commands...)
		sort.SliceStable(sorted, func(i, j int) bool {
			if sorted[i].Default != sorted[j].Default {
				return sorted[i].Default
			}
			return sorted[i].Name < sorted[j].Name
		})
		for _, command := range sorted {
			display := command.Name
			if display == "" {
				display = "(default)"
			}
			if len(command.Aliases) != 0 {
				display += ", " + strings.Join(command.Aliases, ", ")
			}
			if command.Description != "" {
				lines = append(lines, fmt.Sprintf("  %-24s %s", display, command.Description))
			} else {
				lines = append(lines, "  "+display)
			}
		}
	}
	if len(program.Flags) != 0 {
		lines = append(lines, "", "Flags:")
		sorted := append([]generatedCLIFlag(nil), program.Flags...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
		for _, flag := range sorted {
			names := make([]string, 0, len(flag.Aliases)+1)
			seen := make(map[string]struct{})
			for _, alias := range append([]string{flag.Name}, flag.Aliases...) {
				alias = strings.TrimLeft(strings.TrimSpace(alias), "-")
				if alias == "" {
					continue
				}
				if _, exists := seen[alias]; exists {
					continue
				}
				seen[alias] = struct{}{}
				if len(alias) == 1 {
					names = append(names, "-"+alias)
				} else {
					names = append(names, "--"+alias)
				}
			}
			label := strings.Join(names, ", ") + generatedHelpTypeHint(flag.Type)
			if flag.Required {
				label += " (required)"
			}
			if flag.Default != "" {
				label += " (default: " + flag.Default + ")"
			}
			if flag.Usage != "" {
				lines = append(lines, fmt.Sprintf("  %-36s %s", label, flag.Usage))
			} else {
				lines = append(lines, "  "+label)
			}
		}
	}
	if len(program.Arguments) != 0 {
		lines = append(lines, "", "Arguments:")
		sorted := append([]generatedCLIArgument(nil), program.Arguments...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].Index < sorted[j].Index })
		for _, argument := range sorted {
			label := fmt.Sprintf("arg%d", argument.Index)
			if argument.Required {
				label += " (required)"
			}
			if argument.Default != "" {
				label += " (default: " + argument.Default + ")"
			}
			lines = append(lines, "  "+label)
		}
	}
	lines = append(lines,
		"",
		"Built-in options: --info, --json, --suppress-output, --preserve-stdin, --journal-dir, --execution-id, --approval, -v/-vv/-vvv, --help, --version",
	)
	if len(program.Flags) == 0 && len(program.Arguments) == 0 {
		lines = append(lines, "Workflow-specific flags and positional values are not included in this build.")
	} else {
		lines = append(lines, "Use --flag=value, --flag value, or short aliases such as -f value; use -- before positional values that begin with '-'.")
	}
	return lines
}

func generatedHelpTypeHint(raw string) string {
	typeName := strings.TrimSpace(raw)
	for strings.HasPrefix(typeName, "*") {
		typeName = strings.TrimSpace(typeName[1:])
	}
	if strings.HasPrefix(typeName, "[]") {
		return " <values...>"
	}
	switch typeName {
	case "", "string":
		return " <string>"
	case "bool":
		return ""
	case "int", "int8", "int16", "int32", "int64":
		return " <int>"
	case "uint", "uint8", "uint16", "uint32", "uint64":
		return " <uint>"
	case "float32", "float64":
		return " <float>"
	default:
		return " <" + typeName + ">"
	}
}
