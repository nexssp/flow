package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/secret"
	schemaext "github.com/nexssp/flow/extensions/schema"
	schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"
)

// materialize compiles every pipeline declared in meta and mounts it on the
// resolver. Declarations are sorted to make compilation and diagnostics
// deterministic; only forward references to other local pipeline declarations
// are retried.
func materialize(req compiler.MaterializeReq) error {
	pipelines, _ := req.Meta["pipelines"].(map[string]string)
	if len(pipelines) == 0 {
		return nil
	}
	if req.Compile == nil && req.CompileValues == nil && req.CompileWithAnalysisInput == nil && req.CompileWithAnalysisBindings == nil {
		return errors.New("@pipeline: compiler is not available")
	}

	pipelineMods, _ := req.Meta["pipeline_modifiers"].(map[string][]string)
	pipelineQuoted, _ := req.Meta["pipeline_modifier_quoted"].(map[string][]bool)
	pipelinePositions, _ := req.Meta["pipeline_declaration_positions"].(map[string]compiler.Position)
	pipelineSignatures, _ := req.Meta[pipelineSignaturesMetaKey].(map[string]pipelineSignature)
	definitions := make([]pipelineDefinition, 0, len(pipelines))
	for name, source := range pipelines {
		definitions = append(definitions, pipelineDefinition{
			name:      name,
			source:    source,
			modifiers: pipelineMods[name],
			quoted:    pipelineQuoted[name],
			signature: pipelineSignatures[name],
			pos:       pipelinePositions[name],
		})
	}
	sort.Slice(definitions, func(i, j int) bool {
		return definitions[i].name < definitions[j].name
	})
	return materializePipelines(req, orderPipelineDefinitions(definitions))
}

type pipelineDefinition struct {
	name      string
	source    string
	modifiers []string
	quoted    []bool
	signature pipelineSignature
	pos       compiler.Position
}

func orderPipelineDefinitions(definitions []pipelineDefinition) []pipelineDefinition {
	if len(definitions) <= 1 {
		return definitions
	}
	names := make([]string, len(definitions))
	state := make([]uint8, len(definitions))
	ordered := make([]pipelineDefinition, 0, len(definitions))
	for i := range definitions {
		names[i] = pipelineActionName(definitions[i].name)
	}
	var visit func(int)
	visit = func(index int) {
		if state[index] != 0 {
			return
		}
		state[index] = 1
		for dep := range definitions {
			if dep != index && containsPipelineReference(definitions[index].source, names[dep]) {
				visit(dep)
			}
		}
		state[index] = 2
		ordered = append(ordered, definitions[index])
	}
	for i := range definitions {
		visit(i)
	}
	return ordered
}

func containsPipelineReference(source, name string) bool {
	if name == "" {
		return false
	}
	for offset := 0; offset <= len(source)-len(name); {
		index := strings.Index(source[offset:], name)
		if index < 0 {
			return false
		}
		start := offset + index
		end := start + len(name)
		if (start == 0 || !isPipelineReferenceByte(source[start-1])) &&
			(end == len(source) || !isPipelineReferenceByte(source[end])) {
			return true
		}
		offset = start + 1
	}
	return false
}

func isPipelineReferenceByte(value byte) bool {
	return value == '_' || value == '.' ||
		value >= '0' && value <= '9' ||
		value >= 'A' && value <= 'Z' ||
		value >= 'a' && value <= 'z'
}

