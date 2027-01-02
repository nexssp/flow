// Package modifiers_core ships the execution modifiers :timeout=,
// :retry=, :concurrency=, :cache=, :coalesce, :dedup, :idempotent,
// :rate_limit=, :once, and :hedge=. Each calls a Builder method that
// installs middleware; none is metadata-only. (:exclusive/:leader/
// :transactional are consumed by the runner policy advisor, not here.)
//
// Typical use:
//
//	payment.charge:timeout=5s:retry=3:idempotent:rate_limit=100
package modifiers_core

import (
	"embed"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

//go:embed nflows
var fixturesFS embed.FS

const ID = "modifiers_core"

func init() {
	compiler.Register(ID, Bundle)
}

func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{
		ID:        ID,
		Libraries: []action.Library{{Name: ID}},
		Modifiers: Modifiers(),
		Fixtures:  fixturesFS,
	}
}
