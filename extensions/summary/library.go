// Package summary exposes compiler-backed structural summaries of NFlow source.
package summary

import (
	"embed"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

const ID = "summary"

//go:embed nflows
var fixturesFS embed.FS

func init() {
	compiler.Register(ID, Bundle)
}

func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{
		ID:         ID,
		Libraries:  []action.Library{Library()},
		ArgSchemas: compiler.DeriveArgSchemas(SummarizeAction),
		Fixtures:   fixturesFS,
	}
}

func Library() action.Library {
	return action.Library{
		Name: ID,
		Actions: []action.AnyAction{
			SummarizeAction,
		},
	}
}