func materializePipelines(req compiler.MaterializeReq, definitions []pipelineDefinition) error {
	visibleSchemas := schemaext.VisibleSchemasFromMeta(req.Meta)
	schemaMap := make(map[string]schemaext.Schema, len(visibleSchemas))
	for _, schema := range visibleSchemas {
		schemaMap[schema.Name] = schema
	}
	contractCache := make(map[pipelineContractKey]compiler.TypeDescriptor)
	pending := make(map[string]struct{}, len(definitions))
	for i := range definitions {
		pending[pipelineActionName(definitions[i].name)] = struct{}{}
	}
	remaining := make([]int, len(definitions))
	for i := range remaining {
		remaining[i] = i
	}

	for len(remaining) > 0 {
		deferred := make([]int, 0, len(remaining))
		deferredErrors := make([]error, 0, len(remaining))
		terminalErrors := make([]error, 0)
		madeProgress := false

		for _, definitionIndex := range remaining {
			definition := &definitions[definitionIndex]
			retry, err := materializePipelineWithSchemas(req, definition, pending, schemaMap, contractCache)
			if err != nil {
				if retry {
					deferred = append(deferred, definitionIndex)
					deferredErrors = append(deferredErrors, err)
				} else {
					terminalErrors = append(terminalErrors, err)
				}
				continue
			}
			delete(pending, pipelineActionName(definition.name))
			madeProgress = true
		}

		if len(terminalErrors) > 0 {
			if !madeProgress && len(deferredErrors) > 0 {
				return noProgressError(deferredErrors, terminalErrors)
			}
			return errors.Join(terminalErrors...)
		}
		if len(deferred) == 0 {
			return nil
		}
		if !madeProgress {
			return noProgressError(deferredErrors, nil)
		}
		remaining = deferred
	}
	return nil
}

