// Package on_error provides the `@on_error { when ... -> target; else
// -> target }` block. On a runtime error, WrapPipeline wraps the
// compiled program with a CatchAny handler that evaluates each rule's
// condition against the error and routes to the matching target.
//
// Typical use:
//
//	@on_error {
//	  when error.kind == "Timeout" -> cov.recoverable
//	  when error.kind == "NotFound" -> log.info
//	  else -> error.info
//	}
package on_error

import (
	"embed"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
	onerruntime "github.com/nexssp/flow/extensions/on_error/runtime"
)

const ID = "on_error"

//go:embed nflows
var fixturesFS embed.FS

func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{
		ID:                        ID,
		PrecompiledBareActionSafe: true,
		Libraries:                 []action.Library{Library()},
		Directives:                []compiler.Directive{Directive},
		Primaries:                 []compiler.PrimaryExtension{errorGuardPrimary{}},
		WrapPipeline:              wrapFromMeta,
		Fixtures:                  fixturesFS,
	}
}

// RuntimeBundle exposes only recovery actions and the shared static-target
// wrapper; it contains no directive or parser contribution.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	return compiler.RuntimeBundle{
		ID:               ID,
		Libraries:        []action.Library{onerruntime.Library()},
		PipelineWrappers: []compiler.PipelineWrapFunc{onerruntime.GeneratedPipelineWrapper},
	}
}

// Library returns the extension's directives and the error.info action
// as a kernel library.
func Library() action.Library {
	return action.Library{
		Name: ID,
		Actions: []action.AnyAction{
			Directive.Action(),
			ErrorInfoAction,
			ErrorReraiseAction,
			ErrorPassthroughAction,
		},
	}
}
