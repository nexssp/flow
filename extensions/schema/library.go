// Package schema provides the `@schema NAME { Field Type `json:"..."
// default:"..." validate:"..."` ... }` directive. The declaration lands in
// meta["schemas"] and materializes the `<Name>.validate` action used for
// explicit inline validation. Typed `@pipeline` signatures declare request and
// response contracts; request schemas receive defaults before validation, while
// response schemas are validated without defaults.
//
// Typical use:
//
//	@schema TestUser {
//	  Name! string `json:"name" default:"guest"`
//	}
//	@pipeline greet(request: TestUser)
//	  runtime.noop
//	@end
//
// ApplyDefaults returns a new effective payload map, and schema validation
// passes that map to the pipeline's first action.
// NormalizeObject exposes encoding/json-compatible object normalization for Go
// values. Response boundaries validate this normalized view but return the
// original result, preserving typed values for callers and later composition.
package schema

import (
	"context"
	"embed"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"

	compiler "github.com/nexssp/flow/compiler"
)

const (
	ID              = "schema"
	DeclarationKind = "schema"
)

//go:embed nflows
var fixturesFS embed.FS

func init() {
	compiler.Register(ID, Bundle)
}

// rootInputKey carries the value the pipeline received at its outermost
// boundary. schema.validate reads it when the caller did not supply an
// explicit payload, so validation runs against what the pipeline
// actually saw rather than against an empty map.
var rootInputKey = xctx.NewKey[any]("flow.schema.root_input")

func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{
		ID:                        ID,
		PrecompiledBareActionSafe: true,
		Libraries:                 []action.Library{Library()},
		ArgSchemas:                compiler.DeriveArgSchemas(ValidateAction),
		Directives:                []compiler.Directive{Directive, EnumDirective},
		InheritScope:              inheritVisibleSchemas,
		DeclarationResolvers: map[string]compiler.DeclarationResolver{
			DeclarationKind: func(meta map[string]any, name string) bool {
				_, exists := ByName(meta, name)
				return exists
			},
		},
		Materialize: materialize,
		WrapPipeline: func(meta map[string]any, inner action.AnyAction) (action.AnyAction, error) {
			schemas := VisibleSchemasFromMeta(meta)
			schemaMap := make(map[string]Schema, len(schemas))
			for _, schema := range schemas {
				schemaMap[schema.Name] = schema
			}
			return action.New("schema.wrap", func(ctx context.Context, req any) (any, error) {
				execCtx := WithContextSchemaMap(ctx, schemaMap)
				execCtx = rootInputKey.With(execCtx, req)
				return action.InvokeAny(execCtx, inner, req)
			}).Build(), nil
		},
		Fixtures: fixturesFS,
	}
}

func Library() action.Library {
	return action.Library{
		Name: ID,
		Actions: []action.AnyAction{
			ValidateAction,
		},
	}
}
