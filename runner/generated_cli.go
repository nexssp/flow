package runner

import (
	"context"

	"github.com/nexssp/kernel/xctx"

	"github.com/nexssp/flow/compiler"
)

// GeneratedCLIValues carries argv values bound for a precompiled program.
type GeneratedCLIValues struct {
	Flags          map[string]string
	Arguments      []string
	Command        string
	ConfigDefaults map[string]string
}

// GeneratedCLIBinder is implemented by the parser-free CLI binder linked into
// generated executables that declare @flag, @arg, or :cli metadata.
type GeneratedCLIBinder interface {
	LookupFlag(alias string) (canonical string, isBool, ok bool)
	BindFlag(alias, value string) error
	BindArgument(value string) error
	DeclaresCommand(command string) bool
	Finish() (GeneratedCLIValues, error)
}

var generatedCLIValuesKey = xctx.NewKey[GeneratedCLIValues]("flow.runner.generated-cli")

// WithGeneratedCLIValues attaches static CLI binding results to a run context.
func WithGeneratedCLIValues(ctx context.Context, values GeneratedCLIValues) context.Context {
	return generatedCLIValuesKey.With(ctx, values)
}

// GeneratedCLIFlag returns a bound flag value or fallback when the flag is
// absent or empty. It never parses Flow source.
func GeneratedCLIFlag(ctx context.Context, name, fallback string) string {
	values, ok := generatedCLIValuesKey.From(ctx)
	if !ok {
		return fallback
	}
	value := values.Flags[name]
	if value == "" {
		return fallback
	}
	return value
}

// GeneratedCLIConfigValue returns an explicitly bound @config override,
// including an empty string, or the declared default when the flag was absent.
func GeneratedCLIConfigValue(ctx context.Context, name, fallback string) string {
	values, ok := generatedCLIValuesKey.From(ctx)
	if !ok {
		return fallback
	}
	value, exists := values.Flags[name]
	if !exists {
		return fallback
	}
	return value
}

// GeneratedCLIArgument returns the 1-based bound positional argument or the
// supplied fallback when it is absent or empty.
func GeneratedCLIArgument(ctx context.Context, index int, fallback string) string {
	values, ok := generatedCLIValuesKey.From(ctx)
	if !ok || index < 1 || index > len(values.Arguments) {
		return fallback
	}
	value := values.Arguments[index-1]
	if value == "" {
		return fallback
	}
	return value
}

// GeneratedCLIHasFlag reports whether argv explicitly supplied a flag.
func GeneratedCLIHasFlag(ctx context.Context, name string) bool {
	values, ok := generatedCLIValuesKey.From(ctx)
	if !ok {
		return false
	}
	_, exists := values.Flags[name]
	return exists
}

// MergeGeneratedCLIEnvironment installs runtime-resolved @config CLI values
// into an expression environment using the placeholders emitted at build time.
func MergeGeneratedCLIEnvironment(ctx context.Context, environment map[string]any) map[string]any {
	values, ok := generatedCLIValuesKey.From(ctx)
	if !ok || len(values.ConfigDefaults) == 0 {
		return environment
	}
	for key, fallback := range values.ConfigDefaults {
		environment[compiler.GeneratedConfigCLIIdentifier(key)] = GeneratedCLIConfigValue(ctx, key, fallback)
	}
	return environment
}
