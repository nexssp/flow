package compiler

import (
	"context"
	"fmt"
	"strings"

	"github.com/nexssp/kernel/xctx"
)

// Type modes control compile-time type strictness. The default mode preserves
// Flow's compatibility behavior: unknown and dynamic values are left to runtime
// coercion where they cannot be proven wrong statically.
const (
	TypeModeDefault = "default"
	TypeModeStrict  = "strict"
)

// strictTypesKey marks a compilation context for strict compile-time types.
// It is deliberately separate from the runtime request-validation strict flag
// in strict.go.
var strictTypesKey = xctx.NewKey[bool]("flow.types.strict")

// WithStrictTypesContext marks ctx as strict for compile-time type analysis.
func WithStrictTypesContext(ctx context.Context) context.Context {
	return strictTypesKey.With(ctx, true)
}

// StrictTypesFromContext reports whether strict compile-time type analysis is
// active. It is safe with a nil context.
func StrictTypesFromContext(ctx context.Context) bool {
	strict, _ := strictTypesKey.From(ctx)
	return strict
}

func parseTypeMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", TypeModeDefault, "lenient":
		return TypeModeDefault, nil
	case TypeModeStrict:
		return TypeModeStrict, nil
	default:
		return "", fmt.Errorf("unknown type mode %q (want strict or default)", mode)
	}
}

// WithTypeMode selects compile-time type analysis strictness. The accepted
// values are "default" (also "lenient" or empty) and "strict".
func WithTypeMode(mode string) CompileOption {
	return func(c *compileConfig) {
		parsed, err := parseTypeMode(mode)
		if err != nil {
			c.typeModeErr = err
			return
		}
		c.typeMode = parsed
	}
}

// WithTypesMode is an alias for WithTypeMode.
func WithTypesMode(mode string) CompileOption {
	return WithTypeMode(mode)
}

// WithTypeStrict enables strict compile-time type analysis.
func WithTypeStrict() CompileOption {
	return WithTypeMode(TypeModeStrict)
}

// WithStrictTypes is an alias for WithTypeStrict.
func WithStrictTypes() CompileOption {
	return WithTypeStrict()
}
