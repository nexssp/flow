package builder

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	exprast "github.com/expr-lang/expr/ast"
	exprparser "github.com/expr-lang/expr/parser"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xfile"

	"github.com/nexssp/flow/compiler"
	flowapproval "github.com/nexssp/flow/extensions/approval"
	"github.com/nexssp/flow/extensions/goactions"
	goactionscodegen "github.com/nexssp/flow/extensions/goactions/codegen"
	flowloop "github.com/nexssp/flow/extensions/loop"
	flowmacros "github.com/nexssp/flow/extensions/macros"
	flowmatch "github.com/nexssp/flow/extensions/match"
	flowonerror "github.com/nexssp/flow/extensions/on_error"
	onerruntime "github.com/nexssp/flow/extensions/on_error/runtime"
	flowpipeline "github.com/nexssp/flow/extensions/pipeline"
	flowpool "github.com/nexssp/flow/extensions/pool"
	flowprojection "github.com/nexssp/flow/extensions/projection"
	flowrequire "github.com/nexssp/flow/extensions/require"
	flowschema "github.com/nexssp/flow/extensions/schema"
	schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"
	flowsyntax "github.com/nexssp/flow/extensions/syntax"
	"github.com/nexssp/flow/internal/identifier"
	"github.com/nexssp/flow/internal/maputil"
	"github.com/nexssp/flow/runner"
)

const (
	schemaExtensionName      = "schema"
	descriptionExtensionName = "description"
	scopeExtensionName       = "scope"
	pipelineExtensionName    = "pipeline"
	embedExtensionName       = "embed"
	retryExtensionName       = "retry"
	resilienceExtensionName  = "resilience"
)

type generatedKernelProgram struct {
	graphSource            string
	atomNames              []string
	description            string
	sourceName             string
	sourceHash             string
	needsSchemaRuntime     bool
	needsOnErrorRuntime    bool
	needsOnErrorContext    bool
	needsContext           bool
	needsMath              bool
	needsTime              bool
	schemaRegistrySource   string
	functionRegistrySource string
	needsApproval          bool
	needsEach              bool
	needsFlowruntime       bool
	needsEvents            bool
	needsData              bool
	cli                    generatedCLIProgram
	goActions              goactionscodegen.Generated
	embeddedAssets         map[string][]byte
	embeddedAssetsSource   string
	commandTargets         []generatedCommandTarget
}

type generatedKernelStep struct {
	name       string
	actionExpr string
}

// generatedCommandTarget is one statically dispatched :cli command. The map
// key emitted into runner.NewGeneratedCommandDispatch is CommandName.
type generatedCommandTarget struct {
	CommandName  string
	PipelineName string
	HasSchema    bool
	ActionExpr   string
}

type generatedCompileMetadata struct {
	description     string
	hasDescription  bool
	version         string
	hasVersion      bool
	nflowVersion    string
	hasNFlowVersion bool
	requirements    []flowrequire.Requirement
	hasRequirements bool
	sourceLines     []compiler.SourceLine
	hasSourceLines  bool
	onErrorRouting  generatedOnErrorPlan
	hasOnError      bool
	eventRoutes     []generatedEventRoute
	datasets        []generatedDataDataset
	strict          bool
	config          map[string]string
	symbolsExpr     string
	hasSymbols      bool
	hooks           []string
	hasHooks        bool
	assertions      []generatedAssertion
	approvals       []flowapproval.Declaration
	configCLI       map[string]string
}

type generatedAssertion struct {
	Source            string
	Position          compiler.Position
	ReferencesActions bool
	Code              string
}

type generatedOnErrorPlan struct {
	Rules      []generatedOnErrorRule
	ElseTarget string
	hasMatch   bool
}

type generatedOnErrorRule struct {
	Kind   xerr.Kind
	Target string
	Match  string
}

//nolint:gocyclo // Assembles generated metadata, schema descriptors, assertions, and program source.
func generateKernelProgram(source string, compiled runner.Compilation, sourceName string) (generatedKernelProgram, error) {
	if !compiled.PrecompiledKernelEligible() {
		return generatedKernelProgram{}, errors.New("precompiled build requires runner.CompilePreparedForPrecompiledBuild; compatibility validation has not run")
	}
	symbolMetadata, err := validateGeneratedBuildFeatures(source, sourceName, compiled.Meta)
	if err != nil {
		return generatedKernelProgram{}, err
	}
	schemas := make(map[string]schemaruntime.Schema)
	var steps []generatedKernelStep
	var needs generatedPipelineNeeds
	if compiled.AST != nil {
		schemas, err = generatedSchemaDescriptors(compiled.Meta, compiled.AST)
		if err != nil {
			return generatedKernelProgram{}, err
		}
	}

	name, sourceHash := compiled.SourceIdentity()
	if name == "" || sourceHash == "" {
		return generatedKernelProgram{}, errors.New("precompiled build: compiler did not provide a source identity")
	}
	if sourceName == "" {
		sourceName = name
	}
	sourceHash, err = generatedSourceBuildHash(sourceHash, compiled.Meta)
	if err != nil {
		return generatedKernelProgram{}, err
	}
	var functionSet *flowprojection.FunctionSet
	if sourceFunctions, ok := compiler.ExpressionCompilerFromMeta(compiled.Meta).(*flowprojection.FunctionSet); ok {
		functionSet = sourceFunctions
	}
	pipelines := generatedPipelinesFromMeta(compiled.Meta)
	pipelineSchemas := make(map[string]flowschema.Schema)
	for _, schema := range flowschema.VisibleSchemasFromMeta(compiled.Meta) {
		pipelineSchemas[schema.Name] = schema
	}
	cli := generatedCLIProgram{}
	cli.collectConfigFlags(compiled.Meta)
	cli.collectCommands(pipelines)
	if schemaErr := cli.collectCommandSchemas(pipelines, pipelineSchemas); schemaErr != nil {
		return generatedKernelProgram{}, schemaErr
	}
	var commandTargets []generatedCommandTarget
	if len(cli.Commands) != 0 {
		commandTargets, needs, err = generatedCommandPipelineTargets(
			sourceName, schemas, functionSet, compiled.Resolver, pipelines,
			pipelineSchemas, compiled.Meta, compiled.CompileFragmentWithTypes, &cli,
		)
		if err != nil {
			return generatedKernelProgram{}, err
		}
	} else if compiled.AST != nil {
		steps, needs, err = generatedPipelineSteps(compiled.AST, sourceName, schemas, functionSet, compiled.Resolver, pipelines, pipelineSchemas, compiled.Meta, compiled.CompileFragmentWithTypes, &cli)
		if err != nil {
			return generatedKernelProgram{}, err
		}
	}
	compileMeta, err := generatedCompileMetadataFrom(compiled.Meta, sourceName)
	if err != nil {
		return generatedKernelProgram{}, err
	}
	assertions, err := generatedAssertionsFromMeta(compiled.Meta, source, sourceName, generatedFunctionDefinitions(functionSet))
	if err != nil {
		return generatedKernelProgram{}, err
	}
	compileMeta.assertions = assertions
	compileMeta.eventRoutes = needs.eventRoutes
	compileMeta.datasets = generatedDataDatasets(compiled.Meta)
	compileMeta.symbolsExpr = symbolMetadata.expression
	compileMeta.hasSymbols = len(symbolMetadata.namespaces) != 0
	compileMeta.configCLI = cli.configDefaults()
	goActions, err := goactionscodegen.GenerateGraph(compiled.Meta, sourceName)
	if err != nil {
		return generatedKernelProgram{}, err
	}
	if functionSchemas := generatedFunctionSchemaNames(generatedFunctionDefinitions(functionSet)); len(functionSchemas) > 0 {
		needs.schemaRegistry = true
		needs.schemaRuntime = true
		for _, schema := range flowschema.VisibleSchemasFromMeta(compiled.Meta) {
			if _, wanted := functionSchemas[schema.Name]; !wanted {
				continue
			}
			if _, exists := schemas[schema.Name]; exists {
				continue
			}
			descriptor, descriptorErr := flowschema.RuntimeSchemaForGenerated(schema)
			if descriptorErr != nil {
				return generatedKernelProgram{}, descriptorErr
			}
			schemas[schema.Name] = descriptor
		}
	}
	functionRegistrySource := ""
	if functions := generatedFunctionDefinitions(functionSet); len(functions) > 0 {
		functionsCode, functionsErr := generatedProjectionFunctionsCode(functions)
		if functionsErr != nil {
			return generatedKernelProgram{}, functionsErr
		}
		functionRegistrySource = "var generatedProjectionFunctions = " + functionsCode + "\n"
	}
	schemaRegistrySource, registryMath, registryTime, err := generatedSchemaRegistryIfNeeded(schemas, needs.schemaRegistry)
	if err != nil {
		return generatedKernelProgram{}, err
	}
	atomNames := make([]string, len(steps))
	for i := range steps {
		atomNames[i] = steps[i].name
	}
	if err := cli.validate(); err != nil {
		return generatedKernelProgram{}, compiler.SourceError(compiler.Position{File: sourceName}, "%v", err)
	}
	embeddedAssets, embeddedAssetsSource := generatedEmbeddedAssets(compiled.Meta)
	graphParts := make([]string, 0, len(needs.pipelineHelpers)+1)
	graphParts = append(graphParts, emitGeneratedKernelProgram(steps, compileMeta, commandTargets))
	graphParts = append(graphParts, needs.pipelineHelpers...)
	graphSource := strings.Join(graphParts, "\n") + "\n"
	return generatedKernelProgram{
		graphSource:            graphSource,
		atomNames:              atomNames,
		description:            compileMeta.description,
		sourceName:             sourceName,
		sourceHash:             sourceHash,
		needsSchemaRuntime:     needs.schemaRuntime,
		needsOnErrorRuntime:    compileMeta.hasOnError,
		needsOnErrorContext:    compileMeta.onErrorRouting.hasMatch,
		needsContext:           needs.context,
		needsMath:              needs.math || registryMath || symbolMetadata.needsMath,
		needsTime:              needs.time || registryTime || symbolMetadata.needsTime || len(compileMeta.approvals) > 0,
		schemaRegistrySource:   schemaRegistrySource,
		functionRegistrySource: functionRegistrySource,
		needsApproval:          len(compileMeta.approvals) > 0,
		needsEach:              needs.each,
		needsFlowruntime:       needs.flowruntime,
		needsEvents:            len(needs.eventRoutes) > 0,
		needsData:              len(compileMeta.datasets) > 0,
		cli:                    cli,
		goActions:              goActions,
		embeddedAssets:         embeddedAssets,
		embeddedAssetsSource:   embeddedAssetsSource,
		commandTargets:         commandTargets,
	}, nil
}

type generatedSymbolMetadata struct {
	namespaces map[string]compiler.SymbolNamespace
	expression string
	needsMath  bool
	needsTime  bool
}

func validateGeneratedBuildFeatures(source, sourceName string, meta map[string]any) (generatedSymbolMetadata, error) {
	directives := scanGeneratedDirectives(source)
	if err := validateGeneratedDirectiveTokens(source, sourceName, directives, generatedDeclaredMacroNames(meta)); err != nil {
		return generatedSymbolMetadata{}, err
	}
	if err := validateGeneratedOnError(source, sourceName, meta); err != nil {
		return generatedSymbolMetadata{}, err
	}
	imports := compiler.SourceImports(meta)
	if count := generatedDirectiveCountInTokens(directives, "include"); count != len(imports) {
		position := generatedDirectivePositionInTokens(source, sourceName, directives, "include")
		if count == 0 && len(imports) != 0 {
			position = imports[0].Position
		}
		return generatedSymbolMetadata{}, compiler.SourceError(position, "precompiled build @include directives do not match prepared source modules (found %d directives and %d prepared modules); use nflow build --embedded", count, len(imports))
	}
	if err := validateGeneratedSourceImports(imports); err != nil {
		return generatedSymbolMetadata{}, err
	}
	if err := generatedLocalSymbols(meta); err != nil {
		return generatedSymbolMetadata{}, compiler.SourceError(generatedDirectivePosition(source, sourceName, "symbols"), "precompiled build cannot preserve @symbols metadata: %v; use nflow build --embedded", err)
	}
	namespaces := compiler.SymbolsFromMeta(meta)
	expression, needsMath, needsTime, err := generatedSymbolNamespacesExpression(namespaces)
	if err != nil {
		return generatedSymbolMetadata{}, compiler.SourceError(generatedDirectivePosition(source, sourceName, "symbols"), "precompiled build cannot lower @symbols: %v; use nflow build --embedded", err)
	}
	if err := validateGeneratedRequirements(meta); err != nil {
		return generatedSymbolMetadata{}, err
	}
	return generatedSymbolMetadata{namespaces: namespaces, expression: expression, needsMath: needsMath, needsTime: needsTime}, nil
}

func validateGeneratedSourceImports(imports []compiler.SourceImport) error {
	for _, imported := range imports {
		position := imported.Position
		if imported.Source == nil {
			return compiler.SourceError(position, "precompiled build cannot preserve @include metadata without its prepared child source; use nflow build --embedded")
		}
		child := imported.Source
		childText := child.SourceText()
		if err := validateGeneratedIncludedDirectives(childText, child.SourceName()); err != nil {
			return err
		}
		if err := generatedLocalSymbols(child.MetadataReadOnly()); err != nil {
			childPosition := generatedDirectivePosition(childText, child.SourceName(), "symbols")
			return compiler.SourceError(childPosition, "precompiled build cannot preserve included @symbols metadata: %v; use nflow build --embedded", err)
		}
		clean := child.CleanSource()
		token := compiler.NewLexer(clean).Next()
		if token.Type != compiler.TokEOF {
			childPosition := generatedTokenPosition(clean, child.SourceName(), token)
			return compiler.SourceError(childPosition, "precompiled build supports declaration-only local @include child modules (%s); executable child Flow bodies are unsupported; use nflow build --embedded", generatedIncludedDirectiveList())
		}
		if err := validateGeneratedSourceImports(compiler.SourceImports(child.MetadataReadOnly())); err != nil {
			return err
		}
	}
	return nil
}

var generatedAllowedIncludedDirectiveNames = map[string]struct{}{
	"symbols": {}, schemaExtensionName: {}, "go": {}, "macro": {}, pipelineExtensionName: {},
	descriptionExtensionName: {}, "func": {}, "profile": {}, "const": {}, "const.load": {},
	"config.load": {}, "enum": {}, scopeExtensionName: {}, generatedApprovalName: {},
	embedExtensionName: {}, "pool": {}, "include": {}, "require": {}, "end": {},
}

