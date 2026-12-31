// Package runtime ships the primitive actions every .nflow pipeline
// starts from: runtime.noop, runtime.debug, runtime.fail,
// runtime.pick, runtime.wrap, runtime.with, runtime.env, runtime.uuid,
// runtime.call, runtime.dispatch_by_prefix, json.clean, json.parse, runtime.sleep,
// runtime.flatten, and runtime.is_terminal. This is a native bundle —
// always mounted by native.Bundles().
//
// Typical use:
//
//	{ user_id: 42 } -> pick(field: "user_id") -> wrap(key: "data")
//	fail(kind: "Timeout", message: "upstream") || "fallback"
package runtime

import (
	"embed"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

//go:embed nflows
var fixturesFS embed.FS

const ID = "runtime"

func Bundle(_ map[string]string) compiler.Bundle {
	runtimeBundle := RuntimeBundle(nil)
	return compiler.Bundle{
		ID:         runtimeBundle.ID,
		Libraries:  runtimeBundle.Libraries,
		ArgSchemas: runtimeBundle.ArgSchemas,
		Fixtures:   fixturesFS,
	}
}

// RuntimeBundle returns only runtime capabilities and metadata for generated
// executables. Compile-time bundle fields are intentionally absent.
//
//nolint:revive // RuntimeBundle is the consistent extension runtime constructor name.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	return compiler.RuntimeBundle{
		ID:        ID,
		Libraries: []action.Library{library()},
		ArgSchemas: map[string][]compiler.ArgFieldSpec{
			"runtime.call": {{Name: "name", Kind: compiler.ArgCapabilityRef, Optional: true}},
			"runtime.debug": {
				{Name: "label", Kind: compiler.ArgString},
			},
			"runtime.print": {
				{Name: "label", Kind: compiler.ArgString},
				{Name: "limit", Kind: compiler.ArgInt},
				{Name: "depth", Kind: compiler.ArgInt},
				{Name: "strings", Kind: compiler.ArgInt},
				{Name: "stream", Kind: compiler.ArgString},
			},
			"runtime.fail": {
				{Name: "message", Kind: compiler.ArgString},
				{Name: "kind", Kind: compiler.ArgString},
			},
			"runtime.wrap": {
				{Name: "key", Kind: compiler.ArgString},
			},
			"runtime.pick": {
				{Name: "field", Kind: compiler.ArgString},
			},
			"runtime.env": {
				{Name: "name", Kind: compiler.ArgString},
				{Name: "required", Kind: compiler.ArgBool},
			},
			"runtime.uuid": {
				{Name: "as", Kind: compiler.ArgString},
			},
			"runtime.sleep": {
				{Name: "duration_ms", Kind: compiler.ArgInt},
			},
			"runtime.dispatch_by_prefix": {
				{Name: "prefix", Kind: compiler.ArgString},
				{Name: "key", Kind: compiler.ArgString},
			},
		},
	}
}

// library returns the runtime actions as an action.Library. This is
// the single place that lists every primitive — add a new one here.
func library() action.Library {
	return action.Library{
		Name: ID,
		Actions: []action.AnyAction{
			Debug,
			Print,
			Noop,
			Fail,
			Wrap,
			Pick,
			With,
			Env,
			UUID,
			Call,
			DispatchByPrefix,
			JSONClean,
			JSONParse,
			Sleep,
			Flatten,
			IsTerminal,
		},
	}
}