//nolint:gocyclo // Resolves request/response contracts, mounts the action, and registers Secret boundaries.
func materializePipelineWithSchemas(req compiler.MaterializeReq, definition *pipelineDefinition, pending map[string]struct{}, schemaMap map[string]schemaext.Schema, contractCache map[pipelineContractKey]compiler.TypeDescriptor) (retry bool, err error) {
	canonicalName := pipelineActionName(definition.name)
	modifiers := resolvePipelineModifierValues(req.Meta, definition.modifiers, definition.quoted)
	if compiler.PreservesCLIReferences(req.Ctx) {
		filtered := make([]compiler.ModifierValue, 0, len(modifiers))
		for _, modifier := range modifiers {
			if name := compiler.ModifierName(modifier.Raw); name == "cli" || name == "cli-root" {
				continue
			}
			filtered = append(filtered, modifier)
		}
		modifiers = filtered
	}
	modifierRaws := make([]string, len(modifiers))
	for i, modifier := range modifiers {
		modifierRaws[i] = modifier.Raw
	}
	resolvedSchemas, err := resolvePipelineSchemasWithMap(schemaMap, definition.name, definition.signature)
	if err != nil {
		if definition.pos.Line > 0 {
			return false, compiler.SourceError(definition.pos, "%w", err)
		}
		return false, err
	}
	requestSelection := resolvedSchemas.requestSelection
	responseSelection := resolvedSchemas.responseSelection
	compileMods := modifierRaws
	requestSchema := resolvedSchemas.requestSchema
	responseSchema := resolvedSchemas.responseSchema
	if definition.signature.inputName != "" {
		if kind, collides := compiler.ExpressionBuiltinCollision(definition.signature.inputName); collides {
			compiler.EmitCompileWarning(req.Ctx, compiler.CompileWarning{
				Position: definition.pos,
				Kind:     "warning",
				Message:  fmt.Sprintf("pipeline parameter %q shadows %s %q; rename it (for example, %q)", definition.signature.inputName, kind, definition.signature.inputName, definition.signature.inputName+"_input"),
			})
		}
	}

	compileValues := append([]compiler.ModifierValue(nil), modifiers...)
	analysisInput := cachedPipelineContractDescriptor(contractCache, requestSchema, requestSelection, true)
	var analysisBindings map[string]compiler.TypeDescriptor
	if definition.signature.inputName != "" {
		analysisBindings = map[string]compiler.TypeDescriptor{
			definition.signature.inputName: analysisInput,
		}
	}
	var expectedOutput *compiler.TypeDescriptor
	if responseSchema != nil {
		outputDescriptor := cachedPipelineContractDescriptor(contractCache, responseSchema, responseSelection, false)
		expectedOutput = &outputDescriptor
	}
	program, err := compilePipelineProgram(req, definition, canonicalName, compileValues, compileMods, analysisInput, analysisBindings, expectedOutput)
	if err != nil {
		return pipelineCompileFailure(definition, pending, err)
	}
	if requestSchema != nil && program != nil {
		if meta := program.Describe(); meta != nil && meta.Example != nil {
			validationCtx := req.Ctx
			if validationCtx == nil {
				validationCtx = context.Background()
			}
			if _, validateErr := validateRequestPayload(validationCtx, *requestSchema, requestSelection, meta.Example); validateErr != nil {
				return false, fmt.Errorf("@pipeline %q :example does not match request schema %q: %w", definition.name, requestSelection.selector(), validateErr)
			}
		}
	}

	// Dynamic preserves the compiled action's modifiers, statuses, tags, and
	// route bindings while giving it its canonical pipeline name.
	var act action.AnyAction = action.Dynamic(program).Name(canonicalName).Build()
	if definition.signature.inputName != "" {
		act = withPipelineInputBinding(act, definition.signature.inputName)
	}
	if requestSelection.name != "" || responseSelection.name != "" {
		act = wrapWithSchemaBoundary(act, requestSelection, requestSchema, responseSelection, responseSchema, schemaMap)
	}
	act = compiler.WithExpressionScopeAction(act)
	act = action.Dynamic(act).Tag(namedPipelineDeclarationTag).Build()
	if req.Introspection {
		act = action.WithComposition(act, action.IntrospectionComposition{
			Kind: ID,
			Children: []action.IntrospectionChild{{
				Node: program, Relation: "pipeline_body", Role: "body", Label: canonicalName,
			}},
		})
	}

	err = req.Resolver.Mount(action.Library{
		Name: compiler.DeclarationOwner(req.Meta, ID, canonicalName, ID+"."+definition.name),
		Actions: []action.AnyAction{
			act,
		},
	})
	if err != nil {
		return false, fmt.Errorf("mount sub-pipeline %q: %w", definition.name, err)
	}
	contract := compiler.ActionContract(canonicalName, program)
	contract.IsolatedInput = true
	contract.SchemaBoundary = requestSchema != nil || responseSchema != nil
	contract.PipelineBoundary = true
	contract.UntypedInput = requestSchema == nil && !definition.signature.explicit
	contract.UntypedOutput = responseSchema == nil
	if requestSchema != nil {
		contract.Input = analysisInput
	}
	if expectedOutput != nil {
		contract.Output = *expectedOutput
	}
	contract.SecretBoundary = secret.TypeContains(contract.Input.Type)
	contract.SecretInputNormalizer = contract.SecretBoundary && requestSchema != nil
	if registrar, ok := req.Resolver.(compiler.ContractRegistrar); ok {
		if err := registrar.RegisterContract(canonicalName, contract); err != nil {
			return false, fmt.Errorf("@pipeline %q: register contract: %w", definition.name, err)
		}
	} else if requestSchema != nil || responseSchema != nil || definition.signature.inputName != "" ||
		compiler.StrictTypesFromContext(req.Ctx) {
		return false, fmt.Errorf("@pipeline %q: resolver cannot preserve the pipeline type contract", definition.name)
	}
	return false, nil
}

func materializePipeline(req compiler.MaterializeReq, definition *pipelineDefinition, pending map[string]struct{}) (retry bool, err error) {
	visible := schemaext.VisibleSchemasFromMeta(req.Meta)
	schemaMap := make(map[string]schemaext.Schema, len(visible))
	for _, schema := range visible {
		schemaMap[schema.Name] = schema
	}
	return materializePipelineWithSchemas(req, definition, pending, schemaMap, make(map[pipelineContractKey]compiler.TypeDescriptor))
}

type pipelineContractKey struct {
	selector  string
	strict    bool
	isRequest bool
}

