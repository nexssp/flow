// Package nodes_dispatch provides the `dispatch.run` action, which tries
// explicitly listed actions in order and returns the first successful result.
//
// Typical use:
//
//	@require nodes_dispatch
//	dispatch.run(members: [fail, noop], payload: { value: "x" })
package nodes_dispatch

import (
	"embed"

	compiler "github.com/nexssp/flow/compiler"
)

const ID = "nodes_dispatch"

//go:embed nflows
var fixturesFS embed.FS

func Bundle(_ map[string]string) compiler.Bundle {
	runtimeBundle := RuntimeBundle(nil)
	return compiler.Bundle{
		ID:         runtimeBundle.ID,
		Libraries:  runtimeBundle.Libraries,
		ArgSchemas: runtimeBundle.ArgSchemas,
		Fixtures:   fixturesFS,
	}
}
