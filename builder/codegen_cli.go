package builder

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/nexssp/flow/compiler"
	flowconfig "github.com/nexssp/flow/extensions/config"
	flowschema "github.com/nexssp/flow/extensions/schema"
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
	Name         string
	Aliases      []string
	Type         string
	Usage        string
	Default      string
	Required     bool
	FromConfig   bool
	RequestField bool
	Enum         []string
}

type generatedCLICommand struct {
	Name         string
	Aliases      []string
	Description  string
	Default      bool
	HasSchema    bool
	Flags        []generatedCLIFlag
	Arguments    []generatedCLIArgument
	PipelineName string
	Position     compiler.Position
}

type generatedCLIArgument struct {
	Index        int
	Name         string
	Type         string
	Usage        string
	Required     bool
	Default      string
	RequestField bool
	Enum         []string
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
	return generatedCLIFlagIndex(program.Flags, name)
}

func generatedCLIFlagIndex(flags []generatedCLIFlag, name string) int {
	for index := range flags {
		if flags[index].Name == name {
			return index
		}
	}
	return -1
}

func declareGeneratedFlag(flags *[]generatedCLIFlag, name string, required bool) {
	if name == "" {
		return
	}
	index := generatedCLIFlagIndex(*flags, name)
	if index < 0 {
		*flags = append(*flags, generatedCLIFlag{
			Name:     name,
			Aliases:  []string{name},
			Type:     generatedCLITypeString,
			Required: required,
		})
		return
	}
	if required {
		(*flags)[index].Required = true
	}
	if len((*flags)[index].Aliases) == 0 {
		(*flags)[index].Aliases = []string{name}
	}
}

func (program *generatedCLIProgram) declareFlag(name string, required bool) {
	declareGeneratedFlag(&program.Flags, name, required)
}

func (command *generatedCLICommand) declareFlag(name string, required bool) {
	declareGeneratedFlag(&command.Flags, name, required)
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
	declareGeneratedArgument(&program.Arguments, index, required, fallback)
}

func (command *generatedCLICommand) declareArgument(index int, required bool, fallback string) {
	declareGeneratedArgument(&command.Arguments, index, required, fallback)
}