func cachedPipelineContractDescriptor(cache map[pipelineContractKey]compiler.TypeDescriptor, boundary *schemaBoundaryContract, selection schemaSelection, isRequest bool) compiler.TypeDescriptor {
	if boundary == nil {
		return compiler.TypeDescriptor{}
	}
	key := pipelineContractKey{selector: selection.selector(), strict: selection.strict, isRequest: isRequest}
	if cached, ok := cache[key]; ok {
		return cached
	}
	descriptor := pipelineContractDescriptor(boundary, selection.strict, isRequest)
	cache[key] = descriptor
	return descriptor
}

type pipelineSchemaSelections struct {
	requestSelection  schemaSelection
	responseSelection schemaSelection
	requestSchema     *schemaBoundaryContract
	responseSchema    *schemaBoundaryContract
}
type schemaBoundaryContract struct {
	schema   *schemaext.Schema
	array    bool
	itemType string
}

func resolvePipelineSchemasWithMap(schemaMap map[string]schemaext.Schema, pipelineName string, signature pipelineSignature) (pipelineSchemaSelections, error) {
	return resolvePipelineSchemasLookup(func(name string) (schemaext.Schema, bool) {
		schema, ok := schemaMap[name]
		return schema, ok
	}, pipelineName, signature)
}

func resolvePipelineSchemasLookup(lookup func(string) (schemaext.Schema, bool), pipelineName string, signature pipelineSignature) (pipelineSchemaSelections, error) {
	var requestSelection, responseSelection schemaSelection
	if signature.input != nil {
		requestSelection = *signature.input
	}
	if signature.output != nil {
		responseSelection = *signature.output
	}
	requestSchema, hasRequest, err := selectedBoundarySchemaLookup(lookup, pipelineName, requestSelection, requestSelection.modifierName, false)
	if err != nil {
		return pipelineSchemaSelections{}, err
	}
	responseSchema, hasResponse, err := selectedBoundarySchemaLookup(lookup, pipelineName, responseSelection, responseSelection.modifierName, true)
	if err != nil {
		return pipelineSchemaSelections{}, err
	}
	resolved := pipelineSchemaSelections{requestSelection: requestSelection, responseSelection: responseSelection}
	if hasRequest {
		resolved.requestSchema = &requestSchema
	}
	if hasResponse {
		resolved.responseSchema = &responseSchema
	}
	return resolved, nil
}

func withPipelineInputBinding(inner action.AnyAction, name string) action.AnyAction {
	return action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, request any) (any, error) {
			if err := compiler.BindPipelineInputValue(ctx, name, request); err != nil {
				return nil, xerr.Validation(err.Error())
			}
			return next(ctx, request)
		}
	}).Build()
}

func compilePipelineProgram(req compiler.MaterializeReq, definition *pipelineDefinition, canonicalName string, compileValues []compiler.ModifierValue, compileMods []string, analysisInput compiler.TypeDescriptor, analysisBindings map[string]compiler.TypeDescriptor, expectedOutput *compiler.TypeDescriptor) (action.AnyAction, error) {
	if req.CompileWithAnalysisOutput != nil {
		return req.CompileWithAnalysisOutput(canonicalName, definition.source, compileValues, analysisInput, analysisBindings, expectedOutput)
	}
	if req.CompileWithAnalysisBindings != nil {
		return req.CompileWithAnalysisBindings(canonicalName, definition.source, compileValues, analysisInput, analysisBindings)
	}
	if req.CompileWithAnalysisInput != nil {
		return req.CompileWithAnalysisInput(canonicalName, definition.source, compileValues, analysisInput)
	}
	if req.CompileValues != nil {
		return req.CompileValues(canonicalName, definition.source, compileValues)
	}
	for _, modifier := range compileValues {
		if modifier.Typed {
			return nil, compiler.SourceError(definition.pos,
				"@pipeline %q: compiler does not support typed modifier values", definition.name)
		}
	}
	return req.Compile(canonicalName, definition.source, compileMods...)
}

