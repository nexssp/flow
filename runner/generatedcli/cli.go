// Package generatedcli binds argv for precompiled Flow executables against the
// static command, flag, and positional definitions emitted into main.go.
//
// It mirrors transport/tcli's argv rules (short and long flags, separated and
// equals values, boolean switches, repeated flags, negative numbers, and the
// "--" terminator) without importing Flow's parser, compiler, or reflection
// binding machinery.
package generatedcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nexssp/flow/runner"
)

// Flag is one statically declared command-line flag. Name is the canonical
// Flow or request payload name (the suffix of @flag.Name, a @config key, or a
// schema field's JSON name). Aliases are accepted with either one or two
// leading dashes.
type Flag struct {
	Name         string
	Aliases      []string
	Type         string
	Usage        string
	Default      string
	Required     bool
	Config       bool
	RequestField bool
	Enum         []string
}

// Command is one statically declared CLI command, usually derived from a
// @pipeline :cli="command|alias:description" annotation. Flags and Arguments
// are scoped to this command; Definition.Flags carries flags shared by every
// command (for example @config declarations).
type Command struct {
	Name        string
	Aliases     []string
	Description string
	Default     bool
	HasSchema   bool
	Flags       []Flag
	Arguments   []Argument
}

// Argument describes one positional @arg.N reference or one request-schema
// field exposed with cli:"positional". Name is empty for @arg.N references and
// carries the request payload name for schema positionals.
type Argument struct {
	Index        int
	Name         string
	Type         string
	Usage        string
	Required     bool
	Default      string
	RequestField bool
	Enum         []string
}

// Definition is the complete static CLI surface baked into a generated
// executable.
type Definition struct {
	Flags     []Flag
	Commands  []Command
	Arguments []Argument
}

type flagSet struct {
	flags         []Flag
	aliasToIndex  map[string]int
	aliases       [][]string
	values        [][]string
	present       []bool
	providedNames []string
}

type positionalSet struct {
	arguments   []Argument
	positionals []string
}

type pendingDefaultFlag struct {
	alias string
	value string
}

// Binder implements runner.GeneratedCLIBinder for one Definition.
type Binder struct {
	definition          Definition
	global              flagSet
	root                positionalSet
	commands            []positionalSet
	commandFlags        []flagSet
	commandNames        map[string]int
	selected            int
	defaultCommand      int
	explicit            bool
	unknownToken        string
	pendingDefaultFlags []pendingDefaultFlag
}

// New validates a static CLI definition and returns its argv binder.
func New(definition Definition) (*Binder, error) {
	binder := &Binder{
		definition:     definition,
		commandNames:   make(map[string]int),
		selected:       -1,
		defaultCommand: -1,
	}
	globalNames := make(map[string]string)
	global, err := newFlagSet(definition.Flags, globalNames)
	if err != nil {
		return nil, err
	}
	binder.global = global
	if len(definition.Commands) == 0 {
		arguments, err := validateArguments(definition.Arguments)
		if err != nil {
			return nil, err
		}
		binder.root.arguments = arguments
		return binder, nil
	}
	binder.commands = make([]positionalSet, len(definition.Commands))
	defaults := 0
	for commandIndex, command := range definition.Commands {
		if command.Default {
			defaults++
			if defaults > 1 {
				return nil, errors.New("CLI declares more than one default command")
			}
			binder.selected = commandIndex
			binder.defaultCommand = commandIndex
		} else if strings.TrimSpace(command.Name) == "" {
			return nil, fmt.Errorf("CLI command %d has an empty name", commandIndex)
		}
		for _, alias := range normalizeAliases(command.Name, command.Aliases) {
			if previous, exists := binder.commandNames[alias]; exists && previous != commandIndex {
				return nil, fmt.Errorf(
					"CLI command aliases conflict: %q is assigned to both %q and %q",
					alias, definition.Commands[previous].Name, command.Name,
				)
			}
			binder.commandNames[alias] = commandIndex
		}
		conflicts := make(map[string]string, len(globalNames)+1)
		maps.Copy(conflicts, globalNames)
		flags, err := newFlagSet(command.Flags, conflicts)
		if err != nil {
			return nil, fmt.Errorf("CLI command %q: %w", command.Name, err)
		}
		arguments, err := validateArguments(command.Arguments)
		if err != nil {
			return nil, fmt.Errorf("CLI command %q: %w", command.Name, err)
		}
		binder.commands[commandIndex] = positionalSet{arguments: arguments}
		binder.commandFlags = append(binder.commandFlags, flags)
	}
	return binder, nil
}

