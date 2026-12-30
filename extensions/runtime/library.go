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
	runtimeBundle := PrecompiledBundle(nil)
	return compiler.Bundle{
		ID:         runtimeBundle.ID,
		Libraries:  runtimeBundle.Libraries,
		ArgSchemas: runtimeBundle.ArgSchemas,
		Fixtures:   fixturesFS,
	}
}

// PrecompiledBundle returns only runtime capabilities and metadata for generated
// executables. Compile-time bundle fields are intentionally absent.
func PrecompiledBundle(_ map[string]string) compiler.RuntimeBundle {
	return compiler.RuntimeBundle{
		ID:        ID,
		Libraries: []action.Library{library()},
		ArgSchemas: map[string][]compiler.ArgFieldSpec{
			"runtime.call": {{Name: "name", Kind: compiler.ArgCapabilityRef, Optional: true}},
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