func pipelineCompileFailure(definition *pipelineDefinition, pending map[string]struct{}, err error) (bool, error) {
	wrapped := fmt.Errorf("compile sub-pipeline %q: %w", definition.name, err)
	if definition.pos.Line > 0 {
		if _, positioned := compiler.PositionOf(wrapped); !positioned {
			wrapped = compiler.SourceError(definition.pos, "%w", wrapped)
		}
	}
	return isPendingPipelineDependency(err, pending), wrapped
}

func resolvePipelineModifierValues(meta map[string]any, modifiers []string, quoted []bool) []compiler.ModifierValue {
	resolved := make([]compiler.ModifierValue, len(modifiers))
	for i, raw := range modifiers {
		resolved[i] = compiler.ModifierValue{Raw: raw, Quoted: quotedAt(quoted, i)}
		if resolved[i].Quoted {
			continue
		}
		name, value, hasValue := strings.Cut(raw, "=")
		if !hasValue {
			continue
		}
		if symbol, ok := compiler.ResolveSymbolDeclaration(meta, value); ok {
			if typed, isTyped := symbol.(compiler.TypedSymbolValue); isTyped {
				resolved[i].Value = typed.Value
				resolved[i].Typed = true
				continue
			}
			resolved[i].Raw = name + "=" + fmt.Sprint(symbol)
		}
	}
	return resolved
}

func selectedBoundarySchemaLookup(lookup func(string) (schemaext.Schema, bool), pipelineName string, selection schemaSelection, modifierName string, rejectDefaults bool) (schemaBoundaryContract, bool, error) {
	if selection.name == "" {
		return schemaBoundaryContract{}, false, nil
	}
	targetSchema, ok := lookup(selection.name)
	if !ok {
		if selection.array && schemaext.IsScalarTypeName(selection.name) {
			return schemaBoundaryContract{array: true, itemType: selection.name}, true, nil
		}
		if selection.array {
			return schemaBoundaryContract{}, false, fmt.Errorf("@pipeline %q: :%s=%s: unknown schema or scalar item type", pipelineName, modifierName, selection.selector())
		}
		return schemaBoundaryContract{}, false, fmt.Errorf("@pipeline %q: :%s=%s: unknown schema", pipelineName, modifierName, selection.name)
	}
	if rejectDefaults {
		if defaultErr := rejectResponseSchemaDefaults(pipelineName, targetSchema, selection); defaultErr != nil {
			return schemaBoundaryContract{}, false, defaultErr
		}
	}
	return schemaBoundaryContract{schema: &targetSchema, array: selection.array}, true, nil
}

func noProgressError(deferredErrors, terminalErrors []error) error {
	diagnostics := make([]error, 0, len(deferredErrors)+len(terminalErrors))
	diagnostics = append(diagnostics, deferredErrors...)
	diagnostics = append(diagnostics, terminalErrors...)
	return fmt.Errorf("unable to materialize sub-pipelines (no progress): %w", errors.Join(diagnostics...))
}

func rejectResponseSchemaDefaults(pipelineName string, responseSchema schemaext.Schema, selection schemaSelection) error {
	return rejectResponseSchemaFields(pipelineName, responseSchema, selection, make(map[string]bool))
}

func rejectResponseSchemaFields(pipelineName string, responseSchema schemaext.Schema, selection schemaSelection, visiting map[string]bool) error {
	if visiting[responseSchema.Name] {
		return nil
	}
	visiting[responseSchema.Name] = true
	defer delete(visiting, responseSchema.Name)
	for i := range responseSchema.Fields {
		field := responseSchema.Fields[i]
		if _, hasDefault := field.Tags["default"]; hasDefault {
			return fmt.Errorf("@pipeline %q: response type %s: field %q declares a default; response schemas must not declare defaults", pipelineName, selection.value(), field.JSONName)
		}
		if field.Kind == schemaext.KindSecret || strings.TrimSpace(strings.TrimPrefix(field.Type, "*")) == "secret" || strings.TrimSpace(field.ElemType) == "secret" {
			return fmt.Errorf("@pipeline %q: response type %s: field %q is secret; response schemas must not declare secret fields", pipelineName, selection.value(), field.JSONName)
		}
		if field.NestedSchema != nil {
			if err := rejectResponseSchemaFields(pipelineName, *field.NestedSchema, selection, visiting); err != nil {
				return err
			}
		}
	}
	return nil
}