func generatedIncludedDirectiveList() string {
	names := make([]string, 0, len(generatedAllowedIncludedDirectiveNames))
	for name := range generatedAllowedIncludedDirectiveNames {
		names = append(names, "@"+name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

func validateGeneratedIncludedDirectives(source, sourceName string) error {
	for _, token := range scanGeneratedDirectives(source) {
		fields := strings.Fields(token.Lit)
		if len(fields) == 0 {
			continue
		}
		if _, allowed := generatedAllowedIncludedDirectiveNames[fields[0]]; allowed {
			continue
		}
		position := generatedTokenPosition(source, sourceName, token)
		return compiler.SourceError(position, "precompiled build supports only %s declarations in local @include child modules; @%s is unsupported there; use nflow build --embedded", generatedIncludedDirectiveList(), fields[0])
	}
	return nil
}

func generatedSourceBuildHash(rootHash string, meta map[string]any) (string, error) {
	imports := compiler.SourceImports(meta)
	if len(imports) == 0 {
		return rootHash, nil
	}
	var identity strings.Builder
	identity.WriteString("flow-precompiled-source-identity-v1\x00")
	writeField := func(value string) {
		identity.WriteString(strconv.Itoa(len(value)))
		identity.WriteByte(':')
		identity.WriteString(value)
	}
	writeField(rootHash)
	var appendImports func([]compiler.SourceImport) error
	appendImports = func(imports []compiler.SourceImport) error {
		writeField(strconv.Itoa(len(imports)))
		for _, imported := range imports {
			if imported.Source == nil {
				return compiler.SourceError(imported.Position, "precompiled build cannot hash @include metadata without its prepared child source")
			}
			_, childHash := imported.Source.SourceIdentity()
			if childHash == "" {
				return compiler.SourceError(imported.Position, "precompiled build cannot identify included child source")
			}
			writeField(imported.Namespace)
			writeField(childHash)
			if err := appendImports(compiler.SourceImports(imported.Source.MetadataReadOnly())); err != nil {
				return err
			}
		}
		return nil
	}
	if err := appendImports(imports); err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(identity.String()))
	return hex.EncodeToString(digest[:]), nil
}

var generatedAllowedDirectiveNames = map[string]struct{}{
	"require": {}, "version": {}, descriptionExtensionName: {}, "nflow_version": {}, schemaExtensionName: {},
	"on_error": {}, "symbols": {}, "include": {}, "go": {}, "func": {}, "end": {}, generatedCLIKindConfig: {}, "config.load": {}, "macro": {}, "assert": {}, pipelineExtensionName: {}, "hook": {},
	"profile": {}, "const": {}, "const.load": {}, "enum": {}, scopeExtensionName: {}, generatedApprovalName: {}, embedExtensionName: {}, "pool": {}, "events": {},
	"data": {}, "datause": {},
}

func generatedDeclaredMacroNames(meta map[string]any) map[string]struct{} {
	names := make(map[string]struct{})
	if declarations, ok := meta[flowmacros.DeclarationKey].([]flowmacros.Declaration); ok {
		for _, declaration := range declarations {
			names[declaration.Name] = struct{}{}
		}
	}
	for _, declaration := range flowmacros.DefaultBuiltinMacros {
		names[declaration.Name] = struct{}{}
	}
	return names
}

func validateGeneratedDirectiveTokens(source, sourceName string, tokens []compiler.Token, macroNames map[string]struct{}) error {
	for _, token := range tokens {
		fields := strings.Fields(token.Lit)
		if len(fields) == 0 {
			continue
		}
		directive := fields[0]
		if _, ok := generatedAllowedDirectiveNames[directive]; !ok {
			if _, isMacro := macroNames[directive]; isMacro {
				continue
			}
			return compiler.SourceError(generatedDirectivePositionInTokens(source, sourceName, tokens, directive), "precompiled build does not yet support @%s directives; use nflow build --embedded", directive)
		}
	}
	return nil
}

func scanGeneratedDirectives(source string) []compiler.Token {
	var tokens []compiler.Token
	lexer := compiler.NewLexer(generatedDirectiveScanSource(source))
	for token := lexer.Next(); token.Type != compiler.TokEOF; token = lexer.Next() {
		if generatedDirectiveToken(source, token) {
			tokens = append(tokens, token)
		}
	}
	return tokens
}

// generatedDirectiveScanSource masks opaque directive bodies while preserving
// byte offsets and line breaks, so directive-like text inside @go Go source or
// a @schema/@on_error/@symbols/@config block is not mistaken for a Flow
// directive.
func generatedDirectiveScanSource(source string) string {
	masked := goactions.MaskSource(source)
	lines := strings.Split(masked, "\n")
	for index := 0; index < len(lines); index++ {
		trimmed := strings.TrimSpace(lines[index])
		if len(trimmed) < 2 || trimmed[0] != '@' || strings.HasPrefix(trimmed, "@{") {
			continue
		}
		name := generatedDirectiveName(trimmed)
		if _, allowed := generatedAllowedDirectiveNames[name]; !allowed {
			continue
		}
		if !strings.Contains(trimmed, "{") {
			continue
		}
		_, next, err := compiler.ReadBlock(lines, index)
		if err != nil {
			continue
		}
		for blank := index + 1; blank < next && blank < len(lines); blank++ {
			lines[blank] = generatedBlankSourceLine(lines[blank])
		}
		index = next - 1
	}
	return strings.Join(lines, "\n")
}

func generatedDirectiveName(trimmed string) string {
	rest := trimmed[1:]
	for index := range len(rest) {
		switch rest[index] {
		case ' ', '\t', ':', '=', '{':
			return rest[:index]
		}
	}
	return rest
}

func generatedBlankSourceLine(line string) string {
	if line == "" {
		return ""
	}
	bytes := []byte(line)
	for index := range bytes {
		if bytes[index] != '\r' {
			bytes[index] = ' '
		}
	}
	return string(bytes)
}

//nolint:gocritic // Positional returns keep this internal diagnostic helper concise.
func generatedOnErrorRouting(meta map[string]any) (generatedOnErrorPlan, bool, compiler.Position, error) {
	value, exists := meta["on_error"]
	if !exists {
		return generatedOnErrorPlan{}, false, compiler.Position{}, nil
	}
	config, ok := value.(flowonerror.Config)
	if !ok {
		return generatedOnErrorPlan{}, true, compiler.Position{}, fmt.Errorf("precompiled build cannot preserve @on_error metadata of type %T", value)
	}
	functions := generatedFunctionDefinitionsFromMeta(meta)
	routing := generatedOnErrorPlan{ElseTarget: config.ElseTarget}
	for _, rule := range config.Rules {
		kind, kindErr := lowerGeneratedOnErrorCondition(rule.Condition)
		matchCode := ""
		if kindErr != nil {
			code, codeErr := generatedOnErrorConditionCode(rule.Condition, functions)
			if codeErr != nil {
				return generatedOnErrorPlan{}, true, rule.Position, fmt.Errorf("precompiled build does not support @on_error condition %q: %w", rule.Condition, codeErr)
			}
			matchCode = code
		}
		if !validGeneratedOnErrorTarget(rule.Target) {
			return generatedOnErrorPlan{}, true, rule.Position, errors.New("precompiled build requires each @on_error when rule to name one non-empty static target")
		}
		if matchCode == "" {
			routing.Rules = append(routing.Rules, generatedOnErrorRule{Kind: kind, Target: rule.Target})
			continue
		}
		routing.hasMatch = true
		routing.Rules = append(routing.Rules, generatedOnErrorRule{Target: rule.Target, Match: matchCode})
	}
	if len(routing.Rules) == 0 && routing.ElseTarget == "" {
		return generatedOnErrorPlan{}, true, compiler.Position{}, errors.New("precompiled build requires @on_error to contain a kind rule or a non-empty else target")
	}
	if routing.ElseTarget != "" && !validGeneratedOnErrorTarget(routing.ElseTarget) {
		return generatedOnErrorPlan{}, true, compiler.Position{}, errors.New("precompiled build requires @on_error else to name one static target")
	}
	return routing, true, compiler.Position{}, nil
}

func generatedFunctionDefinitions(set *flowprojection.FunctionSet) map[string]flowprojection.FunctionDefinition {
	functions := make(map[string]flowprojection.FunctionDefinition)
	if set != nil {
		for _, definition := range set.Definitions() {
			functions[definition.Name] = definition
		}
	}
	return functions
}

func generatedFunctionDefinitionsFromMeta(meta map[string]any) map[string]flowprojection.FunctionDefinition {
	set, _ := compiler.ExpressionCompilerFromMeta(meta).(*flowprojection.FunctionSet)
	return generatedFunctionDefinitions(set)
}

func generatedFunctionSchemaNames(functions map[string]flowprojection.FunctionDefinition) map[string]struct{} {
	names := make(map[string]struct{})
	for _, definition := range functions {
		for _, parameter := range definition.Parameters {
			generatedFunctionTypeSchemaNames(parameter.Type, names)
		}
		generatedFunctionTypeSchemaNames(definition.Result, names)
	}
	return names
}

func generatedFunctionTypeSchemaNames(typeName string, names map[string]struct{}) {
	typeName = strings.TrimSpace(typeName)
	if _, primitive := flowprojection.ParseFunctionType(typeName); primitive {
		return
	}
	if element, ok := strings.CutPrefix(typeName, "[]"); ok {
		generatedFunctionTypeSchemaNames(element, names)
		return
	}
	if element, ok := strings.CutPrefix(typeName, "map[string]"); ok {
		generatedFunctionTypeSchemaNames(element, names)
		return
	}
	if typeName != "" {
		names[typeName] = struct{}{}
	}
}

func generatedAssertionsFromMeta(meta map[string]any, source, sourceName string, functions map[string]flowprojection.FunctionDefinition) ([]generatedAssertion, error) {
	assertions, _ := meta["asserts"].([]string)
	if len(assertions) == 0 {
		return nil, nil
	}
	positions, _ := meta["asserts.positions"].([]compiler.Position)
	result := make([]generatedAssertion, len(assertions))
	for index, expression := range assertions {
		var position compiler.Position
		if index < len(positions) {
			position = positions[index]
		} else {
			position = generatedDirectivePosition(source, sourceName, "assert")
		}
		if sourceName != "" {
			position.File = sourceName
		}
		code, err := generatedAssertionExpressionCode(expression, functions)
		if err != nil {
			return nil, compiler.SourceError(position, "precompiled build cannot lower @assert %q: %v; use nflow build --embedded", expression, err)
		}
		result[index] = generatedAssertion{
			Source:            expression,
			Position:          position,
			ReferencesActions: runner.AssertionsReferenceActionHistory([]string{expression}),
			Code:              code,
		}
	}
	return result, nil
}

func generatedAssertionExpressionCode(expression string, functions map[string]flowprojection.FunctionDefinition, typedInputRoots ...map[string]struct{}) (string, error) {
	trimmed := strings.TrimSpace(compiler.StripExprComments(expression))
	rewritten, err := compiler.RewriteInterpolatedStrings(trimmed)
	if err != nil {
		return "", err
	}
	var roots map[string]struct{}
	if len(typedInputRoots) != 0 {
		roots = typedInputRoots[0]
	}
	tree, err := exprparser.Parse(compiler.PreprocessDotsWithRoots(rewritten, roots))
	if err != nil {
		return "", err
	}
	valueCode, err := generatedProjectionAssignStatements(tree.Node, "environment", functions, "generatedExpressionResult")
	if err != nil {
		return "", err
	}
	if generatedProjectionUsesFunction(tree.Node, functions) {
		functionsCode := generatedProjectionFunctionsReference(functions)
		return fmt.Sprintf("func(environment map[string]any) (any, error) { runner.GeneratedProjectionSetFunctions(environment, %s); var generatedExpressionResult any; %s; return generatedExpressionResult, nil }", functionsCode, valueCode), nil
	}
	return fmt.Sprintf("func(environment map[string]any) (any, error) { var generatedExpressionResult any; %s; return generatedExpressionResult, nil }", valueCode), nil
}

func lowerGeneratedOnErrorCondition(condition string) (xerr.Kind, error) {
	tree, err := exprparser.Parse(condition)
	if err != nil {
		return "", fmt.Errorf("parse condition: %w", err)
	}
	binary, ok := tree.Node.(*exprast.BinaryNode)
	if !ok || binary.Operator != "==" {
		return "", errors.New("expected exact equality: error.kind == <string literal or known xerr.Kind symbol>")
	}
	if !generatedErrorKindExpression(binary.Left) {
		return "", errors.New("left side must be error.kind")
	}
	if stringLiteral, isStringLiteral := binary.Right.(*exprast.StringNode); isStringLiteral {
		return xerr.Kind(stringLiteral.Value), nil
	}
	symbol, isKindSymbol := generatedXErrKindSymbol(binary.Right)
	if !isKindSymbol {
		return "", errors.New("right side must be a string literal or known xerr.Kind symbol")
	}
	kind, isKnownKind := flowmatch.ResolveKindSymbol(symbol)
	if !isKnownKind {
		return "", fmt.Errorf("unknown Kernel error-kind symbol %q", symbol)
	}
	return kind, nil
}

func generatedOnErrorConditionCode(condition string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	rewritten, err := compiler.RewriteInterpolatedStrings(compiler.StripExprComments(condition))
	if err != nil {
		return "", err
	}
	tree, err := exprparser.Parse(compiler.PreprocessDots(rewritten))
	if err != nil {
		return "", err
	}
	const target = "generatedOnErrorValue"
	statements, err := generatedProjectionAssignStatements(tree.Node, "environment", functions, target)
	if err != nil {
		return "", err
	}
	functionsCode := generatedProjectionFunctionsReference(functions)
	var body strings.Builder
	body.WriteString("func(ctx context.Context, request any, err error) (bool, error) { environment := onerruntime.PipelineErrorEnvironment(ctx, request, err); ")
	if functionsCode != "nil" {
		fmt.Fprintf(&body, "runner.GeneratedProjectionSetFunctions(environment, %s); ", functionsCode)
	}
	fmt.Fprintf(&body, "value, evalErr := func() (any, error) { var %s any; %s; return %s, nil }(); return onerruntime.GeneratedConditionMatched(value, evalErr), nil }",
		target, statements, target)
	return body.String(), nil
}

func generatedErrorKindExpression(node exprast.Node) bool {
	member, ok := node.(*exprast.MemberNode)
	if !ok || member.Method || member.Optional {
		return false
	}
	name, nameOK := member.Node.(*exprast.IdentifierNode)
	property, propertyOK := member.Property.(*exprast.StringNode)
	return nameOK && propertyOK && name.Value == "error" && property.Value == "kind"
}

func generatedXErrKindSymbol(node exprast.Node) (string, bool) {
	member, ok := node.(*exprast.MemberNode)
	if !ok || member.Method || member.Optional {
		return "", false
	}
	name, nameOK := member.Node.(*exprast.IdentifierNode)
	property, propertyOK := member.Property.(*exprast.StringNode)
	if !nameOK || !propertyOK || name.Value != "xerr" {
		return "", false
	}
	return name.Value + "." + property.Value, true
}

func validGeneratedOnErrorTarget(target string) bool {
	return strings.TrimSpace(target) != "" && strings.TrimSpace(target) == target && !strings.ContainsAny(target, "\r\n")
}

func validateGeneratedOnError(source, sourceName string, meta map[string]any) error {
	_, _, position, err := generatedOnErrorRouting(meta)
	if err == nil {
		return nil
	}
	if position.File == "" || position.Line <= 0 {
		position = generatedDirectivePosition(source, sourceName, "on_error")
	}
	return compiler.SourceError(position, "%v; use nflow build --embedded", err)
}

func generatedDirectiveToken(source string, token compiler.Token) bool {
	if token.Type != compiler.TokAtPrompt || token.Offset < 0 || token.Offset > len(source) {
		return false
	}
	for _, prefix := range []string{"flag.", "arg.", "config."} {
		if strings.HasPrefix(strings.TrimSpace(token.Lit), prefix) {
			return false
		}
	}
	lineStart := strings.LastIndex(source[:token.Offset], "\n") + 1
	return strings.TrimSpace(source[lineStart:token.Offset]) == ""
}

func generatedDirectivePosition(source, sourceName, name string) compiler.Position {
	return generatedDirectivePositionInTokens(source, sourceName, scanGeneratedDirectives(source), name)
}

func generatedDirectivePositionInTokens(source, sourceName string, tokens []compiler.Token, name string) compiler.Position {
	for _, token := range tokens {
		fields := strings.Fields(token.Lit)
		if len(fields) == 0 || fields[0] != name {
			continue
		}
		lineStart := strings.LastIndex(source[:token.Offset], "\n") + 1
		return compiler.Position{File: sourceName, Line: token.Line, Col: token.Offset - lineStart + 1}
	}
	return compiler.Position{File: sourceName}
}

func generatedDirectiveCountInTokens(tokens []compiler.Token, name string) int {
	count := 0
	for _, token := range tokens {
		fields := strings.Fields(token.Lit)
		if len(fields) != 0 && fields[0] == name {
			count++
		}
	}
	return count
}

func generatedTokenPosition(source, sourceName string, token compiler.Token) compiler.Position {
	offset := min(max(token.Offset, 0), len(source))
	lineStart := strings.LastIndex(source[:offset], "\n") + 1
	return compiler.Position{File: sourceName, Line: token.Line, Col: offset - lineStart + 1}
}

func generatedLocalSymbols(meta map[string]any) error {
	value, exists := meta["symbols"]
	if !exists {
		return nil
	}
	if _, ok := value.(map[string]compiler.SymbolNamespace); !ok {
		return fmt.Errorf("metadata has type %T, want map[string]compiler.SymbolNamespace", value)
	}
	return nil
}

func generatedSymbolNamespacesExpression(namespaces map[string]compiler.SymbolNamespace) (sourceExpr string, importsMath, importsTime bool, generationErr error) {
	if len(namespaces) == 0 {
		return "", false, false, nil
	}
	namespaceNames := make([]string, 0, len(namespaces))
	for name := range namespaces {
		namespaceNames = append(namespaceNames, name)
	}
	sort.Strings(namespaceNames)
	var source strings.Builder
	source.WriteString("map[string]compiler.SymbolNamespace{")
	needsMath := false
	needsTime := false
	for _, namespaceName := range namespaceNames {
		namespace := namespaces[namespaceName]
		fmt.Fprintf(&source, "%s:compiler.SymbolNamespace{Name:%s,Symbols:map[string]any{", strconv.Quote(namespaceName), strconv.Quote(namespace.Name))
		symbolNames := make([]string, 0, len(namespace.Symbols))
		for name := range namespace.Symbols {
			symbolNames = append(symbolNames, name)
		}
		sort.Strings(symbolNames)
		for _, name := range symbolNames {
			expression, usesMath, usesTime, err := generatedSymbolValueExpression(namespace.Symbols[name])
			if err != nil {
				return "", false, false, fmt.Errorf("namespace %q symbol %q: %w", namespaceName, name, err)
			}
			fmt.Fprintf(&source, "%s:%s,", strconv.Quote(name), expression)
			needsMath = needsMath || usesMath
			needsTime = needsTime || usesTime
		}
		source.WriteString("}},")
	}
	source.WriteByte('}')
	return source.String(), needsMath, needsTime, nil
}

func generatedSymbolValueExpression(value any) (sourceExpr string, importsMath, importsTime bool, generationErr error) {
	switch typed := value.(type) {
	case map[string][]byte:
		return generatedBytesMapExpression(typed), false, false, nil
	case xfile.Ref:
		return generatedFileReferenceExpression(typed), false, false, nil
	}
	if values, ok := value.(map[string]any); ok {
		keys := make([]string, 0, len(values))
		for key := range values {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var source strings.Builder
		source.WriteString("map[string]any{")
		needsMath := false
		needsTime := false
		for _, key := range keys {
			expression, usesMath, usesTime, err := generatedSymbolValueExpression(values[key])
			if err != nil {
				return "", false, false, fmt.Errorf("member %q: %w", key, err)
			}
			fmt.Fprintf(&source, "%s:%s,", strconv.Quote(key), expression)
			needsMath = needsMath || usesMath
			needsTime = needsTime || usesTime
		}
		source.WriteByte('}')
		return source.String(), needsMath, needsTime, nil
	}
	return generatedSymbolDeclarationExpression(value)
}

func generatedSymbolDeclarationExpression(value any) (sourceExpr string, importsMath, importsTime bool, generationErr error) {
	if text, ok := value.(string); ok {
		return strconv.Quote(text), false, false, nil
	}
	typed, ok := value.(compiler.TypedSymbolValue)
	if !ok {
		return "", false, false, fmt.Errorf("value type %T is outside the supported string and typed-scalar subset", value)
	}
	switch typed.Type {
	case generatedCLITypeString:
		if _, ok := typed.Value.(string); !ok {
			return "", false, false, fmt.Errorf("declared string has native value type %T", typed.Value)
		}
	case "int":
		if _, ok := typed.Value.(int); !ok {
			return "", false, false, fmt.Errorf("declared int has native value type %T", typed.Value)
		}
	case generatedCLITypeFloat64:
		if _, ok := typed.Value.(float64); !ok {
			return "", false, false, fmt.Errorf("declared float64 has native value type %T", typed.Value)
		}
	case "bool":
		if _, ok := typed.Value.(bool); !ok {
			return "", false, false, fmt.Errorf("declared bool has native value type %T", typed.Value)
		}
	case "duration":
		if _, ok := typed.Value.(time.Duration); !ok {
			return "", false, false, fmt.Errorf("declared duration has native value type %T", typed.Value)
		}
	default:
		return "", false, false, fmt.Errorf("declared type %q is outside the supported typed-scalar subset", typed.Type)
	}
	valueExpression, needsMath, needsTime, err := generatedNativeValueExpression(typed.Value)
	if err != nil {
		return "", false, false, err
	}
	return fmt.Sprintf("compiler.TypedSymbolValue{Type:%s,Value:%s}", strconv.Quote(typed.Type), valueExpression), needsMath, needsTime, nil
}

func generatedSchemaDescriptors(meta map[string]any, root compiler.Expr) (map[string]schemaruntime.Schema, error) {
	descriptors := make(map[string]schemaruntime.Schema)
	referenced, includeAll := generatedReferencedSchemaValidationNames(root)
	if len(referenced) == 0 && !includeAll {
		return descriptors, nil
	}
	schemas := flowschema.VisibleSchemasFromMeta(meta)
	for _, schema := range schemas {
		if !includeAll {
			if _, used := referenced[schema.Name]; !used {
				continue
			}
		}
		descriptor, err := flowschema.RuntimeSchemaForGenerated(schema)
		if err != nil {
			return nil, err
		}
		descriptors[schema.Name] = descriptor
	}
	return descriptors, nil
}

// generatedReferencedSchemaValidationNames collects the schema names used by
// explicit <Schema>.validate actions and statically named schema.validate
// calls. Go-action schemas are lowered by the Go-action generator and must not
// be constrained by the static validation action subset when they are never
// used as a validation action. Dynamic schema.validate names request the full
// visible registry.
func generatedReferencedSchemaValidationNames(root compiler.Expr) (map[string]struct{}, bool) {
	names := make(map[string]struct{})
	includeAll := false
	var visit func(compiler.Expr)
	visit = func(current compiler.Expr) {
		if current == nil {
			return
		}
		if atom, ok := current.(*compiler.Atom); ok {
			if schemaName, found := strings.CutSuffix(atom.Name, ".validate"); found && schemaName != "" {
				names[schemaName] = struct{}{}
			}
			if atom.Name == "schema.validate" {
				if value, exists := atom.Args["name"]; exists && value != nil && value.Kind == compiler.ValueString {
					names[value.Str] = struct{}{}
				} else if param, exists := atom.Params["name"]; exists && param != "" {
					names[param] = struct{}{}
				} else {
					includeAll = true
				}
			}
		}
		for _, child := range current.Children() {
			visit(child)
		}
	}
	visit(root)
	return names, includeAll
}

func validateGeneratedRequirements(meta map[string]any) error {
	requirements, ok := meta["require"].([]flowrequire.Requirement)
	if !ok {
		return nil
	}
	for i := range requirements {
		requirement := &requirements[i]
		for _, target := range []string{requirement.Import, requirement.PackagePath} {
			if target == "projection" || strings.HasSuffix(target, "/extensions/projection") {
				return fmt.Errorf("precompiled build does not yet support explicit @require %q because the projection runtime has no parser-free constructor; use nflow build --embedded", target)
			}
		}
	}
	return nil
}

func generatedPipelineSteps(
	expr compiler.Expr,
	sourceName string,
	schemas map[string]schemaruntime.Schema,
	functionSet *flowprojection.FunctionSet,
	resolver compiler.CapabilityResolver,
	pipelines map[string]generatedPipelineDefinition,
	pipelineSchemas map[string]flowschema.Schema,
	meta map[string]any,
	compileFragment func(source, name, inputBinding string, inputType, outputType compiler.TypeDescriptor) (compiler.Expr, error),
	cli *generatedCLIProgram,
) (generated []generatedKernelStep, needs generatedPipelineNeeds, generationErr error) {
	nodes := flattenGeneratedPipe(expr)
	if len(nodes) == 0 {
		return nil, generatedPipelineNeeds{}, errors.New("precompiled build requires a top-level action pipeline")
	}
	steps := make([]generatedKernelStep, len(nodes))
	state := generatedLoweringState{
		expressionNames: generatedExpressionBindingNames(expr),
		functions:       make(map[string]flowprojection.FunctionDefinition),
		resolver:        resolver,
		pipelines:       pipelines,
		pipelineSchemas: pipelineSchemas,
		meta:            meta,
		pipelineStack:   make(map[string]struct{}),
		compileFragment: compileFragment,
		cli:             cli,
		pipelineHelpers: make(map[string]string),
	}
	for _, function := range functionSet.Definitions() {
		state.functions[function.Name] = function
	}
	if streamExpression, handled, err := generatedStreamPipeExpression(nodes, sourceName, schemas, &state); handled || err != nil {
		if err != nil {
			return nil, generatedPipelineNeeds{}, err
		}
		steps = []generatedKernelStep{{name: generatedStepName(expr), actionExpr: streamExpression}}
	} else {
		for i, node := range nodes {
			actionExpr, err := generatedExpressionAction(node, sourceName, schemas, &state)
			if err != nil {
				return nil, generatedPipelineNeeds{}, err
			}
			steps[i] = generatedKernelStep{name: generatedStepName(node), actionExpr: actionExpr}
		}
	}
	eventRoutes, err := generatedEventRoutes(sourceName, schemas, &state)
	if err != nil {
		return nil, generatedPipelineNeeds{}, err
	}
	return steps, generatedPipelineNeeds{
		schemaRuntime:   state.needsSchemaRuntime,
		math:            state.needsMath,
		time:            state.needsTime,
		context:         state.needsContext,
		schemaRegistry:  state.needsSchemaRegistry,
		each:            state.needsEach,
		flowruntime:     state.needsFlowruntime,
		eventRoutes:     eventRoutes,
		pipelineHelpers: state.pipelineHelperOrder,
	}, nil
}

// generatedCommandPipelineTargets lowers every command-target pipeline into a
// standalone action. This path intentionally does not lower the top-level AST:
// command-based programs commonly end in a transport listener whose routing is
// replaced by the static dispatcher emitted for the same command declarations.
func generatedCommandPipelineTargets(
	sourceName string,
	schemas map[string]schemaruntime.Schema,
	functionSet *flowprojection.FunctionSet,
	resolver compiler.CapabilityResolver,
	pipelines map[string]generatedPipelineDefinition,
	pipelineSchemas map[string]flowschema.Schema,
	meta map[string]any,
	compileFragment func(source, name, inputBinding string, inputType, outputType compiler.TypeDescriptor) (compiler.Expr, error),
	cli *generatedCLIProgram,
) (targets []generatedCommandTarget, needs generatedPipelineNeeds, generationErr error) {
	state := generatedLoweringState{
		expressionNames: make(map[string]struct{}),
		functions:       make(map[string]flowprojection.FunctionDefinition),
		resolver:        resolver,
		pipelines:       pipelines,
		pipelineSchemas: pipelineSchemas,
		meta:            meta,
		pipelineStack:   make(map[string]struct{}),
		compileFragment: compileFragment,
		cli:             cli,
		pipelineHelpers: make(map[string]string),
	}
	for _, function := range functionSet.Definitions() {
		state.functions[function.Name] = function
	}
	for commandIndex := range cli.Commands {
		command := &cli.Commands[commandIndex]
		definition, exists := pipelines[command.PipelineName]
		if !exists {
			return nil, generatedPipelineNeeds{}, compiler.SourceError(command.Position,
				"precompiled CLI command %q targets unknown pipeline %q", command.Name, command.PipelineName)
		}
		position := definition.Position
		if position.File == "" {
			position.File = sourceName
		}
		state.cliCommand = command
		expression, err := generatedPipelineDefinitionActionExpression(definition, sourceName, schemas, &state, position)
		state.cliCommand = nil
		if err != nil {
			return nil, generatedPipelineNeeds{}, err
		}
		targets = append(targets, generatedCommandTarget{
			CommandName:  command.Name,
			PipelineName: definition.CanonicalName,
			HasSchema:    command.HasSchema,
			ActionExpr:   expression,
		})
	}
	eventRoutes, err := generatedEventRoutes(sourceName, schemas, &state)
	if err != nil {
		return nil, generatedPipelineNeeds{}, err
	}
	return targets, generatedPipelineNeeds{
		schemaRuntime:   state.needsSchemaRuntime,
		math:            state.needsMath,
		time:            state.needsTime,
		context:         state.needsContext,
		schemaRegistry:  state.needsSchemaRegistry,
		each:            state.needsEach,
		flowruntime:     state.needsFlowruntime,
		eventRoutes:     eventRoutes,
		pipelineHelpers: state.pipelineHelperOrder,
	}, nil
}

type generatedPipelineNeeds struct {
	schemaRuntime   bool
	math            bool
	time            bool
	context         bool
	schemaRegistry  bool
	each            bool
	flowruntime     bool
	eventRoutes     []generatedEventRoute
	pipelineHelpers []string
}

type generatedEventRoute struct {
	EventName      string
	SinkName       string
	PipelineAction string
}

func generatedExpressionBindingNames(root compiler.Expr) map[string]struct{} {
	names := make(map[string]struct{})
	var visit func(compiler.Expr)
	visit = func(current compiler.Expr) {
		if current == nil {
			return
		}
		if binding, ok := current.(*compiler.BindingExpr); ok && binding.Name != "" {
			names[binding.Name] = struct{}{}
		}
		for _, child := range current.Children() {
			visit(child)
		}
	}
	visit(root)
	return names
}

type generatedLoweringState struct {
	needsSchemaRuntime  bool
	needsMath           bool
	needsTime           bool
	needsContext        bool
	needsSchemaRegistry bool
	needsEach           bool
	needsFlowruntime    bool
	expressionNames     map[string]struct{}
	functions           map[string]flowprojection.FunctionDefinition
	resolver            compiler.CapabilityResolver
	pipelines           map[string]generatedPipelineDefinition
	pipelineSchemas     map[string]flowschema.Schema
	meta                map[string]any
	pipelineStack       map[string]struct{}
	compileFragment     func(source, name, inputBinding string, inputType, outputType compiler.TypeDescriptor) (compiler.Expr, error)
	inheritedModifiers  []generatedModifierInstruction
	pipelineInputNames  map[string]struct{}
	pipelineNamespace   string
	cli                 *generatedCLIProgram
	cliCommand          *generatedCLICommand
	pipelineHelpers     map[string]string
	pipelineHelperOrder []string
}

type generatedPipelineDefinition struct {
	CanonicalName string
	Namespace     string
	Source        string
	Modifiers     []string
	Position      compiler.Position
	Signature     compiler.PipelineSignature
	HasSignature  bool
	Quoted        []bool
}

func generatedPipelinesFromMeta(meta map[string]any) map[string]generatedPipelineDefinition {
	result := make(map[string]generatedPipelineDefinition)
	var collect func(map[string]any, string)
	collect = func(current map[string]any, namespace string) {
		raw, _ := current["pipelines"].(map[string]string)
		modifiers, _ := current["pipeline_modifiers"].(map[string][]string)
		positions, _ := current["pipeline_declaration_positions"].(map[string]compiler.Position)
		quotedModifiers, _ := current["pipeline_modifier_quoted"].(map[string][]bool)
		signatures := make(map[string]compiler.PipelineSignature)
		for _, signature := range compiler.PipelineSignaturesFromMap(current) {
			signatures[signature.Name] = signature
		}
		for name, body := range raw {
			canonical := name
			if !strings.Contains(canonical, ".") {
				canonical = "pipeline." + canonical
			}
			mounted := canonical
			if namespace != "" {
				mounted = namespace + canonical
			}
			signature, hasSignature := signatures[canonical]
			if !hasSignature {
				signature, hasSignature = signatures[name]
			}
			result[mounted] = generatedPipelineDefinition{
				CanonicalName: mounted,
				Namespace:     namespace,
				Source:        body,
				Modifiers:     append([]string(nil), modifiers[name]...),
				Position:      positions[name],
				Signature:     signature,
				HasSignature:  hasSignature,
				Quoted:        append([]bool(nil), quotedModifiers[name]...),
			}
		}
		for _, imported := range compiler.SourceImports(current) {
			if imported.Source == nil {
				continue
			}
			collect(imported.Source.MetadataReadOnly(), namespace+imported.Namespace+".")
		}
	}
	collect(meta, "")
	return result
}

type generatedModifierInstruction struct {
	Name         string
	StringValue  string
	StringValues []string
	// Callsite is the stable logical identity of the atom these modifiers
	// were lowered from ("<pos>|<atom name>"), stamped by
	// generatedModifierInstructionsForAtom and emitted verbatim into the
	// generated modifier literal. Only :idempotent consumes it.
	Callsite                 string
	IntValue                 int
	Int32Value               int32
	DurationNanos            int64
	RetryBackoff             string
	RetryMinBackoffNanos     int64
	RetryMaxBackoffNanos     int64
	RetryAll                 bool
	CircuitFailureThreshold  int
	CircuitResetTimeoutNanos int64
	// Idempotency knobs from ":idempotent(ttl=..., lease=...,
	// flight=..., flights=...)"; zero means kernel default and is
	// omitted from the emitted literal.
	IdempotencyTTLNanos             int64
	IdempotencyLeaseTTLNanos        int64
	IdempotencyFlightTimeoutNanos   int64
	IdempotencyMaxConcurrentFlights int
	// LockTTLNanos carries the optional ":exclusive(ttl=...)/
	// :leader(ttl=...)" lease TTL; zero means
	// compiler.DefaultLockTTL and is omitted from the emitted
	// literal (the generated runner resolves the default).
	LockTTLNanos int64
}

func generatedModifierInstructionsForAtom(atom *compiler.Atom, meta map[string]any) ([]generatedModifierInstruction, error) {
	rawModifiers := atom.SourceModifiers
	values := atom.SourceModifierValues
	if rawModifiers == nil {
		rawModifiers = atom.Modifiers
		values = atom.ModifierValues
	}
	if len(values) < len(rawModifiers) {
		values = make([]compiler.ModifierValue, len(rawModifiers))
		for i, raw := range rawModifiers {
			values[i] = compiler.ModifierValue{Raw: raw}
		}
	}
	instructions, err := generatedModifierInstructionsFromValues(values, meta)
	if err != nil {
		return nil, err
	}
	// Stamp the atom's stable callsite identity (the source runner's
	// static step name) so generated :idempotent derives the same
	// canonical storage key as the source runner for the same .nflow
	// source (Step 4, A1). Every emission site inherits it from here.
	callsite := fmt.Sprintf("%s|%s", atom.Pos.String(), atom.Name)
	for i := range instructions {
		instructions[i].Callsite = callsite
	}
	return instructions, nil
}

func generatedModifierInstructionsForPipeline(definition generatedPipelineDefinition, meta map[string]any) ([]generatedModifierInstruction, error) {
	values := make([]compiler.ModifierValue, 0, len(definition.Modifiers))
	for i, raw := range definition.Modifiers {
		name := compiler.ModifierName(raw)
		if name == "cli" || name == "cli-root" {
			continue
		}
		quoted := i < len(definition.Quoted) && definition.Quoted[i]
		values = append(values, compiler.ModifierValue{Raw: raw, Quoted: quoted})
	}
	return generatedModifierInstructionsFromValues(values, meta)
}

func generatedModifierInstructionsFromValues(values []compiler.ModifierValue, meta map[string]any) ([]generatedModifierInstruction, error) {
	if len(values) == 0 {
		return nil, nil
	}
	settings, err := generatedResilienceSettingsFromMeta(meta)
	if err != nil {
		return nil, err
	}
	instructions := make([]generatedModifierInstruction, 0, len(values))
	for _, value := range values {
		raw := value.Raw
		name, rawValue, hasValue := strings.Cut(raw, "=")
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, errors.New("modifier has an empty name")
		}
		if hasValue && !value.Quoted {
			if strings.HasPrefix(rawValue, "@") {
				rawValue = generatedResolveConfigModifierValue(meta, rawValue)
			}
			if value.Typed {
				rawValue = generatedModifierNativeText(value.Value)
			} else if symbol, ok := generatedResolveSymbolDeclaration(meta, rawValue); ok {
				if typed, isTyped := symbol.(compiler.TypedSymbolValue); isTyped {
					rawValue = generatedModifierNativeText(typed.Value)
				} else {
					rawValue = fmt.Sprint(symbol)
				}
			}
		}
		instruction, err := generatedParseModifierInstruction(name, rawValue, value.Params, settings)
		if err != nil {
			return nil, err
		}
		instructions = append(instructions, instruction)
	}
	return instructions, nil
}

func generatedResolveSymbolDeclaration(meta map[string]any, reference string) (any, bool) {
	namespace, member, ok := strings.Cut(reference, ".")
	if !ok || namespace == "" || member == "" {
		return nil, false
	}
	if local, exists := compiler.SymbolsFromMeta(meta)[namespace]; exists {
		return maputil.LookupPath(local.Symbols, member)
	}
	return compiler.LookupSymbol(namespace, member)
}

func generatedResolveConfigModifierValue(meta map[string]any, value string) string {
	if left, right, ok := strings.Cut(value, "??"); ok {
		if resolved := generatedResolveConfigModifierValue(meta, strings.TrimSpace(left)); resolved != "" {
			return resolved
		}
		return strings.Trim(strings.TrimSpace(right), `"'`)
	}
	if key, ok := strings.CutPrefix(value, "@config."); ok {
		cfg, _ := meta["config"].(map[string]string)
		return cfg[key]
	}
	return value
}

func generatedModifierNativeText(value any) string {
	if duration, ok := value.(time.Duration); ok {
		return duration.String()
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// generatedParseModifierInstruction parses one modifier value into
// its generated instruction form. The dispatch is driven by the SSOT
// descriptor table in compiler: kind selects the parse, the
// descriptor-specific validation is shared with the source path, and
// the retry/circuit descriptors additionally carry the
// host-configured policy filled from @require options. A modifier
// absent from the descriptor table is rejected with the embedded-mode
// hint, exactly as before.
func generatedParseModifierInstruction(name, raw string, params map[string]string, settings generatedResilienceSettings) (generatedModifierInstruction, error) {
	instruction := generatedModifierInstruction{Name: name}
	descriptor, ok := compiler.ModifierDescriptorByName(name)
	if !ok {
		return instruction, fmt.Errorf("precompiled build does not yet support modifier :%s; use nflow build --embedded", name)
	}
	if err := compiler.ValidateModifierDescriptorValue(name, raw); err != nil {
		return instruction, fmt.Errorf("modifier :%s: %w", name, err)
	}
	// Parenthesized parameters are validated through the same SSOT
	// parsers the source path uses, and rejected for modifiers that
	// do not accept them — the precompiled path must never silently
	// drop a ":name(k=v)" parameter the source path would honor.
	if err := compiler.ValidateModifierParams(name, params); err != nil {
		return instruction, fmt.Errorf("modifier :%s: %w", name, err)
	}
	switch descriptor.Kind {
	case compiler.ModifierKindDuration:
		duration, err := compiler.ParseModifierDuration(name, raw)
		if err != nil {
			return instruction, fmt.Errorf("modifier :%s: %w", name, err)
		}
		instruction.DurationNanos = int64(duration)
	case compiler.ModifierKindFlag:
		if err := generatedParseFlagModifier(name, raw, params, &instruction); err != nil {
			return instruction, err
		}
	case compiler.ModifierKindStringList:
		if err := generatedParseStringListModifier(name, raw, &instruction); err != nil {
			return instruction, err
		}
	case compiler.ModifierKindInt:
		if err := generatedParseIntModifier(name, raw, descriptor, settings, &instruction); err != nil {
			return instruction, err
		}
	case compiler.ModifierKindInt32:
		limit, err := compiler.ParseModifierConcurrency(raw)
		if err != nil {
			return instruction, fmt.Errorf("modifier :%s: %w", name, err)
		}
		instruction.Int32Value = limit
	case compiler.ModifierKindJSON:
		var parsed any
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			return instruction, fmt.Errorf("modifier :example: decode JSON: %w", err)
		}
		instruction.StringValue = raw
	case compiler.ModifierKindString:
		if err := generatedParseStringModifier(raw, params, descriptor, settings, &instruction); err != nil {
			return instruction, err
		}
	case compiler.ModifierKindAny, compiler.ModifierKindInt64, compiler.ModifierKindFloat64:
		// No built-in descriptor uses these kinds; keep the switch
		// exhaustive so a future descriptor kind cannot silently
		// fall through to an empty instruction.
		return instruction, fmt.Errorf("precompiled build does not yet support modifier :%s; use nflow build --embedded", name)
	default:
		return instruction, fmt.Errorf("precompiled build does not yet support modifier :%s; use nflow build --embedded", name)
	}
	return instruction, nil
}

// generatedParseFlagModifier validates a bare flag modifier and folds
// any ":idempotent(...)" knobs or ":exclusive(ttl=...)"/
// ":leader(ttl=...)" lock TTL into the instruction.
func generatedParseFlagModifier(name, raw string, params map[string]string, instruction *generatedModifierInstruction) error {
	if raw != "" {
		return fmt.Errorf("modifier :%s: flag does not take a value, got %q", name, raw)
	}
	if name == "idempotent" {
		return generatedIdempotencyKnobs(name, params, instruction)
	}
	if name == compiler.ModifierExclusive || name == compiler.ModifierLeader {
		return generatedLockTTL(name, params, instruction)
	}
	return nil
}

// generatedLockTTL folds the validated lock parameters into the
// instruction. An explicit ttl is emitted; the bare flag keeps
// zero, which the generated runner resolves to
// compiler.DefaultLockTTL — the same default the source advisor
// applies.
func generatedLockTTL(name string, params map[string]string, instruction *generatedModifierInstruction) error {
	ttl, err := compiler.ParseModifierLockTTL(params)
	if err != nil {
		return fmt.Errorf("modifier :%s: %w", name, err)
	}
	if len(params) > 0 {
		instruction.LockTTLNanos = int64(ttl)
	}
	return nil
}

// generatedParseStringListModifier splits a comma-separated modifier
// value, rejecting an empty list.
func generatedParseStringListModifier(name, raw string, instruction *generatedModifierInstruction) error {
	items := compiler.SplitListModifierValue(raw)
	if len(items) == 0 {
		return fmt.Errorf("modifier :%s: expected at least one value", name)
	}
	instruction.StringValues = items
	return nil
}

// generatedIdempotencyKnobs folds validated ":idempotent(ttl=..., lease=...)"
// parameters into the generated instruction. Zero fields keep the
// kernel defaults, exactly like the bare flag on the source path.
func generatedIdempotencyKnobs(name string, params map[string]string, instruction *generatedModifierInstruction) error {
	knobs, err := compiler.ParseModifierIdempotencyKnobs(params)
	if err != nil {
		return fmt.Errorf("modifier :%s: %w", name, err)
	}
	instruction.IdempotencyTTLNanos = int64(knobs.TTL)
	instruction.IdempotencyLeaseTTLNanos = int64(knobs.LeaseTTL)
	instruction.IdempotencyFlightTimeoutNanos = int64(knobs.FlightTimeout)
	instruction.IdempotencyMaxConcurrentFlights = knobs.MaxConcurrentFlights
	return nil
}

func generatedParseIntModifier(name, raw string, descriptor compiler.ModifierDescriptor, settings generatedResilienceSettings, instruction *generatedModifierInstruction) error {
	if descriptor.GeneratedRetry {
		retries, explicit, err := compiler.ParseModifierRetryCount(raw)
		if err != nil {
			return fmt.Errorf("modifier :%s: %w", name, err)
		}
		if !explicit {
			retries = settings.retryDefaultMax
		}
		instruction.IntValue = retries
		instruction.RetryBackoff = settings.retryBackoff
		instruction.RetryMinBackoffNanos = int64(settings.retryMinBackoff)
		instruction.RetryMaxBackoffNanos = int64(settings.retryMaxBackoff)
		instruction.RetryAll = settings.retryAll
		return nil
	}
	if name == "rate_limit" {
		value, err := compiler.ParseModifierRateLimit(raw)
		if err != nil {
			return fmt.Errorf("modifier :%s: %w", name, err)
		}
		instruction.IntValue = value
		return nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("modifier :%s: parse int: %w", name, err)
	}
	instruction.IntValue = value
	return nil
}

func generatedParseStringModifier(raw string, params map[string]string, descriptor compiler.ModifierDescriptor, settings generatedResilienceSettings, instruction *generatedModifierInstruction) error {
	if descriptor.GeneratedCircuit {
		instruction.StringValue = strings.TrimSpace(raw)
		instruction.CircuitFailureThreshold = settings.breakerFailureThreshold
		instruction.CircuitResetTimeoutNanos = int64(settings.breakerResetTimeout)
		// Explicit DSL parameters (":circuit_breaker(threshold=3,
		// reset=10s)") override the @require-configured settings
		// field by field; omitted fields keep the settings, exactly
		// like the resilience advisor on the source path.
		breakerParams, err := compiler.ParseModifierCircuitBreakerParams(params)
		if err != nil {
			return fmt.Errorf("modifier :%s: %w", descriptor.Name, err)
		}
		if breakerParams.ThresholdExplicit {
			instruction.CircuitFailureThreshold = breakerParams.Threshold
		}
		if breakerParams.ResetExplicit {
			instruction.CircuitResetTimeoutNanos = int64(breakerParams.ResetTimeout)
		}
		return nil
	}
	instruction.StringValue = raw
	return nil
}

func generatedModifierInstructionsExpression(instructions []generatedModifierInstruction) string {
	if len(instructions) == 0 {
		return "nil"
	}
	var source strings.Builder
	source.WriteString("[]runner.GeneratedModifier{")
	for i := range instructions {
		source.WriteString(generatedModifierInstructionExpression(&instructions[i]))
	}
	source.WriteString("}")
	return source.String()
}

func generatedModifierInstructionExpression(instruction *generatedModifierInstruction) string {
	var source strings.Builder
	source.WriteString("runner.GeneratedModifier{Name:")
	source.WriteString(strconv.Quote(instruction.Name))
	if instruction.Callsite != "" {
		fmt.Fprintf(&source, ",Callsite:%s", strconv.Quote(instruction.Callsite))
	}
	if instruction.StringValue != "" {
		fmt.Fprintf(&source, ",StringValue:%s", strconv.Quote(instruction.StringValue))
	}
	if len(instruction.StringValues) != 0 {
		source.WriteString(",StringValues:[]string{")
		for _, value := range instruction.StringValues {
			source.WriteString(strconv.Quote(value))
			source.WriteByte(',')
		}
		source.WriteString("}")
	}
	if instruction.IntValue != 0 {
		fmt.Fprintf(&source, ",IntValue:%d", instruction.IntValue)
	}
	if instruction.Int32Value != 0 {
		fmt.Fprintf(&source, ",Int32Value:%d", instruction.Int32Value)
	}
	if instruction.DurationNanos != 0 {
		fmt.Fprintf(&source, ",DurationNanos:%d", instruction.DurationNanos)
	}
	if instruction.RetryBackoff != "" {
		fmt.Fprintf(&source, ",RetryBackoff:%s", strconv.Quote(instruction.RetryBackoff))
	}
	if instruction.RetryMinBackoffNanos != 0 {
		fmt.Fprintf(&source, ",RetryMinBackoffNanos:%d", instruction.RetryMinBackoffNanos)
	}
	if instruction.RetryMaxBackoffNanos != 0 {
		fmt.Fprintf(&source, ",RetryMaxBackoffNanos:%d", instruction.RetryMaxBackoffNanos)
	}
	if instruction.RetryAll {
		source.WriteString(",RetryAll:true")
	}
	if instruction.CircuitFailureThreshold != 0 {
		fmt.Fprintf(&source, ",CircuitFailureThreshold:%d", instruction.CircuitFailureThreshold)
	}
	if instruction.CircuitResetTimeoutNanos != 0 {
		fmt.Fprintf(&source, ",CircuitResetTimeoutNanos:%d", instruction.CircuitResetTimeoutNanos)
	}
	if instruction.IdempotencyTTLNanos != 0 {
		fmt.Fprintf(&source, ",IdempotencyTTLNanos:%d", instruction.IdempotencyTTLNanos)
	}
	if instruction.IdempotencyLeaseTTLNanos != 0 {
		fmt.Fprintf(&source, ",IdempotencyLeaseTTLNanos:%d", instruction.IdempotencyLeaseTTLNanos)
	}
	if instruction.IdempotencyFlightTimeoutNanos != 0 {
		fmt.Fprintf(&source, ",IdempotencyFlightTimeoutNanos:%d", instruction.IdempotencyFlightTimeoutNanos)
	}
	if instruction.IdempotencyMaxConcurrentFlights != 0 {
		fmt.Fprintf(&source, ",IdempotencyMaxConcurrentFlights:%d", instruction.IdempotencyMaxConcurrentFlights)
	}
	if instruction.LockTTLNanos != 0 {
		fmt.Fprintf(&source, ",LockTTLNanos:%d", instruction.LockTTLNanos)
	}
	source.WriteString("},")
	return source.String()
}

func generatedMergeModifierInstructions(inherited, local []generatedModifierInstruction) []generatedModifierInstruction {
	if len(inherited) == 0 {
		return local
	}
	localNames := make(map[string]struct{}, len(local))
	for i := range local {
		localNames[local[i].Name] = struct{}{}
	}
	merged := make([]generatedModifierInstruction, 0, len(inherited)+len(local))
	for i := range inherited {
		if _, overridden := localNames[inherited[i].Name]; overridden {
			continue
		}
		merged = append(merged, inherited[i])
	}
	return append(merged, local...)
}

// generatedModifierIsInheritable reads scope inheritance from the
// SSOT descriptor table.
func generatedModifierIsInheritable(name string) bool {
	descriptor, ok := compiler.ModifierDescriptorByName(name)
	return ok && descriptor.Inheritable
}

//nolint:gocyclo // Flat dispatch over the supported generated Flow expression nodes.
func generatedExpressionAction(
	expr compiler.Expr,
	sourceName string,
	schemas map[string]schemaruntime.Schema,
	state *generatedLoweringState,
) (string, error) {
	if raw, position, hasBindings, ok := flowprojection.GeneratedProjectionSource(expr); ok {
		var flowValues map[string]string
		if hasBindings {
			bindings, found := flowprojection.GeneratedProjectionSourceBindings(expr)
			if !found {
				return "", compiler.SourceError(position, "precompiled build cannot inspect embedded Flow values in @func projections; use nflow build --embedded")
			}
			flowValues = make(map[string]string, len(bindings))
			for _, binding := range bindings {
				actionCode, err := generatedExpressionAction(binding.Node, sourceName, schemas, state)
				if err != nil {
					return "", err
				}
				flowValues[binding.Name] = actionCode
			}
		}
		return generatedProjectionExpressionWithValues(&compiler.ProjectionExpr{Raw: raw, Pos: position}, sourceName, state, flowValues)
	}
	switch node := expr.(type) {
	case *flowmatch.Expr:
		return generatedMatchActionExpression(node, sourceName, schemas, state)
	case *compiler.Atom:
		actionName := generatedNamespacedActionName(node.Name, state.pipelineNamespace)
		if definition, ok := state.pipelines[actionName]; ok {
			return generatedPipelineCallActionExpression(node, definition, sourceName, schemas, state)
		}
		if definition, ok := state.pipelines[node.Name]; ok {
			return generatedPipelineCallActionExpression(node, definition, sourceName, schemas, state)
		}
		if actionName != node.Name {
			copied := *node
			copied.Name = actionName
			return generatedAtomActionExpression(&copied, sourceName, schemas, state)
		}
		return generatedAtomActionExpression(node, sourceName, schemas, state)
	case *compiler.DecoratedExpr:
		inner, err := generatedExpressionAction(node.Inner, sourceName, schemas, state)
		if err != nil {
			return "", err
		}
		values := node.ModifierValues
		if len(values) < len(node.Modifiers) {
			values = make([]compiler.ModifierValue, len(node.Modifiers))
			for i, raw := range node.Modifiers {
				values[i] = compiler.ModifierValue{Raw: raw}
			}
		}
		modifiers, err := generatedModifierInstructionsFromValues(values, state.meta)
		if err != nil {
			return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot lower modifiers: %v; use nflow build --embedded", err)
		}
		// Decorated expressions have no atom callsite of their own; the
		// position is the stable identity available here, matching the
		// source runner's Pos.String() for the same construct.
		callsite := node.Pos.String() + "|"
		for i := range modifiers {
			modifiers[i].Callsite = callsite
		}
		if len(modifiers) == 0 {
			return inner, nil
		}
		return fmt.Sprintf("runner.NewGeneratedModifierActionWithRegistry(%s, %s, generatedCircuitBreakers)", inner, generatedModifierInstructionsExpression(modifiers)), nil
	case *compiler.LiteralExpr:
		return generatedLiteralActionExpression(node, sourceName)
	case *compiler.ProjectionExpr:
		return generatedProjectionActionExpression(node, sourceName, state)
	case *compiler.ValueExpr:
		return generatedValueActionExpression(node, sourceName, state)
	case *compiler.BindingExpr:
		return generatedBindingActionExpression(node, sourceName, schemas, state)
	case *compiler.FallbackExpr:
		return generatedFallbackActionExpression(node, sourceName, schemas, state)
	case *flowonerror.ErrorGuardExpr:
		return generatedErrorGuardActionExpression(node, sourceName, schemas, state)
	case *compiler.AssertExpr:
		return generatedInlineAssertActionExpression(node, sourceName, state)
	case *compiler.PipeExpr:
		return generatedPipeActionExpression(node, sourceName, schemas, state)
	case *compiler.LoopExpr:
		return generatedLoopActionExpression(node, sourceName, schemas, state)
	case *flowloop.EachExpr:
		return generatedEachActionExpression(node, sourceName, schemas, state)
	case *flowsyntax.LetExpr:
		return generatedLetActionExpression(node, sourceName, state)
	case *flowsyntax.RaceExpr:
		return generatedRaceActionExpression(node, sourceName, schemas, state)
	case *flowsyntax.IfExpr:
		return generatedIfActionExpression(node, sourceName, schemas, state)
	case *compiler.ConditionalExpr:
		return generatedConditionalActionExpression(node, sourceName, schemas, state)
	case *compiler.ParallelExpr:
		return generatedParallelActionExpression(node, sourceName, schemas, state)
	case *flowsyntax.NamedParallelExpr:
		return generatedNamedParallelActionExpression(node, sourceName, schemas, state)
	case *flowsyntax.SagaExpr:
		// Step 8 ships saga on the source path only. Precompiled
		// codegen for the saga block (step/compensation action
		// expressions plus journal wiring) is a follow-up; fail
		// loudly here instead of silently diverging.
		return "", compiler.SourceError(generatedExpressionPosition(expr, sourceName), "precompiled build does not yet support saga blocks; run the source or use nflow build --embedded")
	default:
		return "", compiler.SourceError(generatedExpressionPosition(expr, sourceName), "precompiled build does not yet support Flow expression node %T; use nflow build --embedded", expr)
	}
}

func generatedPipelineCallActionExpression(
	node *compiler.Atom,
	definition generatedPipelineDefinition,
	sourceName string,
	schemas map[string]schemaruntime.Schema,
	state *generatedLoweringState,
) (string, error) {
	position := generatedExpressionPosition(node, sourceName)
	if node.DirectInput != nil {
		return "", compiler.SourceError(position, "precompiled build does not yet support direct input on @pipeline call %q; use nflow build --embedded", definition.CanonicalName)
	}
	hasExplicitArguments := node.HasArgumentObject || len(node.Params) != 0 || len(node.ParamValues) != 0 || len(node.Args) != 0 || len(node.ArgSpreads) != 0 || node.NamedPipelineArgs
	callModifiers, err := generatedModifierInstructionsForAtom(node, state.meta)
	if err != nil {
		return "", compiler.SourceError(position, "precompiled build cannot lower modifiers on @pipeline call %q: %v; use nflow build --embedded", definition.CanonicalName, err)
	}
	expression, err := generatedPipelineDefinitionActionExpression(definition, sourceName, schemas, state, position)
	if err != nil {
		return "", err
	}
	if hasExplicitArguments {
		factory, err := generatedDynamicArgumentsFactory(node, sourceName, state)
		if err != nil {
			return "", err
		}
		expression = fmt.Sprintf("runner.NewGeneratedExplicitPayloadAction(%s, %s, %s)", expression, generatedPosition(position, sourceName), factory)
	}
	if len(callModifiers) != 0 {
		expression = fmt.Sprintf("runner.NewGeneratedModifierActionWithRegistry(%s, %s, generatedCircuitBreakers)", expression, generatedModifierInstructionsExpression(callModifiers))
	}
	return expression, nil
}

// generatedPipelineDefinitionActionExpression lowers one pipeline declaration
// body with its modifiers and typed schema boundaries. It is shared by normal
// @pipeline calls and by the static command dispatcher's root targets.
func generatedPipelineDefinitionActionExpression(
	definition generatedPipelineDefinition,
	sourceName string,
	schemas map[string]schemaruntime.Schema,
	state *generatedLoweringState,
	position compiler.Position,
) (string, error) {
	pipelineModifiers, err := generatedModifierInstructionsForPipeline(definition, state.meta)
	if err != nil {
		return "", compiler.SourceError(position, "precompiled build cannot lower modifiers on @pipeline %q: %v; use nflow build --embedded", definition.CanonicalName, err)
	}
	var inheritedModifiers, wrapperModifiers []generatedModifierInstruction
	for i := range pipelineModifiers {
		modifier := &pipelineModifiers[i]
		if generatedModifierIsInheritable(modifier.Name) {
			inheritedModifiers = append(inheritedModifiers, *modifier)
		} else {
			wrapperModifiers = append(wrapperModifiers, *modifier)
		}
	}
	if _, visiting := state.pipelineStack[definition.CanonicalName]; visiting {
		return "", compiler.SourceError(position, "precompiled build cannot lower recursive @pipeline %q; use nflow build --embedded", definition.CanonicalName)
	}
	if state.compileFragment == nil {
		return "", compiler.SourceError(position, "precompiled build cannot compile @pipeline %q without a fragment compiler; use nflow build --embedded", definition.CanonicalName)
	}
	fragmentSource := definition.Source
	if definition.Namespace != "" {
		fragmentSource = generatedPrefixImportedPipelineSource(fragmentSource, definition.Namespace, state.functions)
	}
	inputType, err := flowpipeline.InputDescriptor(
		state.pipelineSchemas,
		definition.CanonicalName,
		definition.Namespace,
		definition.Signature.Input,
	)
	if err != nil {
		return "", compiler.SourceError(position, "precompiled build cannot lower @pipeline %q input type: %v", definition.CanonicalName, err)
	}
	outputType, err := flowpipeline.OutputDescriptor(
		state.pipelineSchemas,
		definition.CanonicalName,
		definition.Namespace,
		definition.Signature.Output,
	)
	if err != nil {
		return "", compiler.SourceError(position, "precompiled build cannot lower @pipeline %q output type: %v", definition.CanonicalName, err)
	}
	bodyAST, err := state.compileFragment(fragmentSource, definition.CanonicalName, definition.Signature.InputName, inputType, outputType)
	if err != nil {
		return "", compiler.SourceError(position, "precompiled build cannot compile @pipeline %q: %v; use nflow build --embedded", definition.CanonicalName, err)
	}
	state.pipelineStack[definition.CanonicalName] = struct{}{}
	defer delete(state.pipelineStack, definition.CanonicalName)
	previousExpressionNames := state.expressionNames
	previousInheritedModifiers := state.inheritedModifiers
	previousPipelineInputNames := state.pipelineInputNames
	previousPipelineNamespace := state.pipelineNamespace
	state.expressionNames = generatedExpressionBindingNames(bodyAST)
	state.pipelineNamespace = definition.Namespace
	state.pipelineInputNames = nil
	if definition.Signature.InputName != "" {
		state.pipelineInputNames = map[string]struct{}{definition.Signature.InputName: {}}
	}
	if len(inheritedModifiers) != 0 {
		combined := make([]generatedModifierInstruction, 0, len(previousInheritedModifiers)+len(inheritedModifiers))
		combined = append(combined, previousInheritedModifiers...)
		combined = append(combined, inheritedModifiers...)
		state.inheritedModifiers = combined
	}
	inner, err := generatedExpressionAction(bodyAST, sourceName, schemas, state)
	state.expressionNames = previousExpressionNames
	state.inheritedModifiers = previousInheritedModifiers
	state.pipelineInputNames = previousPipelineInputNames
	state.pipelineNamespace = previousPipelineNamespace
	if err != nil {
		return "", err
	}
	if len(inheritedModifiers) != 0 && !generatedExpressionContainsAtom(bodyAST) {
		inner = fmt.Sprintf("runner.NewGeneratedModifierActionWithRegistry(%s, %s, generatedCircuitBreakers)", inner, generatedModifierInstructionsExpression(inheritedModifiers))
	}
	if len(wrapperModifiers) != 0 {
		inner = fmt.Sprintf("runner.NewGeneratedModifierActionWithRegistry(%s, %s, generatedCircuitBreakers)", inner, generatedModifierInstructionsExpression(wrapperModifiers))
	}
	options, err := generatedPipelineOptionsExpression(position, definition, schemas, state)
	if err != nil {
		return "", err
	}
	const positionPlaceholder = "__generatedPipelinePosition__"
	baseTemplate := fmt.Sprintf("runner.NewGeneratedPipeline(%s, %s, %s, %s)",
		strconv.Quote(definition.CanonicalName), positionPlaceholder, inner, options)
	positionExpression := generatedPosition(position, sourceName)
	var expression string
	if helper, exists := state.pipelineHelpers[baseTemplate]; exists {
		expression = helper + "(" + positionExpression + ")"
	} else {
		helper := fmt.Sprintf("generatedPipelineActionHelper%d", len(state.pipelineHelperOrder))
		state.pipelineHelpers[baseTemplate] = helper
		state.pipelineHelperOrder = append(state.pipelineHelperOrder, fmt.Sprintf(
			"func %s(sourcePosition runner.GeneratedPosition) action.AnyAction {\n\treturn %s\n}",
			helper, strings.Replace(baseTemplate, positionPlaceholder, "sourcePosition", 1),
		))
		expression = helper + "(" + positionExpression + ")"
	}
	return expression, nil
}

func generatedNamespacedActionName(name, namespace string) string {
	if namespace == "" || strings.HasPrefix(name, namespace) {
		return name
	}
	if strings.HasPrefix(name, "go.") || strings.Contains(name, ".go.") ||
		strings.HasPrefix(name, "pipeline.") || strings.Contains(name, ".pipeline.") {
		return namespace + name
	}
	return name
}

//nolint:gocyclo // Lexically scans literals, comments, and dotted action chains.
func generatedPrefixImportedPipelineSource(source, namespace string, functions map[string]flowprojection.FunctionDefinition) string {
	if source == "" || namespace == "" {
		return source
	}
	if rewritten, err := compiler.RewriteInterpolatedStrings(source); err == nil {
		source = rewritten
	}
	var out strings.Builder
	out.Grow(len(source) + 16)
	for i := 0; i < len(source); {
		current := source[i]
		if current == '"' || current == '\'' || current == '`' {
			quote := current
			out.WriteByte(current)
			i++
			for i < len(source) {
				ch := source[i]
				out.WriteByte(ch)
				i++
				if ch == '\\' && quote != '`' && i < len(source) {
					out.WriteByte(source[i])
					i++
					continue
				}
				if ch == quote {
					break
				}
			}
			continue
		}
		if current == '/' && i+1 < len(source) && source[i+1] == '/' {
			for i < len(source) && source[i] != '\n' {
				out.WriteByte(source[i])
				i++
			}
			continue
		}
		if current == '/' && i+1 < len(source) && source[i+1] == '*' {
			out.WriteString("/*")
			i += 2
			for i < len(source) {
				if i+1 < len(source) && source[i] == '*' && source[i+1] == '/' {
					out.WriteString("*/")
					i += 2
					break
				}
				out.WriteByte(source[i])
				i++
			}
			continue
		}
		if current == '#' && (i == 0 || source[i-1] == '\n' || source[i-1] == '\r') {
			for i < len(source) && source[i] != '\n' {
				out.WriteByte(source[i])
				i++
			}
			continue
		}
		if identifier.IsStartByte(current) {
			start := i
			i++
			for i < len(source) && identifier.IsContinueByte(source[i]) {
				i++
			}
			end := i
			for end < len(source) && source[end] == '.' && end+1 < len(source) && identifier.IsStartByte(source[end+1]) {
				end++
				for end < len(source) && identifier.IsContinueByte(source[end]) {
					end++
				}
			}
			chain := source[start:end]
			if generatedImportedActionChain(chain, namespace, functions) {
				out.WriteString(namespace)
			}
			out.WriteString(chain)
			i = end
			continue
		}
		out.WriteByte(current)
		i++
	}
	return out.String()
}

func generatedImportedActionChain(chain, namespace string, functions map[string]flowprojection.FunctionDefinition) bool {
	if strings.HasPrefix(chain, namespace) {
		return false
	}
	if _, exists := functions[namespace+chain]; exists {
		return true
	}
	segments := strings.Split(chain, ".")
	if len(segments) < 2 {
		return false
	}
	for _, segment := range segments {
		if segment == "go" || segment == pipelineExtensionName {
			return true
		}
	}
	return false
}

func generatedExpressionContainsAtom(expr compiler.Expr) bool {
	if expr == nil {
		return false
	}
	if _, ok := expr.(*compiler.Atom); ok {
		return true
	}
	return slices.ContainsFunc(expr.Children(), generatedExpressionContainsAtom)
}

func generatedPipelineOptionsExpression(
	position compiler.Position,
	definition generatedPipelineDefinition,
	schemas map[string]schemaruntime.Schema,
	state *generatedLoweringState,
) (string, error) {
	if !definition.HasSignature {
		return "runner.GeneratedPipelineOptions{}", nil
	}
	signature := definition.Signature
	var options strings.Builder
	options.WriteString("runner.GeneratedPipelineOptions{")
	if signature.InputName != "" {
		fmt.Fprintf(&options, "InputName:%s,", strconv.Quote(signature.InputName))
	}
	if err := appendGeneratedPipelineBoundaryOptions(
		&options,
		position,
		definition.CanonicalName,
		"Request",
		signature.Input,
		definition.Namespace,
		schemas,
		state,
	); err != nil {
		return "", err
	}
	if err := appendGeneratedPipelineBoundaryOptions(
		&options,
		position,
		definition.CanonicalName,
		"Response",
		signature.Output,
		definition.Namespace,
		schemas,
		state,
	); err != nil {
		return "", err
	}
	options.WriteString("}")
	return options.String(), nil
}

func appendGeneratedPipelineBoundaryOptions(
	options *strings.Builder,
	position compiler.Position,
	pipelineName string,
	boundary string,
	selection compiler.PipelineSchemaSelection,
	namespace string,
	schemas map[string]schemaruntime.Schema,
	state *generatedLoweringState,
) error {
	if selection.Name == "" {
		return nil
	}
	selectionName := selection.Name
	if namespace != "" && !isGeneratedSchemaScalarTypeName(selectionName) {
		qualified := namespace + selectionName
		if _, exists := schemas[qualified]; exists {
			selectionName = qualified
		} else if _, exists := state.pipelineSchemas[qualified]; exists {
			selectionName = qualified
		}
	}
	fmt.Fprintf(options, "%sArray:%t,%sStrict:%t,",
		boundary, selection.Array, boundary, selection.Strict)
	if _, exists := schemas[selectionName]; !exists {
		sourceSchema, declared := state.pipelineSchemas[selectionName]
		if !declared {
			if selection.Array && isGeneratedSchemaScalarTypeName(selectionName) {
				fmt.Fprintf(options, "%sItemType:%s,", boundary, strconv.Quote(selectionName))
				return nil
			}
			return compiler.SourceError(position,
				"precompiled build cannot lower @pipeline %q %s schema %q: schema is not available",
				pipelineName, strings.ToLower(boundary), selectionName)
		}
		lowered, err := flowschema.RuntimeSchemaForGenerated(sourceSchema)
		if err != nil {
			return err
		}
		schemas[selectionName] = lowered
	}
	state.needsSchemaRuntime = true
	state.needsSchemaRegistry = true
	fmt.Fprintf(options, "%sSchema:generatedSchemaRegistryPointer(%s),", boundary, strconv.Quote(selectionName))
	return nil
}

func isGeneratedSchemaScalarTypeName(name string) bool {
	switch name {
	case "string", "int", "int8", "int16", "int32", "int64",
		"uint", "uint8", "uint16", "uint32", "uint64",
		"float32", "float64", "bool", "duration", "time.Duration",
		"any", "interface{}":
		return true
	}
	return false
}

//nolint:gocyclo // Lowers each special action/control form and its modifiers.
func generatedAtomActionExpression(node *compiler.Atom, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	localModifiers, err := generatedModifierInstructionsForAtom(node, state.meta)
	if err != nil {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot lower modifiers on action %q: %v; use nflow build --embedded", node.Name, err)
	}
	modifiers := generatedMergeModifierInstructions(state.inheritedModifiers, localModifiers)
	if err = validateGeneratedAtom(node); err != nil {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "%v", err)
	}
	if node.Name == "schema.validate" {
		actionExpr, generationErr := generatedSchemaValidateActionExpression(node, sourceName, state, modifiers)
		if generationErr != nil {
			return "", generationErr
		}
		if len(modifiers) != 0 {
			actionExpr = fmt.Sprintf("runner.NewGeneratedModifierActionWithRegistry(%s, %s, generatedCircuitBreakers)", actionExpr, generatedModifierInstructionsExpression(modifiers))
		}
		return actionExpr, nil
	}
	if declaration, ok := generatedApprovalDeclaration(node.Name, state.meta); ok {
		state.needsTime = true
		actionExpr := fmt.Sprintf("runner.NewGeneratedBoundAction(%s, %s, runner.NewGeneratedApprovalAction(%s, %s, %s, time.Duration(%d)))",
			strconv.Quote(node.Name), generatedPosition(node.Pos, sourceName),
			strconv.Quote(declaration.Name), strconv.Quote(declaration.Role), strconv.Quote(declaration.Reason), int64(declaration.Expires))
		if len(modifiers) != 0 {
			actionExpr = fmt.Sprintf("runner.NewGeneratedModifierActionWithRegistry(%s, %s, generatedCircuitBreakers)", actionExpr, generatedModifierInstructionsExpression(modifiers))
		}
		return actionExpr, nil
	}
	if declaration, ok := generatedPoolDeclaration(node.Name, state.meta); ok {
		factory, generationErr := generatedDynamicArgumentsFactory(node, sourceName, state)
		if generationErr != nil {
			return "", generationErr
		}
		members := make([]string, 0, len(declaration.Members))
		for _, member := range declaration.Members {
			name := member.Canonical
			if name == "" {
				name = member.Raw
			}
			members = append(members, strconv.Quote(name))
		}
		inner := fmt.Sprintf("runner.NewGeneratedPoolAction(%s, %s, %s, %s, []string{%s})",
			generatedPosition(node.Pos, sourceName), strconv.Quote(declaration.Name), strconv.Quote(declaration.Strategy),
			strconv.Quote(declaration.Options["key"]), strings.Join(members, ","))
		actionExpr := fmt.Sprintf("runner.NewGeneratedBoundActionWithDynamicArguments(%s, %s, %s, %s)",
			strconv.Quote(node.Name), generatedPosition(node.Pos, sourceName), inner, factory)
		if len(modifiers) != 0 {
			actionExpr = fmt.Sprintf("runner.NewGeneratedModifierActionWithRegistry(%s, %s, generatedCircuitBreakers)", actionExpr, generatedModifierInstructionsExpression(modifiers))
		}
		return actionExpr, nil
	}
	actionExpr, isSchemaAction, usesMath, usesTime, err := generatedSchemaActionExpression(node, sourceName, schemas, state)
	if err != nil {
		return "", err
	}
	actionNeedsMath, actionNeedsTime := false, false
	if !isSchemaAction {
		if generatedAtomNeedsDynamicArguments(node) {
			actionExpr, err = generatedDynamicAtomActionExpression(node, sourceName, state)
		} else {
			actionExpr, actionNeedsMath, actionNeedsTime, err = generatedActionExpression(node, sourceName)
		}
	}
	if err != nil {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "%v", err)
	}
	state.needsSchemaRuntime = state.needsSchemaRuntime || isSchemaAction
	state.needsMath = state.needsMath || usesMath || actionNeedsMath
	state.needsTime = state.needsTime || actionNeedsTime || usesTime
	if len(modifiers) != 0 {
		actionExpr = fmt.Sprintf("runner.NewGeneratedModifierActionWithRegistry(%s, %s, generatedCircuitBreakers)", actionExpr, generatedModifierInstructionsExpression(modifiers))
	}
	return actionExpr, nil
}

func generatedLiteralActionExpression(node *compiler.LiteralExpr, sourceName string) (string, error) {
	value, err := generatedLiteralExpression(node.Val)
	if err != nil {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot lower pipeline literal: %v; use nflow build --embedded", err)
	}
	return fmt.Sprintf("runner.NewGeneratedLiteral(%s, func() any { return %s })", generatedPosition(node.Pos, sourceName), value), nil
}

func generatedValueActionExpression(node *compiler.ValueExpr, sourceName string, state *generatedLoweringState) (string, error) {
	if !generatedStaticValueAllowed(node.Value) {
		factory, err := generatedRuntimeValueFactory(node.Value, sourceName, state)
		if err != nil {
			return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot lower pipeline value: %v; use nflow build --embedded", err)
		}
		return fmt.Sprintf("runner.NewGeneratedValue(%s, %s)", generatedPosition(node.Pos, sourceName), factory), nil
	}
	value, usesMath, usesTime, err := generatedValueExpression(node.Value)
	if err != nil {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot lower pipeline value: %v; use nflow build --embedded", err)
	}
	state.needsMath = state.needsMath || usesMath
	state.needsTime = state.needsTime || usesTime
	return fmt.Sprintf("runner.NewGeneratedLiteral(%s, func() any { return %s })", generatedPosition(node.Pos, sourceName), value), nil
}

func generatedProjectionActionExpression(node *compiler.ProjectionExpr, sourceName string, state *generatedLoweringState) (string, error) {
	position := generatedExpressionPosition(node, sourceName)
	value, ok := flowprojection.StaticLiteralProjectionValue(node.Raw, node.Pos)
	if strings.Contains(node.Raw, "__flow_cli_config_") {
		ok = false
	}
	if !ok {
		action, err := generatedProjectionExpression(node, sourceName, state)
		if err != nil {
			return "", err
		}
		return action, nil
	}
	expression, usesMath, usesTime, err := generatedValueExpression(value)
	if err != nil {
		return "", compiler.SourceError(position, "precompiled build cannot lower static projection: %v; use nflow build --embedded", err)
	}
	state.needsMath = state.needsMath || usesMath
	state.needsTime = state.needsTime || usesTime
	return fmt.Sprintf("runner.NewGeneratedLiteral(%s, func() any { return %s })", generatedPosition(node.Pos, sourceName), expression), nil
}

func generatedBindingActionExpression(node *compiler.BindingExpr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	if node.Inner == nil {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot lower an empty pipeline binding; use nflow build --embedded")
	}
	inner, err := generatedExpressionAction(node.Inner, sourceName, schemas, state)
	if err != nil {
		return "", err
	}
	if node.HasSelection() {
		state.needsFlowruntime = true
		return fmt.Sprintf("runner.NewGeneratedBindingSelection(%s, %s, %s, %s)", strconv.Quote(node.Name), generatedPosition(node.Pos, sourceName), generatedSelectionPlanExpression(node), inner), nil
	}
	return fmt.Sprintf("runner.NewGeneratedBinding(%s, %s, %s)", strconv.Quote(node.Name), generatedPosition(node.Pos, sourceName), inner), nil
}

// generatedSelectionPlanExpression emits a flowruntime.SelectionPlan literal
// from the shared compile-time plan builder. Generated code cannot name the
// producer struct type, so the literal carries only New/Old names and
// precomputed field index paths; Apply walks indexes with bounds checks.
func generatedSelectionPlanExpression(node *compiler.BindingExpr) string {
	plan := compiler.BuildSelectionPlan(node)
	if plan == nil {
		return "nil"
	}
	var source strings.Builder
	source.WriteString("&flowruntime.SelectionPlan{Fields: []flowruntime.SelectionFieldPlan{")
	for _, field := range plan.Fields {
		fmt.Fprintf(&source, "{New:%s, Old:%s", strconv.Quote(field.New), strconv.Quote(field.Old))
		if field.Optional {
			source.WriteString(", Optional: true")
		}
		if len(field.Index) > 0 {
			source.WriteString(", Index: []int{")
			for i, step := range field.Index {
				if i > 0 {
					source.WriteString(", ")
				}
				fmt.Fprintf(&source, "%d", step)
			}
			source.WriteString("}")
		}
		source.WriteString("}, ")
	}
	source.WriteString("}}")
	return source.String()
}

func generatedFallbackActionExpression(node *compiler.FallbackExpr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	primary, err := generatedExpressionAction(node.L, sourceName, schemas, state)
	if err != nil {
		return "", err
	}
	fallback, err := generatedExpressionAction(node.R, sourceName, schemas, state)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("runner.NewGeneratedFallback(%s, %s, %s)", generatedPosition(node.Pos, sourceName), primary, fallback), nil
}

func generatedErrorGuardActionExpression(node *flowonerror.ErrorGuardExpr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	if node.Protected == nil {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot lower an on_error guard without a protected expression; use nflow build --embedded")
	}
	protected, err := generatedExpressionAction(node.Protected, sourceName, schemas, state)
	if err != nil {
		return "", err
	}
	cases := make([]string, 0, len(node.Cases))
	for _, current := range node.Cases {
		if current.Body == nil {
			return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot lower an on_error guard with an empty recovery expression; use nflow build --embedded")
		}
		body, err := generatedExpressionAction(current.Body, sourceName, schemas, state)
		if err != nil {
			return "", err
		}
		cases = append(cases, fmt.Sprintf("runner.GeneratedErrorGuardCase{Kind: %s, Else: %t, Action: %s}", strconv.Quote(string(current.Kind)), current.IsElse, body))
	}
	return fmt.Sprintf("runner.NewGeneratedErrorGuard(%s, %s, []runner.GeneratedErrorGuardCase{%s})", generatedPosition(node.Pos, sourceName), protected, strings.Join(cases, ", ")), nil
}

func generatedInlineAssertActionExpression(node *compiler.AssertExpr, sourceName string, state *generatedLoweringState) (string, error) {
	position := generatedExpressionPosition(node, sourceName)
	condition, err := generatedAssertionExpressionCode(node.Condition, state.functions, state.pipelineInputNames)
	if err != nil {
		return "", compiler.SourceError(position, "precompiled build cannot lower inline assert condition %q: %v; use nflow build --embedded", node.Condition, err)
	}
	messageExpression := "nil"
	if node.MessageExpression != "" {
		messageExpression, err = generatedAssertionExpressionCode(node.MessageExpression, state.functions, state.pipelineInputNames)
		if err != nil {
			return "", compiler.SourceError(position, "precompiled build cannot lower inline assert message expression %q: %v; use nflow build --embedded", node.MessageExpression, err)
		}
	}
	return fmt.Sprintf("runner.NewGeneratedInlineAssert(%s, %s, %s, %s, %s)",
		strconv.Quote(node.Condition), condition, strconv.Quote(node.Message), strconv.Quote(node.MessageExpression), messageExpression), nil
}

func generatedPipeActionExpression(node *compiler.PipeExpr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	nodes := flattenGeneratedPipe(node)
	if len(nodes) == 0 {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot lower an empty nested pipeline; use nflow build --embedded")
	}
	if streamExpression, ok, err := generatedStreamPipeExpression(nodes, sourceName, schemas, state); ok || err != nil {
		return streamExpression, err
	}
	var program string
	for _, child := range nodes {
		childAction, err := generatedExpressionAction(child, sourceName, schemas, state)
		if err != nil {
			return "", err
		}
		if program == "" {
			program = childAction
			continue
		}
		program = fmt.Sprintf("action.PipeAny(%s, %s, %s).Build()", strconv.Quote("pipe"), program, childAction)
	}
	return program, nil
}

//nolint:gocyclo // Resolves stream boundary, operators, and trailing pipe.
func generatedStreamPipeExpression(nodes []compiler.Expr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (expressionText string, handled bool, generationErr error) {
	boundaryIndex := -1
	var boundary compiler.BoundarySpec
	for index, child := range nodes {
		atom, ok := child.(*compiler.Atom)
		if !ok {
			continue
		}
		if spec, found := compiler.BoundaryByName(atom.Name); found {
			boundaryIndex = index
			boundary = spec
			break
		}
	}
	if boundaryIndex < 0 {
		if atom, ok := nodes[0].(*compiler.Atom); ok && state.resolver != nil {
			if _, isStream := state.resolver.Stream(atom.Name); isStream {
				if collect, found := compiler.BoundaryByName("collect"); found {
					boundaryIndex = len(nodes)
					boundary = collect
				}
			}
		}
	}
	if boundaryIndex < 0 {
		return "", false, nil
	}
	if boundaryIndex == 0 {
		return "", true, compiler.SourceError(generatedExpressionPosition(nodes[0], sourceName), "boundary %s cannot appear at the start of a pipeline; use nflow build --embedded", boundary.Name)
	}
	leftNodes := nodes[:boundaryIndex]
	var rightNodes []compiler.Expr
	if boundaryIndex < len(nodes) {
		rightNodes = nodes[boundaryIndex+1:]
	}
	for _, child := range leftNodes {
		if _, ok := child.(*compiler.Atom); !ok {
			return "", true, compiler.SourceError(generatedExpressionPosition(child, sourceName), "precompiled build cannot lower stream source or operator node %T; use nflow build --embedded", child)
		}
	}
	for _, child := range rightNodes {
		if atom, ok := child.(*compiler.Atom); ok {
			if _, isBoundary := compiler.BoundaryByName(atom.Name); isBoundary {
				return "", true, compiler.SourceError(generatedExpressionPosition(atom, sourceName), "only one stream boundary per pipeline is supported; %s follows %s", atom.Name, boundary.Name)
			}
		}
	}
	sourceAtom, ok := leftNodes[0].(*compiler.Atom)
	if !ok {
		return "", true, compiler.SourceError(generatedExpressionPosition(leftNodes[0], sourceName), "stream segment must begin with an atom; use nflow build --embedded")
	}
	sourceParams, err := generatedStreamParamsFactory(sourceAtom, sourceName, state)
	if err != nil {
		return "", true, err
	}
	operators := make([]string, 0, len(leftNodes)-1)
	for _, child := range leftNodes[1:] {
		atom, ok := child.(*compiler.Atom)
		if !ok {
			return "", true, compiler.SourceError(generatedExpressionPosition(child, sourceName), "stream operator must be an atom; use nflow build --embedded")
		}
		params, err := generatedStreamParamsFactory(atom, sourceName, state)
		if err != nil {
			return "", true, err
		}
		operators = append(operators, fmt.Sprintf("runner.GeneratedStreamOperator{Name:%s,Params:%s}",
			strconv.Quote(atom.Name), params))
	}
	expression := fmt.Sprintf("runner.NewGeneratedStreamAction(%s, %s, %s, []runner.GeneratedStreamOperator{%s}, %s)",
		generatedPosition(sourceAtom.Pos, sourceName), strconv.Quote(sourceAtom.Name), sourceParams,
		strings.Join(operators, ","), strconv.Quote(boundary.Name))
	for _, child := range rightNodes {
		childAction, err := generatedExpressionAction(child, sourceName, schemas, state)
		if err != nil {
			return "", true, err
		}
		expression = fmt.Sprintf("action.PipeAny(%s, %s, %s).Build()", strconv.Quote("pipe"), expression, childAction)
	}
	return expression, true, nil
}

func generatedMatchActionExpression(node *flowmatch.Expr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	position := generatedExpressionPosition(node, sourceName)
	subjectExpression := "nil"
	if node.Subject != "" {
		code, err := generatedMatchExpressionCode(node.Subject, state)
		if err != nil {
			return "", compiler.SourceError(position, "precompiled build cannot lower match subject %q: %v; use nflow build --embedded", node.Subject, err)
		}
		subjectExpression = code
	}
	var cases strings.Builder
	cases.WriteString("[]runner.GeneratedMatchCase{")
	for index, current := range node.Cases {
		body, err := generatedMatchCaseBodyExpression(current.Body, sourceName, schemas, state)
		if err != nil {
			return "", err
		}
		if current.IsDefault {
			fmt.Fprintf(&cases, "runner.GeneratedMatchCase{IsDefault:true,Body:%s},", body)
			continue
		}
		conditionSource := generatedMatchConditionSource(node.Subject, current.Condition)
		condition, err := generatedMatchExpressionCode(conditionSource, state)
		if err != nil {
			return "", compiler.SourceError(position, "precompiled build cannot lower match case %d condition %q: %v; use nflow build --embedded", index+1, current.Condition, err)
		}
		fmt.Fprintf(&cases, "runner.GeneratedMatchCase{Condition:%s,Body:%s},", condition, body)
	}
	cases.WriteString("}")
	return fmt.Sprintf("runner.NewGeneratedMatch(%s, %s, %s)", subjectExpression, cases.String(), generatedPosition(position, sourceName)), nil
}

func generatedMatchExpressionCode(raw string, state *generatedLoweringState) (string, error) {
	return generatedAssertionExpressionCode(raw, state.functions, state.pipelineInputNames)
}

func generatedMatchConditionSource(subject, condition string) string {
	if subject == "" {
		return condition
	}
	trimmed := strings.TrimSpace(condition)
	for _, operator := range []string{">=", "<=", ">", "<"} {
		if rest, ok := strings.CutPrefix(trimmed, operator); ok {
			return "__match_subject__ " + operator + " (" + strings.TrimSpace(rest) + ")"
		}
	}
	return "__match_subject__ == (" + condition + ")"
}

func generatedMatchCaseBodyExpression(body compiler.Expr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	if atom, ok := body.(*compiler.Atom); ok && generatedMatchSymbolAtom(atom) {
		if symbol, found := generatedResolveSymbolDeclaration(state.meta, atom.Name); found {
			value := compiler.RuntimeSymbolValue(symbol)
			expression, usesMath, usesTime, err := generatedNativeValueExpression(value)
			if err != nil {
				return "", compiler.SourceError(generatedExpressionPosition(atom, sourceName), "precompiled build cannot lower match symbol %q: %v; use nflow build --embedded", atom.Name, err)
			}
			state.needsMath = state.needsMath || usesMath
			state.needsTime = state.needsTime || usesTime
			return fmt.Sprintf("runner.NewGeneratedLiteral(%s, func() any { return %s })", generatedPosition(atom.Pos, sourceName), expression), nil
		}
	}
	return generatedExpressionAction(body, sourceName, schemas, state)
}

func generatedMatchSymbolAtom(atom *compiler.Atom) bool {
	return atom != nil &&
		len(atom.Params) == 0 && len(atom.ParamValues) == 0 &&
		len(atom.Modifiers) == 0 && len(atom.Args) == 0 &&
		len(atom.ArgSpreads) == 0 && !atom.HasArgumentObject &&
		!atom.NamedPipelineArgs && !atom.ConfigInject && atom.Prompt == "" &&
		len(atom.Targets) == 0 && len(atom.Excludes) == 0
}

func generatedLoopActionExpression(node *compiler.LoopExpr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	position := generatedExpressionPosition(node, sourceName)
	if node.Body == nil {
		return "", compiler.SourceError(position, "precompiled build cannot lower a loop without a body; use nflow build --embedded")
	}
	body, err := generatedExpressionAction(node.Body, sourceName, schemas, state)
	if err != nil {
		return "", err
	}
	condition, err := generatedMatchExpressionCode(node.Until, state)
	if err != nil {
		return "", compiler.SourceError(position, "precompiled build cannot lower loop condition %q: %v; use nflow build --embedded", node.Until, err)
	}
	return fmt.Sprintf("runner.NewGeneratedLoop(%s, %s, %s, %s)",
		strconv.Quote(node.Until), generatedPosition(node.Pos, sourceName), body, condition), nil
}

func generatedEachActionExpression(node *flowloop.EachExpr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	position := generatedExpressionPosition(node, sourceName)
	if node.Body == nil {
		return "", compiler.SourceError(position, "precompiled build cannot lower an each block without a body; use nflow build --embedded")
	}
	body, err := generatedExpressionAction(node.Body, sourceName, schemas, state)
	if err != nil {
		return "", err
	}
	state.needsEach = true
	return fmt.Sprintf("generatedeach.New(%d, %s)", node.Concurrency, body), nil
}

func generatedLetActionExpression(node *flowsyntax.LetExpr, sourceName string, state *generatedLoweringState) (string, error) {
	position := generatedExpressionPosition(node, sourceName)
	value, err := generatedMatchExpressionCode(node.Value, state)
	if err != nil {
		return "", compiler.SourceError(position, "precompiled build cannot lower let binding %q = %q: %v; use nflow build --embedded", node.Name, node.Value, err)
	}
	return fmt.Sprintf("runner.NewGeneratedLet(%s, %s, %s)",
		generatedPosition(node.Pos, sourceName), strconv.Quote(node.Name), value), nil
}

func generatedRaceActionExpression(node *flowsyntax.RaceExpr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	position := generatedExpressionPosition(node, sourceName)
	children := node.Children()
	if len(children) == 0 {
		return "", compiler.SourceError(position, "precompiled build cannot lower an empty race; use nflow build --embedded")
	}
	arguments := make([]string, 0, len(children)+1)
	arguments = append(arguments, generatedPosition(node.Pos, sourceName))
	for _, child := range children {
		compiled, err := generatedExpressionAction(child, sourceName, schemas, state)
		if err != nil {
			return "", err
		}
		arguments = append(arguments, compiled)
	}
	return "runner.NewGeneratedRace(" + strings.Join(arguments, ", ") + ")", nil
}

func generatedIfActionExpression(node *flowsyntax.IfExpr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	conditionExpression, referencedNames, staticCondition, err := generatedIfConditionCode(node, sourceName, state.functions)
	if err != nil {
		return "", err
	}
	if node.Then == nil {
		return "", compiler.SourceError(generatedIfConditionPosition(node, sourceName), "precompiled build cannot lower an if expression without a then branch; use nflow build --embedded")
	}
	thenBranch, err := generatedExpressionAction(node.Then, sourceName, schemas, state)
	if err != nil {
		return "", err
	}
	elseBranch := "nil"
	if node.Else != nil {
		elseBranch, err = generatedExpressionAction(node.Else, sourceName, schemas, state)
		if err != nil {
			return "", err
		}
	}
	position := generatedPosition(generatedIfConditionPosition(node, sourceName), sourceName)
	if staticCondition != nil {
		return fmt.Sprintf("runner.NewGeneratedIf(%t, %s, %s, %s)", *staticCondition, position, thenBranch, elseBranch), nil
	}
	quotedNames := make([]string, len(referencedNames))
	for index, name := range referencedNames {
		quotedNames[index] = strconv.Quote(name)
	}
	return fmt.Sprintf("runner.NewGeneratedDynamicIfReferencing(%s, []string{%s}, %s, %s, %s)", conditionExpression, strings.Join(quotedNames, ", "), position, thenBranch, elseBranch), nil
}

func generatedConditionalActionExpression(node *compiler.ConditionalExpr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	if node.Cond == nil || node.Then == nil {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot lower a conditional without a condition and then branch; use nflow build --embedded")
	}
	condition, err := generatedExpressionAction(node.Cond, sourceName, schemas, state)
	if err != nil {
		return "", err
	}
	thenBranch, err := generatedExpressionAction(node.Then, sourceName, schemas, state)
	if err != nil {
		return "", err
	}
	elseBranch := "nil"
	if node.Else != nil {
		elseBranch, err = generatedExpressionAction(node.Else, sourceName, schemas, state)
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("runner.NewGeneratedConditional(%s, %s, %s)", condition, thenBranch, elseBranch), nil
}

func generatedParallelActionExpression(node *compiler.ParallelExpr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	branches := flattenGeneratedParallel(node.Branches)
	var source strings.Builder
	source.WriteString("runner.NewGeneratedParallel([]runner.GeneratedParallelBranch{")
	for _, branch := range branches {
		branchAction, err := generatedExpressionAction(branch, sourceName, schemas, state)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&source, "{Name:%s, DirectValue:%t, Action:%s},", strconv.Quote(generatedParallelBranchName(branch)), isGeneratedDirectValueBranch(branch), branchAction)
	}
	source.WriteString("})")
	return source.String(), nil
}

func generatedNamedParallelActionExpression(node *flowsyntax.NamedParallelExpr, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (string, error) {
	children := node.Children()
	labels := node.DescribeActionGraph().ChildLabels
	if len(children) == 0 || len(children) != len(labels) {
		return "", compiler.SourceError(compiler.Position{File: sourceName}, "precompiled build cannot lower named parallel with missing or inconsistent branch labels; use nflow build --embedded")
	}
	var source strings.Builder
	source.WriteString("runner.NewGeneratedNamedParallel([]runner.GeneratedNamedParallelBranch{")
	for index, branch := range children {
		if strings.TrimSpace(labels[index]) == "" {
			return "", compiler.SourceError(compiler.Position{File: sourceName}, "precompiled build cannot lower named parallel with an empty branch label; use nflow build --embedded")
		}
		branchAction, err := generatedExpressionAction(branch, sourceName, schemas, state)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&source, "{Label:%s, Action:%s},", strconv.Quote(labels[index]), branchAction)
	}
	source.WriteString("})")
	return source.String(), nil
}

func generatedIfConditionCode(node *flowsyntax.IfExpr, sourceName string, functions map[string]flowprojection.FunctionDefinition) (conditionCode string, referencedNames []string, staticCondition *bool, err error) {
	position := generatedIfConditionPosition(node, sourceName)
	if node == nil {
		return "", nil, nil, compiler.SourceError(position, "precompiled build cannot lower a nil if expression; use nflow build --embedded")
	}
	conditionSource, err := compiler.RewriteInterpolatedStrings(compiler.StripExprComments(node.Condition))
	if err != nil {
		return "", nil, nil, compiler.SourceError(position, "precompiled build cannot lower this if condition: %v", err)
	}
	tree, err := exprparser.Parse(compiler.PreprocessDotsForCurrentPayload(conditionSource))
	if err != nil {
		return "", nil, nil, compiler.SourceError(position, "precompiled build cannot lower this if condition: %v; use nflow build --embedded", err)
	}
	if literal, ok := tree.Node.(*exprast.BoolNode); ok {
		condition := literal.Value
		return "", nil, &condition, nil
	}
	valueCode, err := generatedProjectionAssignStatements(tree.Node, "env", functions, "generatedExpressionResult")
	if err != nil {
		return "", nil, nil, compiler.SourceError(position, "precompiled build cannot lower this if condition: %v; use nflow build --embedded", err)
	}
	conditionExpression := fmt.Sprintf("func(env map[string]any) (any, error) { var generatedExpressionResult any; %s; return generatedExpressionResult, nil }", valueCode)
	if generatedProjectionUsesFunction(tree.Node, functions) {
		functionsCode := generatedProjectionFunctionsReference(functions)
		conditionExpression = fmt.Sprintf("func(env map[string]any) (any, error) { runner.GeneratedProjectionSetFunctions(env, %s); var generatedExpressionResult any; %s; return generatedExpressionResult, nil }", functionsCode, valueCode)
	}
	return conditionExpression, generatedIfConditionReferencedNames(tree.Node), nil, nil
}

type generatedProjectionFunctionUseVisitor struct {
	functions map[string]flowprojection.FunctionDefinition
	used      bool
}

//nolint:gocritic // exprast.Visitor requires a *exprast.Node parameter.
func (visitor *generatedProjectionFunctionUseVisitor) Visit(node *exprast.Node) {
	if visitor.used || node == nil || *node == nil {
		return
	}
	if call, ok := (*node).(*exprast.CallNode); ok {
		if name, ok := generatedProjectionStaticCalleeName(call.Callee); ok {
			if _, exists := visitor.functions[name]; exists {
				visitor.used = true
			}
		}
	}
}

func generatedProjectionUsesFunction(node exprast.Node, functions map[string]flowprojection.FunctionDefinition) bool {
	if len(functions) == 0 {
		return false
	}
	visitor := &generatedProjectionFunctionUseVisitor{functions: functions}
	root := node
	exprast.Walk(&root, visitor)
	return visitor.used
}

type generatedIfConditionNameVisitor struct {
	names map[string]struct{}
}

//nolint:gocritic // exprast.Visitor requires a *exprast.Node parameter.
func (visitor generatedIfConditionNameVisitor) Visit(node *exprast.Node) {
	if node == nil || *node == nil {
		return
	}
	if identifier, ok := (*node).(*exprast.IdentifierNode); ok && identifier.Value != "" {
		visitor.names[identifier.Value] = struct{}{}
	}
}

func generatedIfConditionReferencedNames(node exprast.Node) []string {
	names := make(map[string]struct{})
	root := node
	exprast.Walk(&root, generatedIfConditionNameVisitor{names: names})
	result := make([]string, 0, len(names))
	for name := range names {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

func generatedIfConditionPosition(node *flowsyntax.IfExpr, sourceName string) compiler.Position {
	var position compiler.Position
	if node != nil {
		position = node.ConditionPos
		if position == (compiler.Position{}) {
			position = node.Position()
		}
	}
	if sourceName != "" {
		position.File = sourceName
	}
	return position
}

func flattenGeneratedParallel(nodes []compiler.Expr) []compiler.Expr {
	var out []compiler.Expr
	for _, node := range nodes {
		if parallel, ok := node.(*compiler.ParallelExpr); ok {
			out = append(out, flattenGeneratedParallel(parallel.Branches)...)
			continue
		}
		out = append(out, node)
	}
	return out
}

func generatedStepName(expr compiler.Expr) string {
	switch node := expr.(type) {
	case *compiler.Atom:
		return node.Name
	case *compiler.LiteralExpr, *compiler.ValueExpr:
		return "literal"
	case *compiler.BindingExpr:
		return generatedStepName(node.Inner)
	case *flowsyntax.IfExpr:
		return "if.evaluate"
	case *compiler.ConditionalExpr:
		return "conditional"
	case *compiler.ParallelExpr, *flowsyntax.NamedParallelExpr:
		return "parallel"
	default:
		return "expression"
	}
}

func generatedParallelBranchName(expr compiler.Expr) string {
	switch node := expr.(type) {
	case *compiler.Atom:
		return node.Name
	case *compiler.ValueExpr:
		return "value"
	case *compiler.LiteralExpr:
		return "literal"
	case *compiler.BindingExpr:
		return generatedParallelBranchName(node.Inner)
	case *flowsyntax.IfExpr:
		return "if.evaluate"
	case *compiler.ConditionalExpr:
		return "conditional"
	case *compiler.ParallelExpr, *flowsyntax.NamedParallelExpr:
		return "parallel"
	case *flowmatch.Expr:
		return "match"
	case *compiler.LoopExpr:
		return "loop"
	case *flowloop.EachExpr:
		return "each"
	case *flowsyntax.LetExpr:
		return "let"
	case *flowsyntax.RaceExpr:
		return "race"
	case *compiler.PipeExpr:
		return "pipe"
	default:
		return ""
	}
}

func isGeneratedDirectValueBranch(expr compiler.Expr) bool {
	_, ok := expr.(*compiler.ValueExpr)
	return ok
}

func generatedExpressionPosition(expr compiler.Expr, sourceName string) compiler.Position {
	var position compiler.Position
	switch node := expr.(type) {
	case *compiler.Atom:
		position = node.Pos
	case *compiler.LiteralExpr:
		position = node.Pos
	case *compiler.ValueExpr:
		position = node.Pos
	case *compiler.BindingExpr:
		position = node.Pos
	case *compiler.PipeExpr:
		position = node.Pos
	case *compiler.ConditionalExpr:
		position = node.Pos
	case *compiler.ParallelExpr:
		position = node.Pos
	case *flowsyntax.IfExpr:
		position = node.Position()
	case *compiler.FallbackExpr:
		position = node.Pos
	case *compiler.ProjectionExpr:
		position = node.Pos
	case *compiler.AssertExpr:
		position = node.Pos
	case *flowmatch.Expr:
		position = node.Pos
	case *compiler.LoopExpr:
		position = node.Pos
	case *compiler.DecoratedExpr:
		position = node.Pos
	default:
		if positioned, ok := expr.(interface{ Position() compiler.Position }); ok {
			position = positioned.Position()
		}
	}
	if position.File == "" {
		position.File = sourceName
	}
	return position
}

func flattenGeneratedPipe(expr compiler.Expr) []compiler.Expr {
	if pipe, ok := expr.(*compiler.PipeExpr); ok {
		return append(flattenGeneratedPipe(pipe.L), flattenGeneratedPipe(pipe.R)...)
	}
	return []compiler.Expr{expr}
}

func generatedStaticValueAllowed(value *compiler.Value) bool {
	if value == nil {
		return true
	}
	switch value.Kind {
	case compiler.ValueString, compiler.ValueNumber, compiler.ValueBool, compiler.ValueNull:
		if value.Kind == compiler.ValueString && generatedIsCLIOrConfigReference(value.Str) {
			return false
		}
		return true
	case compiler.ValueTyped:
		_, _, _, err := generatedNativeValueExpression(value.Typed)
		return err == nil
	case compiler.ValueMap:
		return generatedStaticMapAllowed(value)
	case compiler.ValueSlice:
		return generatedStaticSliceAllowed(value)
	case compiler.ValueBare, compiler.ValueRef, compiler.ValueExpression:
		return false
	default:
		return false
	}
}

func generatedIsCLIOrConfigReference(value string) bool {
	return strings.HasPrefix(value, "@flag.") || strings.HasPrefix(value, "@arg.") || strings.HasPrefix(value, "@config.")
}

func generatedStaticMapAllowed(value *compiler.Value) bool {
	if len(value.Spreads) != 0 {
		return false
	}
	for _, entry := range value.Map {
		if !generatedStaticValueAllowed(entry.Value) {
			return false
		}
	}
	return true
}

func generatedStaticSliceAllowed(value *compiler.Value) bool {
	for _, item := range value.Slice {
		if !generatedStaticValueAllowed(item) {
			return false
		}
	}
	return true
}

func validateGeneratedAtom(atom *compiler.Atom) error {
	if atom == nil || strings.TrimSpace(atom.Name) == "" {
		return errors.New("precompiled build encountered an action with an empty name")
	}
	if pipelineName, ok := strings.CutPrefix(atom.Name, "pipeline."); ok {
		return fmt.Errorf("unknown pipeline %q; declare it with @pipeline %s { ... } or check its spelling and @include namespace", atom.Name, pipelineName)
	}
	if strings.HasPrefix(atom.Name, "projection.") {
		return fmt.Errorf("precompiled build does not yet support projection runtime actions such as %q; use nflow build --embedded", atom.Name)
	}
	unsupported := generatedAtomUnsupportedFeatures(atom)
	if len(unsupported) != 0 {
		return fmt.Errorf("precompiled build cannot generate action %q with %s; use nflow build --embedded", atom.Name, strings.Join(unsupported, ", "))
	}
	return nil
}

func generatedAtomUnsupportedFeatures(atom *compiler.Atom) []string {
	unsupported := generatedAtomValueIssues(atom)
	if atom.NamedPipelineArgs {
		unsupported = append(unsupported, "named pipeline argument objects")
	}
	if atom.ConfigInject {
		unsupported = append(unsupported, "configuration injection")
	}
	// SecretBearing is the shared persistence-policy predicate
	// (compiler.Atom.SecretBearing); codegen additionally refuses
	// non-nil secret request/response types and input normalizers
	// because it cannot generate their runtime handling at all.
	if atom.SecretBearing() || atom.SecretRequestType != nil || atom.SecretResponseType != nil || atom.SecretInputNormalizer {
		unsupported = append(unsupported, "secret-boundary handling")
	}
	if atom.ProjectionValidated {
		unsupported = append(unsupported, "projection validation metadata")
	}
	return unsupported
}

func generatedAtomValueIssues(atom *compiler.Atom) []string {
	unsupported := make([]string, 0, 2)
	hasNamedArguments := len(atom.Args) != 0 || len(atom.Params) != 0 || len(atom.ParamValues) != 0 || atom.HasArgumentObject
	if atom.DirectInput != nil {
		if !generatedStaticValueAllowed(atom.DirectInput) {
			unsupported = append(unsupported, "non-literal or reference-based direct input")
		}
		if hasNamedArguments {
			unsupported = append(unsupported, "direct input combined with named arguments")
		}
	}
	return unsupported
}

func generatedPosition(position compiler.Position, sourceName string) string {
	if sourceName != "" {
		position.File = sourceName
	}
	return fmt.Sprintf("runner.GeneratedPosition{File: %s, Line: %d, Col: %d}",
		strconv.Quote(position.File), position.Line, position.Col)
}

//nolint:gocyclo // Lowers static action arguments and metadata into direct Go.
func generatedActionExpression(atom *compiler.Atom, sourceName string) (expression string, importsMath, importsTime bool, generationErr error) {
	position := generatedPosition(atom.Pos, sourceName)
	name := strconv.Quote(atom.Name)
	needsMath := false
	needsTime := false
	if atom.DirectInput != nil {
		value, usesMath, usesTime, err := generatedValueExpression(atom.DirectInput)
		if err != nil {
			return "", false, false, fmt.Errorf("precompiled build cannot lower direct input for action %q: %w; use nflow build --embedded", atom.Name, err)
		}
		return fmt.Sprintf("runner.NewGeneratedActionWithInput(%s, %s, func() any { return %s })", name, position, value), usesMath, usesTime, nil
	}
	if len(atom.Args) == 0 && len(atom.Params) == 0 && len(atom.ParamValues) == 0 &&
		atom.Prompt == "" && len(atom.Targets) == 0 && len(atom.Excludes) == 0 {
		return fmt.Sprintf("runner.NewGeneratedAction(%s, %s)", name, position), false, false, nil
	}

	keys := make([]string, 0, len(atom.Params))
	for key := range atom.Params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	argumentCount := len(atom.Params) + len(atom.ParamValues) + len(atom.Args)
	if atom.Prompt != "" {
		argumentCount++
	}
	if len(atom.Targets) != 0 {
		argumentCount++
	}
	if len(atom.Excludes) != 0 {
		argumentCount++
	}
	var factory strings.Builder
	factory.WriteString("func() map[string]any {\nrequest := make(map[string]any, ")
	factory.WriteString(strconv.Itoa(argumentCount))
	factory.WriteString(")\n")
	for _, key := range keys {
		fmt.Fprintf(&factory, "request[%s] = %s\n", strconv.Quote(key), strconv.Quote(atom.Params[key]))
	}
	keys = keys[:0]
	for key := range atom.ParamValues {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value, usesMath, usesTime, err := generatedNativeValueExpression(atom.ParamValues[key])
		if err != nil {
			return "", false, false, fmt.Errorf("precompiled build cannot lower native symbol parameter %q for action %q: %w; use nflow build --embedded", key, atom.Name, err)
		}
		fmt.Fprintf(&factory, "request[%s] = %s\n", strconv.Quote(key), value)
		needsMath = needsMath || usesMath
		needsTime = needsTime || usesTime
	}
	keys = keys[:0]
	for key := range atom.Args {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value, usesMath, usesTime, err := generatedValueExpression(atom.Args[key])
		if err != nil {
			return "", false, false, fmt.Errorf("precompiled build cannot lower argument %q for action %q: %w; use nflow build --embedded", key, atom.Name, err)
		}
		fmt.Fprintf(&factory, "request[%s] = %s\n", strconv.Quote(key), value)
		needsMath = needsMath || usesMath
		needsTime = needsTime || usesTime
	}
	generatedWriteAtomMetadata(&factory, atom, "request")
	factory.WriteString("return request\n}")
	return fmt.Sprintf("runner.NewGeneratedActionWithArguments(%s, %s, %s)", name, position, factory.String()), needsMath, needsTime, nil
}

func generatedWriteAtomMetadata(source *strings.Builder, atom *compiler.Atom, target string) {
	if atom == nil {
		return
	}
	if atom.Prompt != "" {
		fmt.Fprintf(source, "%s[\"prompt\"] = %s\n", target, strconv.Quote(atom.Prompt))
	}
	if len(atom.Targets) != 0 {
		fmt.Fprintf(source, "%s[\"targets\"] = %s\n", target, generatedStringListLiteral(atom.Targets))
	}
	if len(atom.Excludes) != 0 {
		fmt.Fprintf(source, "%s[\"excludes\"] = %s\n", target, generatedStringListLiteral(atom.Excludes))
	}
}

func generatedStringListLiteral(values []string) string {
	var source strings.Builder
	source.WriteString("[]string{")
	for _, value := range values {
		source.WriteString(strconv.Quote(value))
		source.WriteByte(',')
	}
	source.WriteByte('}')
	return source.String()
}

//nolint:unparam // Imports are now tracked by the hoisted schema registry; flags remain for the shared action helper shape.
func generatedSchemaActionExpression(atom *compiler.Atom, sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) (expression string, includesSchemaRuntime, importsMath, importsTime bool, generationErr error) {
	schemaName, isValidateAction := strings.CutSuffix(atom.Name, ".validate")
	if !isValidateAction {
		return "", false, false, false, nil
	}
	_, exists := schemas[schemaName]
	if !exists && state != nil {
		lookupName := schemaName
		if state.pipelineNamespace != "" {
			qualified := state.pipelineNamespace + schemaName
			if _, declared := state.pipelineSchemas[qualified]; declared {
				lookupName = qualified
			}
		}
		if sourceSchema, declared := state.pipelineSchemas[lookupName]; declared {
			lowered, err := flowschema.RuntimeSchemaForGenerated(sourceSchema)
			if err != nil {
				return "", true, false, false, compiler.SourceError(atom.Pos, "precompiled build cannot emit schema validation action %q: %v", atom.Name, err)
			}
			schemas[schemaName] = lowered
			exists = true
		}
	}
	if !exists {
		return "", false, false, false, nil
	}
	if atom.DirectInput != nil || len(atom.Args) != 0 || len(atom.Params) != 0 || len(atom.ParamValues) != 0 {
		return "", true, false, false, compiler.SourceError(atom.Pos, "precompiled build does not support direct input or arguments on schema validation action %q; use nflow build --embedded", atom.Name)
	}
	if state != nil {
		state.needsSchemaRuntime = true
		state.needsSchemaRegistry = true
	}
	return fmt.Sprintf("runner.NewGeneratedBoundAction(%s, %s, schemaruntime.NewValidateAction(generatedSchemaRegistry()[%s]))",
		strconv.Quote(atom.Name), generatedPosition(atom.Pos, sourceName), strconv.Quote(schemaName)), true, false, false, nil
}

func generatedSchemaValidateActionExpression(atom *compiler.Atom, sourceName string, state *generatedLoweringState, modifiers []generatedModifierInstruction) (string, error) {
	state.needsSchemaRuntime = true
	state.needsSchemaRegistry = true
	factory, err := generatedDynamicArgumentsFactory(atom, sourceName, state)
	if err != nil {
		return "", err
	}
	strict := compiler.IsStrictConfig(state.meta)
	lenient := false
	for _, raw := range atom.Modifiers {
		switch strings.ToLower(strings.TrimSpace(compiler.ModifierName(raw))) {
		case "strict":
			strict = true
		case "lenient":
			lenient = true
		}
	}
	for i := range modifiers {
		switch strings.ToLower(strings.TrimSpace(modifiers[i].Name)) {
		case "strict":
			strict = true
		case "lenient":
			lenient = true
		}
	}
	strict = strict && !lenient
	return fmt.Sprintf("runner.NewGeneratedBoundAction(%s, %s, runner.NewGeneratedSchemaValidateAction(generatedSchemaRegistry(), %t, %s))",
		strconv.Quote(atom.Name), generatedPosition(atom.Pos, sourceName), strict, factory), nil
}

func generatedApprovalDeclaration(actionName string, meta map[string]any) (flowapproval.Declaration, bool) {
	name, ok := strings.CutPrefix(actionName, "approval.")
	if !ok || name == "" {
		return flowapproval.Declaration{}, false
	}
	for _, declaration := range flowapproval.DeclarationsFromMeta(meta) {
		if declaration.Name == name {
			return declaration, true
		}
	}
	return flowapproval.Declaration{}, false
}

func generatedPoolDeclaration(actionName string, meta map[string]any) (flowpool.Declaration, bool) {
	name, ok := strings.CutPrefix(actionName, "pool.")
	if !ok || name == "" {
		return flowpool.Declaration{}, false
	}
	for _, declaration := range flowpool.DeclarationsFromMeta(meta) {
		if declaration.Name == name {
			return declaration, true
		}
	}
	return flowpool.Declaration{}, false
}

func generatedSchemaRegistryIfNeeded(schemas map[string]schemaruntime.Schema, needed bool) (sourceText string, importsMath, importsTime bool, generationErr error) {
	if !needed {
		return "", false, false, nil
	}
	return generatedSchemaRegistrySource(schemas)
}

func generatedSchemaRegistrySource(schemas map[string]schemaruntime.Schema) (sourceText string, importsMath, importsTime bool, generationErr error) {
	names := make([]string, 0, len(schemas))
	for name := range schemas {
		names = append(names, name)
	}
	sort.Strings(names)
	var source strings.Builder
	source.WriteString("var generatedSchemaRegistryData = map[string]schemaruntime.Schema{\n")
	needsMath, needsTime := false, false
	for _, name := range names {
		expression, usesMath, usesTime, err := generatedSchemaDescriptorExpression(schemas[name])
		if err != nil {
			return "", false, false, compiler.SourceError(compiler.Position{File: name}, "precompiled build cannot emit schema registry entry %q: %v", name, err)
		}
		fmt.Fprintf(&source, "\t%s: %s,\n", strconv.Quote(name), expression)
		needsMath = needsMath || usesMath
		needsTime = needsTime || usesTime
	}
	source.WriteString("}\n\nfunc generatedSchemaRegistry() map[string]schemaruntime.Schema {\n\treturn generatedSchemaRegistryData\n}\n\nfunc generatedSchemaRegistryPointer(name string) *schemaruntime.Schema {\n\tschema, exists := generatedSchemaRegistryData[name]\n\tif !exists {\n\t\treturn nil\n\t}\n\treturn &schema\n}\n")
	return source.String(), needsMath, needsTime, nil
}

func generatedSchemaDescriptorExpression(schema schemaruntime.Schema) (expression string, importsMath, importsTime bool, generationErr error) {
	var source strings.Builder
	fmt.Fprintf(&source, "schemaruntime.Schema{Name:%s,Fields:[]schemaruntime.Field{", strconv.Quote(schema.Name))
	needsMath := false
	needsTime := false
	for _, field := range schema.Fields {
		kind, err := generatedSchemaKindExpression(field.Kind)
		if err != nil {
			return "", false, false, err
		}
		nestedExpression := "nil"
		if field.Nested != nil {
			var nestedMath, nestedTime bool
			nestedExpression, nestedMath, nestedTime, err = generatedSchemaDescriptorExpression(*field.Nested)
			if err != nil {
				return "", false, false, fmt.Errorf("field %q nested schema: %w", field.Name, err)
			}
			nestedExpression = "&" + nestedExpression
			needsMath = needsMath || nestedMath
			needsTime = needsTime || nestedTime
		}
		defaultExpression := "nil"
		if field.HasDefault {
			var usesMath bool
			defaultExpression, usesMath, err = generatedSchemaDefaultExpression(field.Default)
			if err != nil {
				return "", false, false, fmt.Errorf("field %q: %w", field.Name, err)
			}
			needsMath = needsMath || usesMath
			needsTime = needsTime || field.Kind == schemaruntime.KindDuration
		}
		var enumSource strings.Builder
		enumSource.WriteString("[]string{")
		for _, value := range field.EnumValues {
			enumSource.WriteString(strconv.Quote(value))
			enumSource.WriteByte(',')
		}
		enumSource.WriteByte('}')
		fmt.Fprintf(&source, "{Name:%s,JSONName:%s,Kind:%s,Slice:%t,Nested:%s,Required:%t,Validate:%s,HasDefault:%t,Default:%s,Map:%t,Pointer:%t,EnumValues:%s},",
			strconv.Quote(field.Name), strconv.Quote(field.JSONName), kind, field.Slice, nestedExpression, field.Required,
			strconv.Quote(field.Validate), field.HasDefault, defaultExpression, field.Map, field.Pointer, enumSource.String())
	}
	source.WriteString("}}")
	return source.String(), needsMath, needsTime, nil
}

func generatedSchemaKindExpression(kind schemaruntime.Kind) (string, error) {
	switch kind {
	case schemaruntime.KindString:
		return "schemaruntime.KindString", nil
	case schemaruntime.KindNumber:
		return "schemaruntime.KindNumber", nil
	case schemaruntime.KindBool:
		return "schemaruntime.KindBool", nil
	case schemaruntime.KindAny:
		return "schemaruntime.KindAny", nil
	case schemaruntime.KindDuration:
		return "schemaruntime.KindDuration", nil
	case schemaruntime.KindObject:
		return "schemaruntime.KindObject", nil
	case schemaruntime.KindSecret:
		return "schemaruntime.KindSecret", nil
	default:
		return "", fmt.Errorf("unknown generated schema kind %d", kind)
	}
}

func generatedSchemaDefaultExpression(value any) (expression string, importsMath bool, generationErr error) {
	switch value := value.(type) {
	case nil:
		return "nil", false, nil
	case string:
		return strconv.Quote(value), false, nil
	case bool:
		return strconv.FormatBool(value), false, nil
	case time.Duration:
		return fmt.Sprintf("time.Duration(%d)", int64(value)), false, nil
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return fmt.Sprintf("%T(%d)", value, value), false, nil
	case float32:
		return generatedTypedFloat32Expression(value)
	case float64:
		return generatedTypedFloat64Expression(value)
	case map[string]any:
		return generatedSchemaMapDefaultExpression(value)
	case []any:
		return generatedSchemaSliceDefaultExpression(value)
	default:
		return "", false, fmt.Errorf("default value type %T is outside the supported generated subset", value)
	}
}

func generatedSchemaMapDefaultExpression(values map[string]any) (expression string, importsMath bool, generationErr error) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var source strings.Builder
	source.WriteString("map[string]any{")
	needsMath := false
	for _, key := range keys {
		expression, usesMath, err := generatedSchemaDefaultExpression(values[key])
		if err != nil {
			return "", false, err
		}
		fmt.Fprintf(&source, "%s:%s,", strconv.Quote(key), expression)
		needsMath = needsMath || usesMath
	}
	source.WriteByte('}')
	return source.String(), needsMath, nil
}

func generatedSchemaSliceDefaultExpression(values []any) (expression string, importsMath bool, generationErr error) {
	var source strings.Builder
	source.WriteString("[]any{")
	needsMath := false
	for _, item := range values {
		expression, usesMath, err := generatedSchemaDefaultExpression(item)
		if err != nil {
			return "", false, err
		}
		source.WriteString(expression)
		source.WriteByte(',')
		needsMath = needsMath || usesMath
	}
	source.WriteByte('}')
	return source.String(), needsMath, nil
}

func generatedTypedFloat32Expression(value float32) (expression string, importsMath bool, generationErr error) {
	switch {
	case math.IsNaN(float64(value)):
		return "float32(math.NaN())", true, nil
	case math.IsInf(float64(value), 1):
		return "float32(math.Inf(1))", true, nil
	case math.IsInf(float64(value), -1):
		return "float32(math.Inf(-1))", true, nil
	case value == 0 && math.Signbit(float64(value)):
		return "float32(math.Copysign(0, -1))", true, nil
	default:
		return "float32(" + strconv.FormatFloat(float64(value), 'g', -1, 32) + ")", false, nil
	}
}

func generatedTypedFloat64Expression(value float64) (expression string, importsMath bool, generationErr error) {
	switch {
	case math.IsNaN(value):
		return "math.NaN()", true, nil
	case math.IsInf(value, 1):
		return "math.Inf(1)", true, nil
	case math.IsInf(value, -1):
		return "math.Inf(-1)", true, nil
	case value == 0 && math.Signbit(value):
		return "math.Copysign(0, -1)", true, nil
	default:
		return "float64(" + strconv.FormatFloat(value, 'g', -1, 64) + ")", false, nil
	}
}

func generatedLiteralExpression(value any) (string, error) {
	switch value := value.(type) {
	case nil:
		return "nil", nil
	case string:
		return strconv.Quote(value), nil
	case bool:
		return strconv.FormatBool(value), nil
	case int64:
		return fmt.Sprintf("int64(%d)", value), nil
	case float64:
		return generatedFloatExpression(value)
	default:
		return "", fmt.Errorf("literal type %T is outside the supported scalar set", value)
	}
}

func generatedFloatExpression(value float64) (string, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "", errors.New("non-finite numbers are not supported")
	}
	return "float64(" + strconv.FormatFloat(value, 'g', -1, 64) + ")", nil
}

func generatedNativeValueExpression(value any) (sourceExpr string, importsMath, importsTime bool, generationErr error) {
	switch value := value.(type) {
	case string:
		return strconv.Quote(value), false, false, nil
	case int:
		return fmt.Sprintf("int(%d)", value), false, false, nil
	case float64:
		expression, needsMath, err := generatedTypedFloat64Expression(value)
		return expression, needsMath, false, err
	case bool:
		return strconv.FormatBool(value), false, false, nil
	case time.Duration:
		return fmt.Sprintf("time.Duration(%d)", int64(value)), false, true, nil
	case map[string][]byte:
		return generatedBytesMapExpression(value), false, false, nil
	case xfile.Ref:
		return generatedFileReferenceExpression(value), false, false, nil
	default:
		return "", false, false, fmt.Errorf("native value type %T is outside the supported string, int, float64, bool, duration, embedded file, and embedded directory subset", value)
	}
}

func generatedBytesMapExpression(values map[string][]byte) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var fileList strings.Builder
	for _, key := range keys {
		fmt.Fprintf(&fileList, "%s,", strconv.Quote(key))
	}
	return fmt.Sprintf("generatedEmbeddedDirectory(%s, []string{%s})", strconv.Quote(embeddedAssetKey(values)), fileList.String())
}

// embeddedAssetKey derives a deterministic, filesystem-safe directory key from
// the exact contents of an embedded directory asset map.
func embeddedAssetKey(values map[string][]byte) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	digest := sha256.New()
	for _, key := range keys {
		_, _ = digest.Write([]byte(key))
		_, _ = digest.Write([]byte{0})
		_, _ = digest.Write(values[key])
		_, _ = digest.Write([]byte{0})
	}
	return "asset_" + hex.EncodeToString(digest.Sum(nil))[:16]
}

