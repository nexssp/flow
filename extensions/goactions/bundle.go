package goactions

import (
	"embed"

	"github.com/nexssp/flow/compiler"
)

//go:embed nflows
var fixturesFS embed.FS

// Bundle exposes @go declarations and compile-time action placeholders.
func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{
		ID:                        ID,
		Directives:                []compiler.Directive{Directive},
		Materialize:               materialize,
		PrecompiledBareActionSafe: true,
		Fixtures:                  fixturesFS,
	}
}

// RuntimeBundle is the parser-free registration used by generated binaries.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	return compiler.RuntimeBundle{ID: ID}
}