func validateArguments(raw []Argument) ([]Argument, error) {
	seen := make(map[int]struct{}, len(raw))
	for _, argument := range raw {
		if argument.Index < 1 {
			return nil, fmt.Errorf("CLI positional definition has invalid index %d (expected 1 or greater)", argument.Index)
		}
		if _, exists := seen[argument.Index]; exists {
			return nil, fmt.Errorf("CLI positional definition repeats index %d", argument.Index)
		}
		seen[argument.Index] = struct{}{}
	}
	ordered := append([]Argument(nil), raw...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Index < ordered[j].Index })
	return ordered, nil
}

func newFlagSet(flags []Flag, inherited map[string]string) (flagSet, error) {
	set := flagSet{
		flags:        append([]Flag(nil), flags...),
		aliasToIndex: make(map[string]int),
		aliases:      make([][]string, len(flags)),
		values:       make([][]string, len(flags)),
		present:      make([]bool, len(flags)),
	}
	owners := make(map[string]string, len(inherited)+len(flags))
	maps.Copy(owners, inherited)
	for index, flag := range flags {
		name := normalizeAlias(flag.Name)
		if name == "" {
			return flagSet{}, fmt.Errorf("CLI flag definition %d has no name", index)
		}
		aliases := normalizeAliases(flag.Name, flag.Aliases)
		if len(aliases) == 0 {
			aliases = []string{name}
		}
		for _, alias := range aliases {
			if previous, exists := owners[alias]; exists {
				if previous == flag.Name {
					continue
				}
				return flagSet{}, fmt.Errorf(
					"CLI flag aliases conflict: -%s is assigned to both %q and %q",
					alias, previous, flag.Name,
				)
			}
			owners[alias] = flag.Name
			set.aliasToIndex[alias] = index
		}
		set.aliases[index] = aliases
	}
	return set, nil
}

// LookupFlag reports whether alias names a declared flag and whether that flag
// is a boolean switch. It implements runner.GeneratedCLIBinder.
func (b *Binder) LookupFlag(alias string) (canonical string, isBool, ok bool) {
	set, index, ok := b.resolveFlag(alias)
	if !ok {
		return "", false, false
	}
	flag := set.flags[index]
	return flag.Name, isFlagType(flag.Type, "bool"), true
}

// BindFlag records one supplied flag value in argv order. It implements
// runner.GeneratedCLIBinder.
func (b *Binder) BindFlag(alias, value string) error {
	set, index, exists := b.resolveFlag(alias)
	if !exists {
		return fmt.Errorf("unknown flag: -%s", normalizeAlias(alias))
	}
	set.values[index] = append(set.values[index], value)
	set.present[index] = true
	normalized := normalizeAlias(alias)
	if !slices.Contains(set.providedNames, normalized) {
		set.providedNames = append(set.providedNames, normalized)
	}
	if !b.explicit && b.selected == b.defaultCommand && b.selected >= 0 &&
		set == &b.commandFlags[b.selected] {
		b.pendingDefaultFlags = append(b.pendingDefaultFlags, pendingDefaultFlag{alias: alias, value: value})
	}
	return nil
}

