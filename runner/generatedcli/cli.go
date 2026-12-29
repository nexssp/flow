// Package generatedcli binds argv for precompiled Flow executables against the
// static command, flag, and positional definitions emitted into main.go.
//
// It mirrors transport/tcli's argv rules (short and long flags, separated and
// equals values, boolean switches, repeated flags, negative numbers, and the
// "--" terminator) without importing Flow's parser, compiler, or reflection
// binding machinery.
package generatedcli

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/nexssp/flow/runner"
)

// Flag is one statically declared command-line flag. Name is the canonical
// Flow reference name (the suffix of @flag.Name or a @config key). Aliases
// are accepted with either one or two leading dashes.
type Flag struct {
	Name     string
	Aliases  []string
	Type     string
	Usage    string
	Default  string
	Required bool
	Config   bool
}

// Command is one statically declared CLI command, usually derived from a
// @pipeline :cli="command|alias:description" annotation.
type Command struct {
	Name        string
	Aliases     []string
	Description string
	Default     bool
}

// Argument describes one positional @arg.N reference.
type Argument struct {
	Index    int
	Required bool
	Default  string
}

// Definition is the complete static CLI surface baked into a generated
// executable.
type Definition struct {
	Flags     []Flag
	Commands  []Command
	Arguments []Argument
}

// Binder implements runner.GeneratedCLIBinder for one Definition.
type Binder struct {
	definition    Definition
	flagByAlias   map[string]int
	flagAliases   [][]string
	values        [][]string
	present       []bool
	positionals   []string
	providedNames []string
}

// New validates a static CLI definition and returns its argv binder.
func New(definition Definition) (*Binder, error) {
	binder := &Binder{
		definition:  definition,
		flagByAlias: make(map[string]int),
		flagAliases: make([][]string, len(definition.Flags)),
		values:      make([][]string, len(definition.Flags)),
		present:     make([]bool, len(definition.Flags)),
	}
	for index, flag := range definition.Flags {
		name := normalizeAlias(flag.Name)
		if name == "" {
			return nil, fmt.Errorf("CLI flag definition %d has no name", index)
		}
		aliases := normalizeAliases(flag.Name, flag.Aliases)
		if len(aliases) == 0 {
			aliases = []string{name}
		}
		for _, alias := range aliases {
			if previous, exists := binder.flagByAlias[alias]; exists && previous != index {
				return nil, fmt.Errorf(
					"CLI flag aliases conflict: -%s is assigned to both %q and %q",
					alias, definition.Flags[previous].Name, flag.Name,
				)
			}
			binder.flagByAlias[alias] = index
		}
		binder.flagAliases[index] = aliases
	}
	commandNames := make(map[string]string)
	for _, command := range definition.Commands {
		for _, name := range normalizeAliases(command.Name, command.Aliases) {
			if previous, exists := commandNames[name]; exists && previous != command.Name {
				return nil, fmt.Errorf(
					"CLI command aliases conflict: %q is assigned to both %q and %q",
					name, previous, command.Name,
				)
			}
			commandNames[name] = command.Name
		}
	}
	seenArguments := make(map[int]struct{}, len(definition.Arguments))
	for _, argument := range definition.Arguments {
		if argument.Index < 1 {
			return nil, fmt.Errorf("CLI positional definition has invalid index %d (expected 1 or greater)", argument.Index)
		}
		if _, exists := seenArguments[argument.Index]; exists {
			return nil, fmt.Errorf("CLI positional definition repeats index %d", argument.Index)
		}
		seenArguments[argument.Index] = struct{}{}
	}
	return binder, nil
}

// LookupFlag reports whether alias names a declared flag and whether that flag
// is a boolean switch. It implements runner.GeneratedCLIBinder.
func (b *Binder) LookupFlag(alias string) (canonical string, isBool, ok bool) {
	index, exists := b.flagByAlias[normalizeAlias(alias)]
	if !exists {
		return "", false, false
	}
	flag := b.definition.Flags[index]
	return flag.Name, isFlagType(flag.Type, "bool"), true
}

// BindFlag records one supplied flag value in argv order. It implements
// runner.GeneratedCLIBinder.
func (b *Binder) BindFlag(alias, value string) error {
	normalized := normalizeAlias(alias)
	index, exists := b.flagByAlias[normalized]
	if !exists {
		return fmt.Errorf("unknown flag: -%s", normalized)
	}
	b.values[index] = append(b.values[index], value)
	b.present[index] = true
	if !slices.Contains(b.providedNames, normalized) {
		b.providedNames = append(b.providedNames, normalized)
	}
	return nil
}

// BindArgument records one positional argv token. It implements
// runner.GeneratedCLIBinder.
func (b *Binder) BindArgument(value string) error {
	b.positionals = append(b.positionals, value)
	return nil
}

// DeclaresCommand reports whether command is a statically declared command
// name or alias. It implements runner.GeneratedCLIBinder.
func (b *Binder) DeclaresCommand(command string) bool {
	command = strings.TrimSpace(command)
	for _, declared := range b.definition.Commands {
		if declared.Name == command || slices.Contains(declared.Aliases, command) {
			return true
		}
	}
	return false
}