func generatedEmbeddedAssets(meta map[string]any) (assets map[string][]byte, sourceCode string) {
	directories, ok := meta["embed_directories"].(map[string]map[string][]byte)
	if !ok || len(directories) == 0 {
		return nil, ""
	}
	assets = make(map[string][]byte)
	var source strings.Builder
	source.WriteString("package main\n\nimport (\n\t\"embed\"\n\t\"fmt\"\n)\n\n")
	keys := make([]string, 0, len(directories))
	for _, files := range directories {
		key := embeddedAssetKey(files)
		if _, exists := assets[key]; exists {
			continue
		}
		keys = append(keys, key)
		for path, data := range files {
			assets[key+"/"+path] = append([]byte(nil), data...)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		fmt.Fprintf(&source, "//go:embed embedded_assets/%s/*\nvar embeddedAsset_%s embed.FS\n\n", key, key)
	}
	source.WriteString("var generatedEmbeddedAssetFS = map[string]embed.FS{\n")
	for _, key := range keys {
		fmt.Fprintf(&source, "\t%s: embeddedAsset_%s,\n", strconv.Quote(key), key)
	}
	source.WriteString("}\n\n")
	source.WriteString(`func generatedEmbeddedDirectory(key string, files []string) map[string][]byte {
	fsys, ok := generatedEmbeddedAssetFS[key]
	if !ok {
		panic(fmt.Sprintf("embedded assets %q are missing from generated binary", key))
	}
	result := make(map[string][]byte, len(files))
	for _, path := range files {
		data, err := fsys.ReadFile("embedded_assets/" + key + "/" + path)
		if err != nil {
			panic(fmt.Sprintf("read embedded asset %q: %v", path, err))
		}
		result[path] = data
	}
	return result
}
`)
	return assets, source.String()
}

func generatedFileReferenceExpression(ref xfile.Ref) string {
	return fmt.Sprintf("runner.GeneratedFileReference(%s, %s, %s, %s, %d)",
		strconv.Quote(string(ref.Provider)),
		strconv.Quote(string(ref.ID)),
		strconv.Quote(string(ref.Version)),
		strconv.Quote(string(ref.ExpectedDigest)),
		int64(ref.ExpectedSize),
	)
}

func generatedValueExpression(value *compiler.Value) (sourceExpr string, importsMath, importsTime bool, generationErr error) {
	if value == nil {
		return "nil", false, false, nil
	}
	if !generatedStaticValueAllowed(value) {
		return "", false, false, errors.New("value is a reference, expression, spread, or other non-literal")
	}
	switch value.Kind {
	case compiler.ValueString:
		return strconv.Quote(value.Str), false, false, nil
	case compiler.ValueBare, compiler.ValueRef, compiler.ValueExpression:
		return "", false, false, fmt.Errorf("value kind %d is a bare symbol, reference, or expression outside the supported literal set", value.Kind)
	case compiler.ValueNumber:
		expression, err := generatedFloatExpression(value.Num)
		return expression, false, false, err
	case compiler.ValueBool:
		return strconv.FormatBool(value.Bool), false, false, nil
	case compiler.ValueNull:
		return "nil", false, false, nil
	case compiler.ValueTyped:
		return generatedNativeValueExpression(value.Typed)
	case compiler.ValueMap:
		if len(value.Spreads) != 0 {
			return "", false, false, errors.New("object spreads are outside the supported generated subset")
		}
		var source strings.Builder
		source.WriteString("map[string]any{")
		needsMath := false
		needsTime := false
		for _, entry := range value.Map {
			expression, usesMath, usesTime, err := generatedValueExpression(entry.Value)
			if err != nil {
				return "", false, false, err
			}
			fmt.Fprintf(&source, "%s: %s,", strconv.Quote(entry.Key), expression)
			needsMath = needsMath || usesMath
			needsTime = needsTime || usesTime
		}
		source.WriteString("}")
		return source.String(), needsMath, needsTime, nil
	case compiler.ValueSlice:
		var source strings.Builder
		source.WriteString("[]any{")
		needsMath := false
		needsTime := false
		for _, item := range value.Slice {
			expression, usesMath, usesTime, err := generatedValueExpression(item)
			if err != nil {
				return "", false, false, err
			}
			source.WriteString(expression)
			source.WriteByte(',')
			needsMath = needsMath || usesMath
			needsTime = needsTime || usesTime
		}
		source.WriteString("}")
		return source.String(), needsMath, needsTime, nil
	default:
		return "", false, false, fmt.Errorf("value kind %d is outside the supported literal set", value.Kind)
	}
}

//nolint:gocyclo // Emits all generated metadata sections.
func emitGeneratedKernelProgram(steps []generatedKernelStep, meta generatedCompileMetadata, commandTargetsOption ...[]generatedCommandTarget) string {
	var source strings.Builder
	source.WriteString("func generatedRuntimeMetadata() map[string]any {\n")
	source.WriteString("\tcompileMeta := map[string]any{}\n")
	if len(meta.config) > 0 {
		keys := make([]string, 0, len(meta.config))
		for key := range meta.config {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		source.WriteString("\tcompileMeta[\"config\"] = map[string]string{\n")
		for _, key := range keys {
			fmt.Fprintf(&source, "\t\t%s: %s,\n", strconv.Quote(key), strconv.Quote(meta.config[key]))
		}
		source.WriteString("\t}\n")
	} else if meta.strict {
		source.WriteString("\tcompileMeta[\"config\"] = map[string]string{\"strict\": \"true\"}\n")
	}
	if len(meta.configCLI) > 0 {
		keys := make([]string, 0, len(meta.configCLI))
		for key := range meta.configCLI {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		source.WriteString("\tcompileMeta[\"generated.config_cli_defaults\"] = map[string]string{\n")
		for _, key := range keys {
			fmt.Fprintf(&source, "\t\t%s: %s,\n", strconv.Quote(key), strconv.Quote(meta.configCLI[key]))
		}
		source.WriteString("\t}\n")
	}
	if meta.hasDescription {
		fmt.Fprintf(&source, "\tcompileMeta[\"description\"] = %s\n", strconv.Quote(meta.description))
	}
	if meta.hasVersion {
		fmt.Fprintf(&source, "\tcompileMeta[\"version\"] = %s\n", strconv.Quote(meta.version))
	}
	if meta.hasNFlowVersion {
		fmt.Fprintf(&source, "\tcompileMeta[\"nflow_version\"] = %s\n", strconv.Quote(meta.nflowVersion))
	}
	if meta.hasOnError {
		fmt.Fprintf(&source, "\tcompileMeta[%s] = onerruntime.GeneratedRouting{ElseTarget: %s, Rules: []onerruntime.KindRule{\n",
			strconv.Quote(onerruntime.GeneratedRoutingMetadataKey), strconv.Quote(meta.onErrorRouting.ElseTarget))
		for _, rule := range meta.onErrorRouting.Rules {
			if rule.Match != "" {
				fmt.Fprintf(&source, "\t\t{Target: %s, Match: %s},\n", strconv.Quote(rule.Target), rule.Match)
				continue
			}
			fmt.Fprintf(&source, "\t\t{Kind: %s, Target: %s},\n", strconv.Quote(string(rule.Kind)), strconv.Quote(rule.Target))
		}
		source.WriteString("\t}}\n")
	}
	if len(meta.assertions) > 0 {
		source.WriteString("\tcompileMeta[runner.GeneratedAssertionsMetadataKey] = []runner.GeneratedAssertion{\n")
		for _, assertion := range meta.assertions {
			fmt.Fprintf(&source, "\t\t{Source: %s, Position: compiler.Position{File: %s, Line: %d, Col: %d}, ReferencesActions: %t, Evaluate: %s},\n",
				strconv.Quote(assertion.Source), strconv.Quote(assertion.Position.File), assertion.Position.Line, assertion.Position.Col,
				assertion.ReferencesActions, assertion.Code)
		}
		source.WriteString("\t}\n")
	}
	if meta.hasSymbols {
		fmt.Fprintf(&source, "\tcompileMeta[\"symbols\"] = %s\n", meta.symbolsExpr)
	}
	if len(meta.approvals) > 0 {
		source.WriteString("\tcompileMeta[\"approvals\"] = []flowapproval.Declaration{\n")
		for _, declaration := range meta.approvals {
			fmt.Fprintf(&source, "\t\t{Name:%s,Role:%s,Reason:%s,Expires:time.Duration(%d)},\n",
				strconv.Quote(declaration.Name), strconv.Quote(declaration.Role), strconv.Quote(declaration.Reason), int64(declaration.Expires))
		}
		source.WriteString("\t}\n")
	}
	writeGeneratedHooksMetadata(&source, meta)
	if meta.hasRequirements {
		source.WriteString("\tcompileMeta[\"require\"] = []map[string]any{\n")
		for i := range meta.requirements {
			requirement := &meta.requirements[i]
			fmt.Fprintf(&source, "\t\t{\"Import\": %s, \"PackagePath\": %s, \"Alias\": %s, \"Version\": %s, \"ResolvedVersion\": %s, \"ModulePath\": %s, \"IsLoose\": %t, \"LooseID\": %s, \"Options\": %s},\n",
				strconv.Quote(requirement.Import), strconv.Quote(requirement.PackagePath), strconv.Quote(requirement.Alias),
				strconv.Quote(requirement.Version), strconv.Quote(requirement.ResolvedVersion), strconv.Quote(requirement.ModulePath),
				requirement.IsLoose, strconv.Quote(requirement.LooseID), goStringMapLiteral(requirement.Options))
		}
		source.WriteString("\t}\n")
	}
	if len(meta.eventRoutes) > 0 {
		source.WriteString("\tcompileMeta[flowevents.GeneratedRoutesMetadataKey] = []flowevents.GeneratedRoute{\n")
		for _, route := range meta.eventRoutes {
			if route.PipelineAction != "" {
				fmt.Fprintf(&source, "\t\t{EventName:%s, SinkName:%s, Pipeline:%s},\n",
					strconv.Quote(route.EventName), strconv.Quote(route.SinkName), route.PipelineAction)
				continue
			}
			fmt.Fprintf(&source, "\t\t{EventName:%s, SinkName:%s},\n", strconv.Quote(route.EventName), strconv.Quote(route.SinkName))
		}
		source.WriteString("\t}\n")
	}
	if len(meta.datasets) > 0 {
		source.WriteString("\tcompileMeta[flowdata.DatasetsMetadataKey] = map[string]flowdata.Dataset{\n")
		for _, dataset := range meta.datasets {
			fmt.Fprintf(&source, "\t\t%s: {Name:%s, Source:%s},\n",
				strconv.Quote(dataset.Name), strconv.Quote(dataset.Name), strconv.Quote(dataset.Source))
		}
		source.WriteString("\t}\n")
	}
	if meta.hasSourceLines {
		source.WriteString("\tcompiler.SetSourceLines(compileMeta, []compiler.SourceLine{\n")
		for _, line := range meta.sourceLines {
			source.WriteString("\t\t{Origins: []compiler.Position{")
			for _, origin := range line.Origins {
				fmt.Fprintf(&source, "{File: %s, Line: %d, Col: %d},", strconv.Quote(origin.File), origin.Line, origin.Col)
			}
			source.WriteString("}},\n")
		}
		source.WriteString("\t})\n")
	}
	source.WriteString("\treturn compileMeta\n}\n\nfunc generatedKernelProgram() action.AnyAction {\n")
	if len(commandTargetsOption) != 0 && len(commandTargetsOption[0]) != 0 {
		source.WriteString("\treturn runner.NewGeneratedCommandDispatch(map[string]runner.GeneratedCommandTarget{\n")
		for _, target := range commandTargetsOption[0] {
			fmt.Fprintf(&source, "\t\t%s: {PipelineName: %s, HasSchema: %t, Action: %s},\n",
				strconv.Quote(target.CommandName), strconv.Quote(target.PipelineName),
				target.HasSchema, target.ActionExpr)
		}
		source.WriteString("\t})\n}\n")
		return source.String()
	}
	for i, step := range steps {
		if i == 0 {
			fmt.Fprintf(&source, "\tvar program action.AnyAction = %s\n", step.actionExpr)
			continue
		}
		fmt.Fprintf(&source, "\tprogram = action.PipeAny(%s, program, %s).Build()\n", strconv.Quote("flow.generated.pipe"), step.actionExpr)
	}
	if len(steps) == 0 {
		source.WriteString("\treturn runner.NewGeneratedEmptyProgram()\n}\n")
	} else {
		source.WriteString("\treturn program\n}\n")
	}
	return source.String()
}

func writeGeneratedHooksMetadata(source *strings.Builder, meta generatedCompileMetadata) {
	if !meta.hasHooks {
		return
	}
	source.WriteString("\tcompileMeta[\"hooks\"] = []string{")
	for _, hookName := range meta.hooks {
		source.WriteString(strconv.Quote(hookName))
		source.WriteByte(',')
	}
	source.WriteString("}\n")
}

func generatedCompileMetadataFrom(meta map[string]any, sourceName string) (generatedCompileMetadata, error) {
	var out generatedCompileMetadata
	routing, hasOnError, _, onErrorErr := generatedOnErrorRouting(meta)
	if onErrorErr != nil {
		return generatedCompileMetadata{}, onErrorErr
	}
	out.onErrorRouting = routing
	out.hasOnError = hasOnError
	// @config references are resolved at compile time. strict also changes
	// runtime behavior, so it has to reach the generated program.
	out.strict = compiler.IsStrictConfig(meta)
	if cfg, ok := meta["config"].(map[string]string); ok && len(cfg) > 0 {
		out.config = maps.Clone(cfg)
	}
	out.approvals = flowapproval.DeclarationsFromMeta(meta)
	for _, field := range []struct {
		key   string
		dst   *string
		found *bool
	}{
		{key: descriptionExtensionName, dst: &out.description, found: &out.hasDescription},
		{key: "version", dst: &out.version, found: &out.hasVersion},
		{key: "nflow_version", dst: &out.nflowVersion, found: &out.hasNFlowVersion},
	} {
		value, exists := meta[field.key]
		if !exists {
			continue
		}
		text, ok := value.(string)
		if !ok {
			return generatedCompileMetadata{}, fmt.Errorf("precompiled build cannot preserve %q metadata of type %T; use nflow build --embedded", field.key, value)
		}
		*field.dst = text
		*field.found = true
	}
	if value, exists := meta["require"]; exists {
		requirements, ok := value.([]flowrequire.Requirement)
		if !ok {
			return generatedCompileMetadata{}, fmt.Errorf("precompiled build cannot preserve @require metadata of type %T; use nflow build --embedded", value)
		}
		out.hasRequirements = true
		out.requirements = make([]flowrequire.Requirement, len(requirements))
		for i := range requirements {
			out.requirements[i] = requirements[i]
			if requirements[i].Options != nil {
				out.requirements[i].Options = make(map[string]string, len(requirements[i].Options))
				maps.Copy(out.requirements[i].Options, requirements[i].Options)
			}
		}
	}
	if sourceLines := compiler.SourceLinesFromMeta(meta); sourceLines != nil {
		out.hasSourceLines = true
		out.sourceLines = make([]compiler.SourceLine, len(sourceLines))
		for i := range sourceLines {
			out.sourceLines[i].Origins = append([]compiler.Position(nil), sourceLines[i].Origins...)
			for j := range out.sourceLines[i].Origins {
				if sourceName != "" {
					out.sourceLines[i].Origins[j].File = sourceName
				}
			}
		}
	}
	if value, exists := meta["hooks"]; exists && value != nil {
		hooks, ok := value.([]string)
		if !ok {
			return generatedCompileMetadata{}, fmt.Errorf("precompiled build cannot preserve @hook metadata of type %T; use nflow build --embedded", value)
		}
		out.hasHooks = len(hooks) != 0
		out.hooks = append([]string(nil), hooks...)
	}
	return out, nil
}

func generatedProgramSource(program generatedKernelProgram, artifactHash string) string {
	var source strings.Builder
	source.WriteString(`package main

import (
	"github.com/nexssp/kernel/action"
	"github.com/nexssp/flow/compiler"
	`)
	if program.needsApproval {
		source.WriteString("\tflowapproval \"github.com/nexssp/flow/extensions/approval\"\n")
	}
	if program.needsEach {
		source.WriteString("\tgeneratedeach \"github.com/nexssp/flow/runner/generatedeach\"\n")
	}
	if program.needsFlowruntime {
		source.WriteString("\t\"github.com/nexssp/flow/flowruntime\"\n")
	}
	if program.needsMath {
		source.WriteString("\t\"math\"\n")
	}
	if program.needsTime {
		source.WriteString("\t\"time\"\n")
	}
	if program.needsSchemaRuntime {
		source.WriteString("\tschemaruntime \"github.com/nexssp/flow/extensions/schema/runtime\"\n")
	}
	if program.needsOnErrorRuntime {
		source.WriteString("\tonerruntime \"github.com/nexssp/flow/extensions/on_error/runtime\"\n")
	}
	if program.needsEvents {
		source.WriteString("\tflowevents \"github.com/nexssp/flow/extensions/events\"\n")
	}
	if program.needsData {
		source.WriteString("\tflowdata \"github.com/nexssp/flow/extensions/data\"\n")
	}
	if program.needsOnErrorContext || program.needsContext {
		source.WriteString("\t\"context\"\n")
	}
	source.WriteString(`	"github.com/nexssp/flow/runner"
)

`)
	if strings.Contains(program.graphSource, "generatedCircuitBreakers") {
		source.WriteString("var generatedCircuitBreakers = action.NewCircuitBreakerRegistry()\n\n")
	}
	source.WriteString(program.graphSource)
	if program.functionRegistrySource != "" {
		source.WriteString(program.functionRegistrySource)
	}
	if program.schemaRegistrySource != "" {
		source.WriteString(program.schemaRegistrySource)
	}
	source.WriteString("\nfunc buildGeneratedProgram(cfg runner.GeneratedConfig) (runner.GeneratedProgram, error) {\n\tmeta := generatedRuntimeMetadata()\n\tmeta[\"generated.atom_names\"] = []string{")
	for _, name := range program.atomNames {
		source.WriteString(strconv.Quote(name))
		source.WriteByte(',')
	}
	source.WriteString("}\n")
	fmt.Fprintf(&source, "\treturn runner.NewGeneratedProgram(%s, %s, meta, generatedKernelProgram(), cfg.PipelineWrappers...)\n}\n",
		strconv.Quote(program.sourceName), strconv.Quote(artifactHash))
	return source.String()
}
