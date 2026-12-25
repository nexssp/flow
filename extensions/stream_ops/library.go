// Package stream_ops exposes kernel stream operations to Flow DSL.
//
// Typical use:
//
//	fs.walk -> stream.batch(size: 100) -> process
package stream_ops

import (
	"embed"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

const ID = "stream_ops"

//go:embed nflows
var fixturesFS embed.FS

func Bundle(_ map[string]string) compiler.Bundle {
	runtimeBundle := RuntimeBundle(nil)
	return compiler.Bundle{
		ID:        runtimeBundle.ID,
		Libraries: runtimeBundle.Libraries,
		Fixtures:  fixturesFS,
	}
}

// RuntimeBundle exposes the complete stream operator library without Flow
// fixtures or compile-time registration metadata.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	return compiler.RuntimeBundle{
		ID:        ID,
		Libraries: []action.Library{Library()},
	}
}

func Library() action.Library {
	return action.Library{
		Name:      ID,
		Operators: Operators(),
	}
}