// BindArgument records one positional argv token. It implements
// runner.GeneratedCLIBinder. The first positional matching a declared command
// selects that command; later tokens are command arguments.
func (b *Binder) BindArgument(value string) error {
	if len(b.definition.Commands) == 0 {
		b.root.positionals = append(b.root.positionals, value)
		return nil
	}
	if !b.explicit {
		canSelect := b.selected != b.defaultCommand || b.selected < 0 ||
			len(b.commands[b.selected].positionals) == 0
		if index, exists := b.commandNames[normalizeAlias(value)]; exists && canSelect {
			return b.selectExplicitCommand(index)
		}
	}
	if b.selected < 0 {
		if b.unknownToken == "" {
			b.unknownToken = value
		}
		return nil
	}
	b.commands[b.selected].positionals = append(b.commands[b.selected].positionals, value)
	return nil
}

func (b *Binder) selectExplicitCommand(index int) error {
	if b.selected == b.defaultCommand && b.selected >= 0 && index != b.selected && len(b.pendingDefaultFlags) != 0 {
		target := &b.commandFlags[index]
		for _, pending := range b.pendingDefaultFlags {
			if _, exists := target.aliasToIndex[normalizeAlias(pending.alias)]; !exists {
				return fmt.Errorf(
					"flag -%s is scoped to the default command and is not declared by command %q",
					normalizeAlias(pending.alias), b.definition.Commands[index].Name,
				)
			}
		}
		for _, pending := range b.pendingDefaultFlags {
			normalized := normalizeAlias(pending.alias)
			flagIndex := target.aliasToIndex[normalized]
			target.values[flagIndex] = append(target.values[flagIndex], pending.value)
			target.present[flagIndex] = true
			if !slices.Contains(target.providedNames, normalized) {
				target.providedNames = append(target.providedNames, normalized)
			}
		}
	}
	b.pendingDefaultFlags = nil
	b.selected = index
	b.explicit = true
	return nil
}

// DeclaresCommand reports whether command is a statically declared command
// name or alias. It implements runner.GeneratedCLIBinder.
func (b *Binder) DeclaresCommand(command string) bool {
	_, exists := b.commandNames[normalizeAlias(command)]
	return exists
}

// ActiveCommand returns the explicitly selected canonical command name. It is
// used by the generated main only to render per-command help without running
// required-input validation.
func (b *Binder) ActiveCommand() (string, bool) {
	if !b.explicit || b.selected < 0 || b.selected >= len(b.definition.Commands) {
		return "", false
	}
	return b.definition.Commands[b.selected].Name, true
}

// AcceptsPositional reports whether value must be bound as the next positional
// argument of the active command rather than treated as a JSON payload. The
// generated run-option parser consults it so a positional message beginning
// with "{" is not swallowed after a command that declares positionals.
func (b *Binder) AcceptsPositional(_ string) bool {
	if len(b.definition.Commands) == 0 || b.selected < 0 || b.selected >= len(b.commands) {
		return false
	}
	if !b.explicit {
		// A JSON-looking token before any explicit command is a payload, not
		// a positional of the implicit default command. This keeps a later
		// command token selectable. Use "--" to force such a token into a
		// default command's positional argument.
		return false
	}
	set := &b.commands[b.selected]
	if len(set.arguments) == 0 {
		return false
	}
	if len(set.positionals) >= len(set.arguments) {
		last := set.arguments[len(set.arguments)-1]
		return isSliceType(last.Type)
	}
	return true
}