func pipelineActionName(name string) string {
	if strings.Contains(name, ".") {
		return name
	}
	return "pipeline." + name
}

func isPendingPipelineDependency(err error, pending map[string]struct{}) bool {
	var unresolved *compiler.UnresolvedCapabilityError
	if !errors.As(err, &unresolved) {
		return false
	}
	_, ok := pending[unresolved.CapabilityName()]
	return ok
}

type schemaSelection struct {
	name         string
	strict       bool
	array        bool
	modifierName string
}

func (selection schemaSelection) selector() string {
	if selection.array {
		return "[]" + selection.name
	}
	return selection.name
}

func (selection schemaSelection) value() string {
	if selection.strict {
		return "!" + selection.selector()
	}
	return selection.selector()
}

func wrapWithSchemaBoundary(
	inner action.AnyAction,
	requestSelection schemaSelection,
	requestSchema *schemaBoundaryContract,
	responseSelection schemaSelection,
	responseSchema *schemaBoundaryContract,
	declaredSchemaMap map[string]schemaext.Schema,
) action.AnyAction {
	requestOptions, requestErr := runtimeBoundaryOptions(requestSchema, requestSelection.strict)
	responseOptions, responseErr := runtimeBoundaryOptions(responseSchema, responseSelection.strict)
	builder := action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, payload any) (any, error) {
			ctx = schemaext.WithContextSchemaMap(ctx, declaredSchemaMap)
			effective := payload
			if requestSchema != nil {
				if requestErr != nil {
					return nil, requestErr
				}
				var err error
				effective, err = schemaruntime.ValidateRequestBoundary(ctx, requestOptions, payload)
				if err != nil {
					return nil, err
				}
			}
			result, err := next(ctx, effective)
			if err != nil {
				return nil, err
			}
			if responseSchema != nil {
				if responseErr != nil {
					return nil, responseErr
				}
				if err := schemaruntime.ValidateResponseBoundary(ctx, responseOptions, result); err != nil {
					return nil, err
				}
			}
			return result, nil
		}
	})
	if requestSchema != nil {
		jsonSchema := schemaext.ToJSONSchemaBoundary(
			requestSchema.schema,
			requestSchema.array,
			requestSchema.itemType,
			schemaext.JSONSchemaOptions{Strict: requestSelection.strict},
		)
		builder.Route(schemaext.NewJSONSchemaBinding(jsonSchema))
	}
	if requestSelection.name != "" {
		builder.Tag("request-schema:" + requestSelection.value())
	}
	if responseSelection.name != "" {
		builder.Tag("response-schema:" + responseSelection.value())
	}
	return builder.Build()
}

func runtimeBoundaryOptions(contract *schemaBoundaryContract, strict bool) (schemaruntime.BoundaryOptions, error) {
	if contract == nil {
		return schemaruntime.BoundaryOptions{}, nil
	}
	options := schemaruntime.BoundaryOptions{Array: contract.array, Strict: strict, ItemType: contract.itemType}
	if contract.schema != nil {
		schema, err := schemaext.RuntimeSchema(*contract.schema)
		if err != nil {
			return schemaruntime.BoundaryOptions{}, err
		}
		options.Schema = &schema
	}
	return options, nil
}

func validateRequestPayload(ctx context.Context, contract schemaBoundaryContract, selection schemaSelection, payload any) (any, error) {
	options, err := runtimeBoundaryOptions(&contract, selection.strict)
	if err != nil {
		return nil, err
	}
	return schemaruntime.ValidateRequestBoundary(ctx, options, payload)
}
