// Package schema provides the `@schema NAME { Field Type `json:"..."
// default:"..." validate:"..."` ... }` directive. The declaration lands in
// meta["schemas"]. Pipeline headers can use `:schema=NAME` for one shared
// request/response contract, or `:request-schema=NAME` (`:in-schema=NAME`) and
// `:response-schema=NAME` (`:out-schema=NAME`) for separate boundaries. Prefixing
// a selected name with `!` rejects
// undeclared fields at that boundary. Requests receive defaults before
// validation; response schemas are validated without defaults and must not
// declare any `default` tags. Such declarations fail before execution. Extra
// fields remain allowed unless the corresponding boundary is strict.
// All boundaries also accept `=[]Type`, including shared `:schema` shorthand,
// validating array shape and each item against a declared schema or supported
// scalar type. Request object items receive defaults; response items do not.
//
// Typical use:
//
//	@schema TestUser {
//	  Name! string `json:"name" default:"guest"`
//	}
//	@pipeline greet
//	  :schema=TestUser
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
		Directives:                []compiler.Directive{Directive, EnumDirective},
		Modifiers:                 []compiler.Modifier{SchemaModifier, RequestSchemaModifier, ResponseSchemaModifier, InSchemaModifier, OutSchemaModifier},
		OnPreprocess:              wireSchemaAdvisor,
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

const (
	SchemaModifierName         = "schema"
	RequestSchemaModifierName  = "request-schema"
	ResponseSchemaModifierName = "response-schema"
	InSchemaModifierName       = "in-schema"
	OutSchemaModifierName      = "out-schema"
)

// SchemaModifier attaches schema metadata to an atom. Pipeline headers use
// schema selections at the request and response boundaries.
var SchemaModifier = compiler.String(SchemaModifierName,
	func(b *action.Builder[any, any], name string) *action.Builder[any, any] {
		return b.Tag("schema:" + name)
	})

var RequestSchemaModifier = compiler.String(RequestSchemaModifierName,
	func(b *action.Builder[any, any], name string) *action.Builder[any, any] {
		return b.Tag("request-schema:" + name)
	})

var ResponseSchemaModifier = compiler.String(ResponseSchemaModifierName,
	func(b *action.Builder[any, any], name string) *action.Builder[any, any] {
		return b.Tag("response-schema:" + name)
	})

var InSchemaModifier = compiler.String(InSchemaModifierName,
	func(b *action.Builder[any, any], name string) *action.Builder[any, any] {
		return b.Tag("request-schema:" + name)
	})

var OutSchemaModifier = compiler.String(OutSchemaModifierName,
	func(b *action.Builder[any, any], name string) *action.Builder[any, any] {
		return b.Tag("response-schema:" + name)
	})