// Finish validates required inputs and produces the values available to the
// generated program. It implements runner.GeneratedCLIBinder.
//
//nolint:gocyclo // Validates flags, commands, and positionals in one argv pass.
func (b *Binder) Finish() (runner.GeneratedCLIValues, error) {
	result := runner.GeneratedCLIValues{
		Flags:          make(map[string]string, len(b.definition.Flags)),
		ConfigDefaults: make(map[string]string),
	}
	for index, flag := range b.definition.Flags {
		if flag.Config {
			result.ConfigDefaults[flag.Name] = flag.Default
		}
		if !b.present[index] {
			continue
		}
		value, err := bindFlagValues(flag, b.values[index])
		if err != nil {
			return runner.GeneratedCLIValues{}, fmt.Errorf("invalid value for flag %q: %w", flag.Name, err)
		}
		result.Flags[flag.Name] = value
	}

	for index, flag := range b.definition.Flags {
		if flag.Required && !b.present[index] {
			return runner.GeneratedCLIValues{}, fmt.Errorf(
				"missing required @flag.%s (provided: %s)\n  hint: pass --%s=VALUE on the command line",
				flag.Name, availableFlagNames(b.providedNames), flag.Name,
			)
		}
	}

	positionals := append([]string(nil), b.positionals...)
	if len(b.definition.Commands) != 0 && len(positionals) != 0 {
		matched, consumed := b.matchCommand(positionals[0])
		if consumed {
			result.Command = matched
			positionals = positionals[1:]
		} else if !hasDefaultCommand(b.definition.Commands) {
			return runner.GeneratedCLIValues{}, fmt.Errorf("unknown command %q", positionals[0])
		}
	}

	maxArgument := 0
	requiredArguments := make(map[int]bool)
	for _, argument := range b.definition.Arguments {
		if argument.Index > maxArgument {
			maxArgument = argument.Index
		}
		if argument.Required {
			requiredArguments[argument.Index] = true
		}
	}
	if len(positionals) > 0 && maxArgument == 0 {
		return runner.GeneratedCLIValues{}, fmt.Errorf("unexpected positional argument %s", quoteArgument(positionals[0]))
	}
	if maxArgument > 0 && len(positionals) > maxArgument {
		return runner.GeneratedCLIValues{}, fmt.Errorf("unexpected positional argument %s", quoteArgument(positionals[maxArgument]))
	}
	for index := 1; index <= maxArgument; index++ {
		if requiredArguments[index] && len(positionals) < index {
			return runner.GeneratedCLIValues{}, fmt.Errorf(
				"missing required positional argument %d (received %d)\n  hint: pass argument %d on the command line",
				index, len(positionals), index,
			)
		}
	}
	result.Arguments = positionals
	return result, nil
}

func (b *Binder) matchCommand(value string) (string, bool) {
	for _, command := range b.definition.Commands {
		if command.Name == value || slices.Contains(command.Aliases, value) {
			return command.Name, true
		}
	}
	return "", false
}

func hasDefaultCommand(commands []Command) bool {
	for _, command := range commands {
		if command.Default {
			return true
		}
	}
	return false
}

func normalizeAliases(name string, aliases []string) []string {
	result := make([]string, 0, len(aliases)+1)
	add := func(alias string) {
		alias = normalizeAlias(alias)
		if alias != "" && !slices.Contains(result, alias) {
			result = append(result, alias)
		}
	}
	add(name)
	for _, alias := range aliases {
		add(alias)
	}
	return result
}

func normalizeAlias(alias string) string {
	return strings.TrimLeft(strings.TrimSpace(alias), "-")
}

func isFlagType(raw, expected string) bool {
	typeName := strings.TrimSpace(raw)
	for strings.HasPrefix(typeName, "*") {
		typeName = strings.TrimSpace(typeName[1:])
	}
	return typeName == expected
}

func isSliceType(raw string) bool {
	typeName := strings.TrimSpace(raw)
	for strings.HasPrefix(typeName, "*") {
		typeName = strings.TrimSpace(typeName[1:])
	}
	return strings.HasPrefix(typeName, "[]")
}

func bindFlagValues(flag Flag, rawValues []string) (string, error) {
	if isSliceType(flag.Type) {
		var items []string
		for _, raw := range rawValues {
			for part := range strings.SplitSeq(raw, ",") {
				if part = strings.TrimSpace(part); part != "" {
					items = append(items, part)
				}
			}
		}
		return strings.Join(items, ","), nil
	}
	if len(rawValues) == 0 {
		return "", nil
	}
	value := rawValues[len(rawValues)-1]
	if err := validateScalar(flag.Type, value); err != nil {
		return "", err
	}
	return value, nil
}

func validateScalar(rawType, value string) error {
	typeName := strings.TrimSpace(rawType)
	for strings.HasPrefix(typeName, "*") {
		typeName = strings.TrimSpace(typeName[1:])
	}
	switch typeName {
	case "", "string", "duration", "time.Duration":
		return nil
	case "bool":
		_, err := strconv.ParseBool(value)
		return err
	case "int", "int8", "int16", "int32", "int64":
		_, err := strconv.ParseInt(value, 10, integerBits(typeName))
		return err
	case "uint", "uint8", "uint16", "uint32", "uint64":
		_, err := strconv.ParseUint(value, 10, integerBits(typeName))
		return err
	case "float32", "float64":
		_, err := strconv.ParseFloat(value, 64)
		return err
	default:
		return nil
	}
}

func integerBits(typeName string) int {
	switch typeName {
	case "int8", "uint8":
		return 8
	case "int16", "uint16":
		return 16
	case "int32", "uint32":
		return 32
	default:
		return 64
	}
}

func availableFlagNames(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	return strings.Join(sorted, ", ")
}

func quoteArgument(value string) string {
	return strconv.Quote(value)
}