func declareGeneratedArgument(arguments *[]generatedCLIArgument, index int, required bool, fallback string) {
	if index < 1 {
		return
	}
	for i := range *arguments {
		if (*arguments)[i].Index != index {
			continue
		}
		if required {
			(*arguments)[i].Required = true
		}
		if (*arguments)[i].Default == "" {
			(*arguments)[i].Default = fallback
		}
		return
	}
	*arguments = append(*arguments, generatedCLIArgument{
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
				if strings.TrimSpace(key) != "cli-root" {
					continue
				}
				value = ""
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
				seenAliases := map[string]struct{}{commandName: {}}
				for _, alias := range commandNames[1:] {
					alias = strings.TrimSpace(alias)
					if _, duplicate := seenAliases[alias]; alias != "" && !duplicate {
						seenAliases[alias] = struct{}{}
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

// collectCommandSchemas derives per-command flags and positionals from the
// request schema selected by each command pipeline's typed signature. Fields
// without a cli tag remain JSON-only request members; a command still carries
// HasSchema so its dispatcher always merges and validates the request boundary.
func (program *generatedCLIProgram) collectCommandSchemas(
	pipelines map[string]generatedPipelineDefinition,
	pipelineSchemas map[string]flowschema.Schema,
) error {
	for commandIndex := range program.Commands {
		command := &program.Commands[commandIndex]
		definition, exists := pipelines[command.PipelineName]
		if !exists {
			return compiler.SourceError(command.Position,
				"precompiled CLI command %q targets unknown pipeline %q", command.Name, command.PipelineName)
		}
		selection := definition.Signature.Input
		if selection.Name == "" {
			continue
		}
		if selection.Array {
			return compiler.SourceError(command.Position,
				"precompiled CLI command %q uses array request schema %q; CLI binding supports object request schemas only",
				command.Name, selection.Name)
		}
		schemaName := selection.Name
		if definition.Namespace != "" && !flowschema.IsScalarTypeName(schemaName) {
			qualified := definition.Namespace + schemaName
			if _, exists := pipelineSchemas[qualified]; exists {
				schemaName = qualified
			}
		}
		requestSchema, declared := pipelineSchemas[schemaName]
		if !declared {
			if flowschema.IsScalarTypeName(schemaName) {
				continue
			}
			return compiler.SourceError(command.Position,
				"precompiled CLI command %q references undeclared request schema %q", command.Name, schemaName)
		}
		command.HasSchema = true
		nextPositional := 1
		for fieldIndex := range requestSchema.Fields {
			field := &requestSchema.Fields[fieldIndex]
			cliTag := strings.TrimSpace(field.Tags["cli"])
			if cliTag == "" {
				continue
			}
			positional, aliases, err := generatedCLIFieldTag(cliTag)
			if err != nil {
				return compiler.SourceError(field.Position,
					"precompiled CLI command %q request schema %q field %q: %v",
					command.Name, requestSchema.Name, field.Name, err)
			}
			fieldType, enum := generatedCLIRequestFieldType(field)
			usage := strings.TrimSpace(field.Tags["usage"])
			if usage == "" {
				usage = strings.TrimSpace(field.Tags["description"])
			}
			required := generatedCLIRequestFieldRequired(field)
			if positional {
				command.Arguments = append(command.Arguments, generatedCLIArgument{
					Index:        nextPositional,
					Name:         field.JSONName,
					Type:         fieldType,
					Usage:        usage,
					Required:     required,
					Default:      field.Tags["default"],
					RequestField: true,
					Enum:         enum,
				})
				nextPositional++
				continue
			}
			if len(aliases) == 0 {
				aliases = []string{field.JSONName}
			} else if !slices.ContainsFunc(aliases, func(alias string) bool {
				return strings.TrimLeft(strings.TrimSpace(alias), "-") == field.JSONName
			}) {
				aliases = append(aliases, field.JSONName)
			}
			command.Flags = append(command.Flags, generatedCLIFlag{
				Name:         field.JSONName,
				Aliases:      aliases,
				Type:         fieldType,
				Usage:        usage,
				Default:      field.Tags["default"],
				Required:     required,
				RequestField: true,
				Enum:         enum,
			})
		}
	}
	return nil
}

func generatedCLIFieldTag(raw string) (positional bool, aliases []string, err error) {
	for part := range strings.SplitSeq(raw, ",") {
		part = strings.TrimSpace(part)
		switch part {
		case "":
		case "positional", "args":
			positional = true
		default:
			aliases = append(aliases, part)
		}
	}
	if positional && len(aliases) != 0 {
		return false, nil, errors.New("positional field cannot also declare flags")
	}
	return positional, aliases, nil
}

func generatedCLIRequestFieldRequired(field *flowschema.Field) bool {
	if field.Required {
		return true
	}
	for part := range strings.SplitSeq(field.Tags["validate"], ",") {
		rule := strings.TrimSpace(part)
		if rule == "dive" {
			return false
		}
		if rule == "required" {
			return true
		}
	}
	return false
}

//nolint:gocyclo // Maps every schema field kind to its parser-free CLI type.
func generatedCLIRequestFieldType(field *flowschema.Field) (cliType string, enum []string) {
	enum = slices.Clone(field.EnumValues)
	rawType := strings.TrimSpace(field.Type)
	for strings.HasPrefix(rawType, "*") {
		rawType = strings.TrimSpace(rawType[1:])
	}
	prefix := ""
	if strings.HasPrefix(rawType, "[]") {
		prefix = "[]"
		rawType = strings.TrimSpace(rawType[2:])
		for strings.HasPrefix(rawType, "*") {
			rawType = strings.TrimSpace(rawType[1:])
		}
	}
	switch field.Kind {
	case flowschema.KindDuration:
		return prefix + "duration", enum
	case flowschema.KindSecret:
		return prefix + "string", enum
	case flowschema.KindString:
		return prefix + "string", enum
	case flowschema.KindBool:
		return prefix + "bool", enum
	case flowschema.KindInt:
		if rawType == "int8" || rawType == "int16" || rawType == "int32" || rawType == "int64" ||
			rawType == "uint" || rawType == "uint8" || rawType == "uint16" || rawType == "uint32" || rawType == "uint64" {
			return prefix + rawType, enum
		}
		return prefix + "int", enum
	case flowschema.KindFloat:
		if rawType == "float32" {
			return prefix + "float32", enum
		}
		return prefix + "float64", enum
	case flowschema.KindStruct:
		if len(enum) != 0 || field.EnumType != "" {
			return prefix + "string", enum
		}
		return prefix + rawType, enum
	case flowschema.KindAny:
		return prefix + "json", enum
	default:
		return prefix + rawType, enum
	}
}

// validate rejects aliases that would be shadowed by runner-owned options or
// assigned to two different workflow flags/commands. Keeping this check at
// build time gives a positioned diagnostic instead of a binary that fails
// every invocation.
func (program *generatedCLIProgram) validate() error {
	globalOwners := make(map[string]string)
	if err := validateGeneratedCLIFlags(program.Flags, globalOwners); err != nil {
		return err
	}
	commandOwners := make(map[string]string)
	defaults := 0
	for commandIndex := range program.Commands {
		command := &program.Commands[commandIndex]
		if command.Default {
			defaults++
			if defaults > 1 {
				return errors.New("CLI declares more than one default command")
			}
		} else if strings.TrimSpace(command.Name) == "" {
			return errors.New("CLI command has an empty name")
		}
		if strings.TrimSpace(command.PipelineName) == "" {
			return fmt.Errorf("CLI command %q has no target pipeline", command.Name)
		}
		owners := make(map[string]string, len(globalOwners)+len(command.Flags))
		maps.Copy(owners, globalOwners)
		if err := validateGeneratedCLIFlags(command.Flags, owners); err != nil {
			return fmt.Errorf("CLI command %q: %w", command.Name, err)
		}
		seenArguments := make(map[int]struct{}, len(command.Arguments))
		for _, argument := range command.Arguments {
			if argument.Index < 1 {
				return fmt.Errorf("CLI command %q positional definition has invalid index %d", command.Name, argument.Index)
			}
			if _, exists := seenArguments[argument.Index]; exists {
				return fmt.Errorf("CLI command %q positional definition repeats index %d", command.Name, argument.Index)
			}
			seenArguments[argument.Index] = struct{}{}
		}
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

func validateGeneratedCLIFlags(flags []generatedCLIFlag, aliasOwners map[string]string) error {
	sorted := append([]generatedCLIFlag(nil), flags...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	for _, flag := range sorted {
		for _, raw := range append([]string{flag.Name}, flag.Aliases...) {
			alias := strings.TrimLeft(strings.TrimSpace(raw), "-")
			if alias == "" {
				continue
			}
			if generatedReservedCLIFlagAlias(alias) {
				return fmt.Errorf("CLI flag %q alias %q conflicts with a built-in nflow option", flag.Name, alias)
			}
			if previous, exists := aliasOwners[alias]; exists {
				if previous == flag.Name {
					continue
				}
				return fmt.Errorf("CLI flag aliases conflict: -%s is assigned to both %q and %q", alias, previous, flag.Name)
			}
			aliasOwners[alias] = flag.Name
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
			if state.cliCommand != nil {
				state.cliCommand.declareFlag(reference.Name, reference.Required)
			} else {
				state.cli.declareFlag(reference.Name, reference.Required)
			}
		}
		return fmt.Sprintf("runner.GeneratedCLIFlag(ctx, %s, %s)", strconv.Quote(reference.Name), strconv.Quote(reference.Fallback))
	case generatedCLIKindArg:
		if state.cli != nil {
			if state.cliCommand != nil {
				state.cliCommand.declareArgument(reference.Index, reference.Required, reference.Fallback)
			} else {
				state.cli.declareArgument(reference.Index, reference.Required, reference.Fallback)
			}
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
			writeGeneratedCLIFlag(&source, flag)
			source.WriteString(",\n")
		}
		source.WriteString("},\n")
	}
	if len(sortedCommands) != 0 {
		source.WriteString("Commands: []generatedcli.Command{\n")
		for commandIndex := range sortedCommands {
			command := &sortedCommands[commandIndex]
			fmt.Fprintf(&source, "{Name: %s, Aliases: []string{", strconv.Quote(command.Name))
			for _, alias := range command.Aliases {
				source.WriteString(strconv.Quote(alias))
				source.WriteByte(',')
			}
			fmt.Fprintf(&source, "}, Description: %s, Default: %t",
				strconv.Quote(command.Description), command.Default)
			if command.HasSchema {
				source.WriteString(", HasSchema: true")
			}
			if len(command.Flags) != 0 {
				source.WriteString(", Flags: []generatedcli.Flag{\n")
				flags := append([]generatedCLIFlag(nil), command.Flags...)
				sort.Slice(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })
				for _, flag := range flags {
					writeGeneratedCLIFlag(&source, flag)
					source.WriteString(",\n")
				}
				source.WriteString("}")
			}
			if len(command.Arguments) != 0 {
				source.WriteString(", Arguments: []generatedcli.Argument{\n")
				arguments := append([]generatedCLIArgument(nil), command.Arguments...)
				sort.Slice(arguments, func(i, j int) bool { return arguments[i].Index < arguments[j].Index })
				for _, argument := range arguments {
					writeGeneratedCLIArgument(&source, argument)
					source.WriteString(",\n")
				}
				source.WriteString("}")
			}
			source.WriteString("},\n")
		}
		source.WriteString("},\n")
	}
	if len(sortedArguments) != 0 {
		source.WriteString("Arguments: []generatedcli.Argument{\n")
		for _, argument := range sortedArguments {
			writeGeneratedCLIArgument(&source, argument)
			source.WriteString(",\n")
		}
		source.WriteString("},\n")
	}
	source.WriteString("}")
	return source.String()
}

func writeGeneratedCLIFlag(source *strings.Builder, flag generatedCLIFlag) {
	fmt.Fprintf(source, "{Name: %s, Aliases: []string{", strconv.Quote(flag.Name))
	for _, alias := range flag.Aliases {
		source.WriteString(strconv.Quote(alias))
		source.WriteByte(',')
	}
	fmt.Fprintf(source, "}, Type: %s, Usage: %s, Default: %s, Required: %t, Config: %t",
		strconv.Quote(flag.Type), strconv.Quote(flag.Usage), strconv.Quote(flag.Default), flag.Required, flag.FromConfig)
	if flag.RequestField {
		source.WriteString(", RequestField: true")
	}
	if len(flag.Enum) != 0 {
		source.WriteString(", Enum: []string{")
		for _, value := range flag.Enum {
			source.WriteString(strconv.Quote(value))
			source.WriteByte(',')
		}
		source.WriteString("}")
	}
	source.WriteByte('}')
}

func writeGeneratedCLIArgument(source *strings.Builder, argument generatedCLIArgument) {
	fmt.Fprintf(source, "{Index: %d", argument.Index)
	if argument.Name != "" {
		fmt.Fprintf(source, ", Name: %s", strconv.Quote(argument.Name))
	}
	if argument.Type != "" {
		fmt.Fprintf(source, ", Type: %s", strconv.Quote(argument.Type))
	}
	if argument.Usage != "" {
		fmt.Fprintf(source, ", Usage: %s", strconv.Quote(argument.Usage))
	}
	fmt.Fprintf(source, ", Required: %t, Default: %s", argument.Required, strconv.Quote(argument.Default))
	if argument.RequestField {
		source.WriteString(", RequestField: true")
	}
	if len(argument.Enum) != 0 {
		source.WriteString(", Enum: []string{")
		for _, value := range argument.Enum {
			source.WriteString(strconv.Quote(value))
			source.WriteByte(',')
		}
		source.WriteString("}")
	}
	source.WriteByte('}')
}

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
		for commandIndex := range sorted {
			command := &sorted[commandIndex]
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
		lines = append(lines, generatedCLIFlagHelpLines(program.Flags)...)
	}
	if len(program.Arguments) != 0 {
		lines = append(lines, "", "Arguments:")
		lines = append(lines, generatedCLIArgumentHelpLines(program.Arguments)...)
	}
	if len(program.Commands) != 0 {
		lines = append(lines, "Run 'help <command>' or '<command> --help' for command-specific options.")
	}
	lines = append(lines,
		"",
		"Built-in options: --info, --json, --suppress-output, --preserve-stdin, --journal-dir, --execution-id, --approval, -v/-vv/-vvv, --help, --version",
	)
	if len(program.Commands) == 0 && len(program.Flags) == 0 && len(program.Arguments) == 0 {
		lines = append(lines, "Workflow-specific flags and positional values are not included in this build.")
	} else {
		lines = append(lines, "Use --flag=value, --flag value, or short aliases such as -f value; use -- before positional values that begin with '-'.")
	}
	return lines
}

// commandHelpLines renders help for one statically declared command, including
// that command's request-schema flags and positionals.
func (program *generatedCLIProgram) commandHelpLines(sourceName string, command generatedCLICommand) []string {
	display := command.Name
	if display == "" {
		display = "(default)"
	}
	positional := ""
	arguments := append([]generatedCLIArgument(nil), command.Arguments...)
	sort.Slice(arguments, func(i, j int) bool { return arguments[i].Index < arguments[j].Index })
	for _, argument := range arguments {
		if argument.Name == "" {
			continue
		}
		if isGeneratedCLISliceType(argument.Type) {
			positional = " [" + argument.Name + "...]"
		} else {
			positional = " [" + argument.Name + "]"
		}
		break
	}
	lines := []string{
		"Precompiled Flow program: " + sourceName,
		"Command: " + display,
	}
	if command.Description != "" {
		lines = append(lines, command.Description)
	}
	if len(command.Aliases) != 0 {
		lines = append(lines, "Aliases: "+strings.Join(command.Aliases, ", "))
	}
	lines = append(lines, "", "Usage: "+display+" [options]"+positional)
	flags := append(append([]generatedCLIFlag(nil), program.Flags...), command.Flags...)
	sort.Slice(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })
	if len(flags) != 0 {
		lines = append(lines, "", "Flags:")
		lines = append(lines, generatedCLIFlagHelpLines(flags)...)
	}
	if len(arguments) != 0 {
		lines = append(lines, "", "Arguments:")
		lines = append(lines, generatedCLIArgumentHelpLines(arguments)...)
	}
	lines = append(lines,
		"",
		"Built-in options: --info, --json, --suppress-output, --preserve-stdin, --journal-dir, --execution-id, --approval, -v/-vv/-vvv, --help, --version",
	)
	if len(flags) == 0 && len(arguments) == 0 {
		lines = append(lines, "Workflow-specific flags and positional values are not included for this command.")
	}
	return lines
}

func generatedCLIFlagHelpLines(raw []generatedCLIFlag) []string {
	flags := append([]generatedCLIFlag(nil), raw...)
	sort.Slice(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })
	lines := make([]string, 0, len(flags))
	for _, flag := range flags {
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
	return lines
}

func generatedCLIArgumentHelpLines(raw []generatedCLIArgument) []string {
	arguments := append([]generatedCLIArgument(nil), raw...)
	sort.Slice(arguments, func(i, j int) bool { return arguments[i].Index < arguments[j].Index })
	lines := make([]string, 0, len(arguments))
	for _, argument := range arguments {
		label := fmt.Sprintf("arg%d", argument.Index)
		if argument.Name != "" {
			label = argument.Name + generatedHelpTypeHint(argument.Type)
		}
		if argument.Required {
			label += " (required)"
		}
		if argument.Default != "" {
			label += " (default: " + argument.Default + ")"
		}
		if argument.Usage != "" {
			lines = append(lines, fmt.Sprintf("  %-36s %s", label, argument.Usage))
		} else {
			lines = append(lines, "  "+label)
		}
	}
	return lines
}

func isGeneratedCLISliceType(raw string) bool {
	typeName := strings.TrimSpace(raw)
	for strings.HasPrefix(typeName, "*") {
		typeName = strings.TrimSpace(typeName[1:])
	}
	return strings.HasPrefix(typeName, "[]")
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
	case "", "string", "secret":
		return " <string>"
	case "bool":
		return ""
	case "duration", "time.Duration":
		return " <duration>"
	case "int", "int8", "int16", "int32", "int64":
		return " <int>"
	case "uint", "uint8", "uint16", "uint32", "uint64":
		return " <uint>"
	case "float32", "float64":
		return " <float>"
	default:
		return " <json>"
	}
}