// Finish validates required inputs and produces the values available to the
// generated program. It implements runner.GeneratedCLIBinder.
func (b *Binder) Finish() (runner.GeneratedCLIValues, error) {
	result := runner.GeneratedCLIValues{
		Flags:          make(map[string]string, len(b.global.flags)),
		ConfigDefaults: make(map[string]string),
	}
	for index, flag := range b.global.flags {
		if flag.Config {
			result.ConfigDefaults[flag.Name] = flag.Default
		}
		if b.global.present[index] {
			value, err := bindFlagValues(flag, b.global.values[index])
			if err != nil {
				return runner.GeneratedCLIValues{}, fmt.Errorf("invalid value for flag %q: %w", flag.Name, err)
			}
			result.Flags[flag.Name] = value
		}
	}
	if err := checkRequiredFlags(b.global); err != nil {
		return runner.GeneratedCLIValues{}, err
	}

	if len(b.definition.Commands) == 0 {
		positionals, err := bindPositionals(b.root)
		if err != nil {
			return runner.GeneratedCLIValues{}, err
		}
		result.Arguments = positionals
		return result, nil
	}

	if b.selected < 0 {
		if b.unknownToken != "" {
			return runner.GeneratedCLIValues{}, fmt.Errorf("unknown command %q", b.unknownToken)
		}
		return runner.GeneratedCLIValues{}, errors.New("command required")
	}
	command := b.definition.Commands[b.selected]
	flags := b.commandFlags[b.selected]
	result.Command = command.Name
	if err := bindCommandFlags(&flags, &result); err != nil {
		return runner.GeneratedCLIValues{}, err
	}
	if err := checkRequiredFlags(flags); err != nil {
		return runner.GeneratedCLIValues{}, err
	}
	positionals := b.commands[b.selected].positionals
	result.Arguments = append([]string(nil), positionals...)
	if err := bindCommandPositionals(&b.commands[b.selected], &result); err != nil {
		return runner.GeneratedCLIValues{}, err
	}
	return result, nil
}

func (b *Binder) resolveFlag(alias string) (*flagSet, int, bool) {
	normalized := normalizeAlias(alias)
	if index, exists := b.global.aliasToIndex[normalized]; exists {
		return &b.global, index, true
	}
	if len(b.definition.Commands) == 0 || b.selected < 0 || b.selected >= len(b.commandFlags) {
		return nil, 0, false
	}
	set := &b.commandFlags[b.selected]
	index, exists := set.aliasToIndex[normalized]
	return set, index, exists
}

func bindCommandFlags(set *flagSet, result *runner.GeneratedCLIValues) error {
	for index, flag := range set.flags {
		if flag.Config {
			if _, exists := result.ConfigDefaults[flag.Name]; !exists {
				result.ConfigDefaults[flag.Name] = flag.Default
			}
		}
		if !set.present[index] {
			continue
		}
		value, err := bindFlagValues(flag, set.values[index])
		if err != nil {
			return fmt.Errorf("invalid value for flag %q: %w", flag.Name, err)
		}
		result.Flags[flag.Name] = value
		if flag.RequestField {
			typed, parseErr := parseRequestValues(flag.Type, set.values[index])
			if parseErr != nil {
				return fmt.Errorf("invalid value for flag %q: %w", flag.Name, parseErr)
			}
			ensureRequest(result)[flag.Name] = typed
		}
	}
	return nil
}

func checkRequiredFlags(set flagSet) error {
	for index, flag := range set.flags {
		if !flag.Required || set.present[index] || flag.RequestField {
			continue
		}
		return fmt.Errorf(
			"missing required @flag.%s (provided: %s)\n  hint: pass --%s=VALUE on the command line",
			flag.Name, availableFlagNames(set.providedNames), flag.Name,
		)
	}
	return nil
}

func bindPositionals(set positionalSet) ([]string, error) {
	positionals := set.positionals
	maxArgument := 0
	requiredArguments := make(map[int]bool)
	for _, argument := range set.arguments {
		if argument.Index > maxArgument {
			maxArgument = argument.Index
		}
		if argument.Required {
			requiredArguments[argument.Index] = true
		}
	}
	if len(positionals) > 0 && maxArgument == 0 {
		return nil, fmt.Errorf("unexpected positional argument %s", quoteArgument(positionals[0]))
	}
	if maxArgument > 0 && len(positionals) > maxArgument {
		return nil, fmt.Errorf("unexpected positional argument %s", quoteArgument(positionals[maxArgument]))
	}
	for index := 1; index <= maxArgument; index++ {
		if requiredArguments[index] && len(positionals) < index {
			return nil, fmt.Errorf(
				"missing required positional argument %d (received %d)\n  hint: pass argument %d on the command line",
				index, len(positionals), index,
			)
		}
	}
	return append([]string(nil), positionals...), nil
}

