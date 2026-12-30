// Package nodes_distribute provides distribute.map (bounded-concurrency
// fan-out over a slice) and distribute.reduce (fold the map output into
// a single value).
//
// Typical use:
//
//	@require nodes_distribute
//	{ action: "log.info", items: [1, 2, 3], concurrency: 4 } -> distribute.map
//	{ strategy: "all_pass", items: .results } -> distribute.reduce
package nodes_distribute

import (
	"embed"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

const ID = "nodes_distribute"

//go:embed nflows
var fixturesFS embed.FS

func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{
		ID:        ID,
		Libraries: []action.Library{Library()},
		ArgSchemas: map[string][]compiler.ArgFieldSpec{
			"distribute.map": {
				{Name: "action", Kind: compiler.ArgCapabilityRef},
				{Name: "concurrency", Kind: compiler.ArgInt},
				{Name: "rate_limit", Kind: compiler.ArgInt},
				{Name: "timeout_ms", Kind: compiler.ArgInt},
				{Name: "retries", Kind: compiler.ArgInt},
				{Name: "fail_fast", Kind: compiler.ArgBool},
			},
			"distribute.reduce": {
				{Name: "strategy", Kind: compiler.ArgString},
			},
		},
		Fixtures: fixturesFS,
	}
}

func Library() action.Library {
	return action.Library{
		Name: ID,
		Actions: []action.AnyAction{
			DistributeMap,
			DistributeReduce,
		},
	}
}

// Item is one entry in a distribute.map result. Exactly one of Result
// or Error is populated per item.
type Item struct {
	OK     bool   `json:"ok"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}
