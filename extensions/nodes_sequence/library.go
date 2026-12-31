// Package nodes_sequence provides bounded sequence-generation actions.
//
// Typical use:
//
//	sequence.range(start: 7, count: 4)
package nodes_sequence

import (
	"embed"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

const ID = "nodes_sequence"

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

func Library() action.Library {
	return action.Library{
		Name:    ID,
		Actions: []action.AnyAction{RangeAction},
	}
}
