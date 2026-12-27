package runner

import (
	"context"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/validation"

	schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"
)

var generatedSchemaRootInputKey = xctx.NewKey[any]("flow.runner.generated-schema-root-input")

// GeneratedSchemaValidateRequest mirrors the source schema.validate request
// contract so Kernel strict validation produces the same error kind and path.
type GeneratedSchemaValidateRequest struct {
	Name    string `json:"name" validate:"required"`
	Payload any    `json:"payload,omitempty"`
}

// NewGeneratedSchemaValidateAction builds the parser-free equivalent of the
// schema bundle's schema.validate action. The arguments factory resolves the
// named call arguments at runtime; when payload is omitted, the action
// validates its current input.
func NewGeneratedSchemaValidateAction(
	schemas map[string]schemaruntime.Schema,
	strict bool,
	argumentsFactory func(context.Context, any, action.AnyAction) (map[string]any, error),
) action.AnyAction {
	validate := action.New("schema.validate", func(ctx context.Context, req GeneratedSchemaValidateRequest) (any, error) {
		if req.Name == "" {
			return nil, xerr.BadRequest("schema.validate: schema name is required (use ( name: \"SchemaName\" ))")
		}
		targetSchema, ok := schemas[req.Name]
		if !ok {
			return nil, xerr.NotFound("schema.validate: schema '" + req.Name + "' not registered in workflow")
		}
		targetPayload := req.Payload
		if targetPayload == nil {
			if rootInput, ok := generatedSchemaRootInputKey.From(ctx); ok {
				targetPayload = rootInput
			}
		}
		if targetPayload == nil {
			return nil, xerr.BadRequest("schema.validate: no payload available to validate")
		}
		return schemaruntime.ApplyDefaultsAndValidate(ctx, targetSchema, targetPayload)
	}).Description("Validate payload against a declared @schema").
		Tag("schema", "validation").
		Build()
	var validateAction action.AnyAction = validate
	if strict {
		validateAction = validateAction.CloneWithHooks(validation.Hook())
	}
	return action.New("schema.validate", func(ctx context.Context, input any) (any, error) {
		if argumentsFactory == nil {
			return nil, xerr.Internal("schema.validate: generated action has no argument factory")
		}
		arguments, err := argumentsFactory(ctx, input, validateAction)
		if err != nil {
			return nil, err
		}
		return action.InvokeAny(ctx, validateAction, arguments)
	}).Build()
}