func bindCommandPositionals(set *positionalSet, result *runner.GeneratedCLIValues) error {
	positionals := set.positionals
	cursor := 0
	for _, argument := range set.arguments {
		isSlice := isSliceType(argument.Type)
		var rawValues []string
		if isSlice {
			rawValues = append(rawValues, positionals[cursor:]...)
			cursor = len(positionals)
		} else if cursor < len(positionals) {
			rawValues = []string{positionals[cursor]}
			cursor++
		}
		if len(rawValues) == 0 {
			if argument.Required && !argument.RequestField {
				return fmt.Errorf(
					"missing required positional argument %d (received %d)\n  hint: pass argument %d on the command line",
					argument.Index, len(positionals), argument.Index,
				)
			}
			continue
		}
		if argument.RequestField && argument.Name != "" {
			typed, err := parseRequestValues(argument.Type, rawValues)
			if err != nil {
				return fmt.Errorf("invalid value for positional argument %q: %w", argument.Name, err)
			}
			ensureRequest(result)[argument.Name] = typed
		}
	}
	if cursor < len(positionals) {
		return fmt.Errorf("unexpected positional argument %s", quoteArgument(positionals[cursor]))
	}
	return nil
}

func ensureRequest(result *runner.GeneratedCLIValues) map[string]any {
	if result.Request == nil {
		result.Request = make(map[string]any)
	}
	return result.Request
}

func parseRequestValues(rawType string, rawValues []string) (any, error) {
	typeName := strings.TrimSpace(rawType)
	isSlice := false
	for strings.HasPrefix(typeName, "*") {
		typeName = strings.TrimSpace(typeName[1:])
	}
	if strings.HasPrefix(typeName, "[]") {
		isSlice = true
		typeName = strings.TrimSpace(typeName[2:])
		for strings.HasPrefix(typeName, "*") {
			typeName = strings.TrimSpace(typeName[1:])
		}
	}
	if isSlice {
		var elements []string
		for _, raw := range rawValues {
			for part := range strings.SplitSeq(raw, ",") {
				if part = strings.TrimSpace(part); part != "" {
					elements = append(elements, part)
				}
			}
		}
		if typeName == "" || typeName == "string" || typeName == "secret" {
			return elements, nil
		}
		out := make([]any, 0, len(elements))
		for _, element := range elements {
			parsed, err := parseRequestScalar(typeName, element)
			if err != nil {
				return nil, err
			}
			out = append(out, parsed)
		}
		return out, nil
	}
	if len(rawValues) == 0 {
		return nil, errors.New("no value provided")
	}
	return parseRequestScalar(typeName, rawValues[len(rawValues)-1])
}

func parseRequestScalar(typeName, raw string) (any, error) {
	switch typeName {
	case "", "string", "secret":
		return raw, nil
	case "duration", "time.Duration":
		return time.ParseDuration(raw)
	case "bool":
		return strconv.ParseBool(raw)
	case "int", "int8", "int16", "int32", "int64":
		return strconv.ParseInt(raw, 10, integerBits(typeName))
	case "uint", "uint8", "uint16", "uint32", "uint64":
		return strconv.ParseUint(raw, 10, integerBits(typeName))
	case "float32", "float64":
		bits := 64
		if typeName == "float32" {
			bits = 32
		}
		return strconv.ParseFloat(raw, bits)
	default:
		var decoded any
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			return nil, errors.New("invalid JSON value")
		}
		return decoded, nil
	}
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
	case "", "string", "secret":
		return nil
	case "duration", "time.Duration":
		_, err := time.ParseDuration(value)
		return err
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
