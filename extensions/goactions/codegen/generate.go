package codegen

import (
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/scanner"
	"go/token"
	"maps"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/mod/module"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/secret"
	"github.com/nexssp/flow/extensions/goactions/internal/model"
	"github.com/nexssp/flow/extensions/schema"
)

const generatedPackage = "internal/goactions"

const (
	// GeneratedImportPath is the package path used by generated harness and executable modules.
	GeneratedImportPath = "nflow-harness/" + generatedPackage
	// GeneratedBundleID identifies the runtime bundle containing inline @go actions.
	GeneratedBundleID = "goactions.generated"
)

// File is one generated source file staged into the standalone build.
type File struct {
	Path    string
	Content string
}

// Generated is the isolated package source produced for source-defined actions.
type Generated struct {
	Files   []File
	Imports []GoImport
}

// GoImport identifies one import in a source-defined handler.
type GoImport struct {
	Action   string
	Path     string
	Position compiler.Position
}

// ActionPlan contains one validated handler and its schema endpoints.
type ActionPlan struct {
	Source       model.ActionSource
	InputSchema  schema.Schema
	OutputSchema schema.Schema
	ImportPaths  []string
	function     *ast.FuncDecl
	imports      []importSpec
}

// Plan is the shared, validated view used by lint/materialization and builds.
type Plan struct {
	Actions      []ActionPlan
	Schemas      []schema.Schema
	schemaByName map[string]schema.Schema
	localSchemas map[string]struct{}
	Namespace    string
}

// ParseAndValidate parses every action body, resolves its schema types, checks
// imports and signatures, and produces the contracts used by strict analysis.
func ParseAndValidate(meta map[string]any) (Plan, error) {
	return ParseAndValidateModule(meta, "")
}

// ParseAndValidateModule validates one source module while retaining its Flow
// include namespace for action contracts and visible schema references.
func ParseAndValidateModule(meta map[string]any, namespace string) (Plan, error) {
	actions := model.ActionsFromMeta(meta)
	localSchemas := schema.SchemasFromMap(meta)
	schemas := schema.VisibleSchemasFromMeta(meta)
	schemaByName, err := indexSchemas(schemas)
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{Schemas: schemas, schemaByName: schemaByName, localSchemas: make(map[string]struct{}, len(localSchemas)), Namespace: namespace}
	for _, declared := range localSchemas {
		plan.localSchemas[declared.Name] = struct{}{}
	}
	if len(actions) == 0 {
		return plan, nil
	}
	goNames, err := validateActionNames(actions)
	if err != nil {
		return Plan{}, err
	}
	plan.Actions, err = validateActionPlans(actions, schemaByName)
	if err != nil {
		return Plan{}, err
	}
	usedSchemas, err := plan.usedSchemas()
	if err != nil {
		return Plan{}, err
	}
	if err := validateUsedSchemaNames(usedSchemas, goNames); err != nil {
		return Plan{}, err
	}
	if err := validateActionImportAliases(plan.Actions, usedSchemas); err != nil {
		return Plan{}, err
	}
	return plan, nil
}

func indexSchemas(schemas []schema.Schema) (map[string]schema.Schema, error) {
	byName := make(map[string]schema.Schema, len(schemas))
	for _, declared := range schemas {
		if _, exists := byName[declared.Name]; exists {
			return nil, compiler.SourceError(schemaPosition(declared), "@go: duplicate schema %q", declared.Name)
		}
		byName[declared.Name] = declared
	}
	return byName, nil
}

func validateActionNames(actions []model.ActionSource) (map[string]compiler.Position, error) {
	actionNames := make(map[string]compiler.Position, len(actions))
	goNames := make(map[string]compiler.Position, len(actions))
	for _, source := range actions {
		if !model.ValidActionName(source.Name) {
			return nil, compiler.SourceError(source.Position, "@go action name %q cannot be exported as a Go handler", source.Name)
		}
		if prior, exists := actionNames[source.Name]; exists {
			return nil, compiler.SourceError(source.Position, "duplicate @go action %q (first declared at %s:%d)", source.Name, prior.File, prior.Line)
		}
		actionNames[source.Name] = source.Position
		if prior, exists := goNames[source.Function]; exists {
			return nil, compiler.SourceError(source.Position, "@go action %q handler %q conflicts with another generated declaration at %s:%d", source.Name, source.Function, prior.File, prior.Line)
		}
		if isGeneratedPackageName(source.Function) {
			return nil, compiler.SourceError(source.Position, "@go action %q handler %q conflicts with generated package declarations", source.Name, source.Function)
		}
		goNames[source.Function] = source.Position
	}
	return goNames, nil
}

func validateActionPlans(actions []model.ActionSource, schemas map[string]schema.Schema) ([]ActionPlan, error) {
	plans := make([]ActionPlan, 0, len(actions))
	for _, source := range actions {
		actionPlan, err := validateAction(source, schemas)
		if err != nil {
			return nil, err
		}
		for _, declared := range []schema.Schema{actionPlan.InputSchema, actionPlan.OutputSchema} {
			if err := validateActionSchema(declared, schemas, make(map[string]bool)); err != nil {
				return nil, err
			}
		}
		plans = append(plans, actionPlan)
	}
	return plans, nil
}

func validateUsedSchemaNames(schemas []schema.Schema, goNames map[string]compiler.Position) error {
	helperNames := make(map[string]struct{}, len(schemas)*2)
	for index := range schemas {
		helperNames[fmt.Sprintf("_flowSchema%d", index)] = struct{}{}
		helperNames[fmt.Sprintf("_flowSchemaAlias%d", index)] = struct{}{}
	}
	for _, declared := range schemas {
		if strings.Contains(declared.Name, ".") {
			continue
		}
		if !validGoIdentifier(declared.Name) {
			return compiler.SourceError(schemaPosition(declared), "@go: schema %q cannot be represented as a Go type", declared.Name)
		}
		if position, exists := goNames[declared.Name]; exists {
			return compiler.SourceError(position, "@go action handler %q conflicts with @schema type %q", declared.Name, declared.Name)
		}
		if declared.Name == "Bundle" || declared.Name == "RuntimeBundle" {
			return compiler.SourceError(schemaPosition(declared), "@go: schema type %q conflicts with generated package glue", declared.Name)
		}
		if isGeneratedPackageName(declared.Name) {
			return compiler.SourceError(schemaPosition(declared), "@go: schema type %q conflicts with generated package declarations", declared.Name)
		}
		if _, exists := helperNames[declared.Name]; exists {
			return compiler.SourceError(schemaPosition(declared), "@go: schema type %q conflicts with generated helper declarations", declared.Name)
		}
	}
	return nil
}

func validateActionImportAliases(actions []ActionPlan, schemas []schema.Schema) error {
	handlers := make(map[string]struct{}, len(actions))
	for index := range actions {
		declaration := &actions[index]
		handlers[declaration.Source.Function] = struct{}{}
	}
	schemaNames := make(map[string]struct{}, len(schemas))
	for _, declared := range schemas {
		schemaNames[declared.Name] = struct{}{}
	}
	for index := range actions {
		action := &actions[index]
		for _, imported := range action.imports {
			if isGeneratedPackageName(imported.Alias) {
				return compiler.SourceError(action.Source.Position, "@go action %q import alias %q conflicts with generated package declarations", action.Source.Name, imported.Alias)
			}
			if _, exists := handlers[imported.Alias]; exists {
				return compiler.SourceError(action.Source.Position, "@go action %q import alias %q conflicts with a generated handler", action.Source.Name, imported.Alias)
			}
			if _, exists := schemaNames[imported.Alias]; exists {
				return compiler.SourceError(action.Source.Position, "@go action %q import alias %q conflicts with generated @schema type", action.Source.Name, imported.Alias)
			}
		}
	}
	return nil
}

// Contracts returns the compile-time input/output schemas keyed by Flow action name.
func (plan Plan) Contracts() map[string]compiler.CapabilityContract {
	contracts := make(map[string]compiler.CapabilityContract, len(plan.Actions))
	for index := range plan.Actions {
		action := &plan.Actions[index]
		input := plan.typeDescriptor(action.InputSchema, true)
		output := plan.typeDescriptor(action.OutputSchema, false)
		contracts[action.Source.Name] = compiler.CapabilityContract{
			Name:          qualifiedGoActionName(plan.Namespace, action.Source.Name),
			Input:         input,
			Output:        output,
			IsolatedInput: false,
		}
	}
	return contracts
}

// ActionPosition returns the original declaration position for diagnostics.
func (plan Plan) ActionPosition(name string) compiler.Position {
	for index := range plan.Actions {
		action := &plan.Actions[index]
		if action.Source.Name == name {
			return action.Source.Position
		}
	}
	return compiler.Position{}
}

// Generate emits a schema file, one raw action file per action, and formatted
// package glue. User function source is kept verbatim and receives a //line map.
func Generate(meta map[string]any, sourceName string) (Generated, error) {
	return generateModule(meta, sourceName, "", generatedPackage, nil, nil)
}

func generateModule(meta map[string]any, sourceName, namespace, packageDir string, modulePackages map[string]string, requiredLocalSchemas map[string]struct{}) (Generated, error) {
	plan, err := ParseAndValidateModule(meta, namespace)
	if err != nil {
		return Generated{}, err
	}
	if len(plan.Actions) == 0 && len(requiredLocalSchemas) == 0 {
		return Generated{}, nil
	}
	schemas, localUsed, err := moduleSchemas(plan, requiredLocalSchemas)
	if err != nil {
		return Generated{}, err
	}
	err = validateModuleImportSchemaCollisions(schemas, localUsed, modulePackages)
	if err != nil {
		return Generated{}, err
	}
	schemaSource, err := generateSchemasForModuleWithImports(schemas, plan.schemaByName, localUsed, modulePackages)
	if err != nil {
		return Generated{}, err
	}
	var glue string
	if len(plan.Actions) > 0 {
		glue, err = generateBundleGlueForModule(plan.Actions, schemas, localUsed, namespace, modulePackages)
		if err != nil {
			return Generated{}, err
		}
	}
	generated := Generated{}
	if len(localUsed) > 0 || len(schemas) > 0 {
		generated.Files = append(generated.Files, File{Path: path.Join(packageDir, "schemas_gen.go"), Content: schemaSource})
	}
	for index := range plan.Actions {
		action := &plan.Actions[index]
		for _, imported := range action.imports {
			generated.Imports = append(generated.Imports, GoImport{
				Action: action.Source.Name, Path: imported.Path, Position: imported.Position,
			})
		}
		imports, importErr := moduleImportsForAction(*action, modulePackages)
		if importErr != nil {
			return Generated{}, importErr
		}
		content := generateActionFileWithImports(*action, sourceName, imports)
		generated.Files = append(generated.Files, File{
			Path:    path.Join(packageDir, fmt.Sprintf("action_%03d.go", index+1)),
			Content: content,
		})
	}
	if glue != "" {
		generated.Files = append(generated.Files, File{Path: path.Join(packageDir, "bundle_gen.go"), Content: glue})
	}
	return generated, nil
}

func moduleSchemas(plan Plan, requiredLocalSchemas map[string]struct{}) ([]schema.Schema, map[string]struct{}, error) {
	usedSchemas, err := plan.usedSchemas()
	if err != nil {
		return nil, nil, err
	}
	used := make(map[string]struct{}, len(usedSchemas)+len(requiredLocalSchemas))
	for _, declared := range usedSchemas {
		used[declared.Name] = struct{}{}
	}
	for _, declared := range plan.Schemas {
		if _, local := plan.localSchemas[declared.Name]; !local {
			continue
		}
		if _, required := requiredLocalSchemas[declared.Name]; required {
			used[declared.Name] = struct{}{}
		}
	}
	schemas := make([]schema.Schema, 0, len(used))
	localUsed := make(map[string]struct{}, len(used))
	for _, declared := range plan.Schemas {
		if _, exists := used[declared.Name]; !exists {
			continue
		}
		schemas = append(schemas, declared)
		if _, local := plan.localSchemas[declared.Name]; local {
			localUsed[declared.Name] = struct{}{}
		}
	}
	return schemas, localUsed, nil
}

func validateModuleImportSchemaCollisions(schemas []schema.Schema, localSchemas map[string]struct{}, modulePackages map[string]string) error {
	moduleImports := moduleImportsForSchemas(schemas, localSchemas, modulePackages)
	if len(moduleImports) == 0 {
		return nil
	}

	generatedSchemaImports := schemaGenerationImports(schemas, localSchemas, nil)
	fixedAliases := make(map[string]string, len(generatedSchemaImports))
	for _, imported := range generatedSchemaImports {
		fixedAliases[imported.Alias] = imported.Path
	}
	for _, imported := range moduleImports {
		if importPath, exists := fixedAliases[imported.Alias]; exists {
			position := schemaImportPositionForAlias(schemas, localSchemas, imported.Alias)
			return compiler.SourceError(position,
				"@go: include import alias %q conflicts with generated schema import %q; use a different @include AS alias",
				imported.Alias, importPath)
		}
	}
	return nil
}

func schemaImportPositionForAlias(schemas []schema.Schema, localSchemas map[string]struct{}, alias string) compiler.Position {
	for _, declared := range schemas {
		if _, local := localSchemas[declared.Name]; !local {
			continue
		}
		for fieldIndex := range declared.Fields {
			field := &declared.Fields[fieldIndex]
			if field.Kind != schema.KindStruct {
				continue
			}
			fieldAlias, _, qualified := strings.Cut(schemaTypeName(*field), ".")
			if qualified && fieldAlias == alias {
				return field.Position
			}
		}
	}
	return compiler.Position{}
}

func validateAction(source model.ActionSource, schemas map[string]schema.Schema) (ActionPlan, error) {
	if err := rejectMultiHopSchemaTypeInSignature(source); err != nil {
		return ActionPlan{}, err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, source.Name+".go", "package goactions\n"+source.Source, parser.AllErrors|parser.ParseComments)
	if err != nil {
		return ActionPlan{}, sourceErrorForParse(source, err)
	}
	function, imports, err := parseActionDeclarations(source, fset, file)
	if err != nil {
		return ActionPlan{}, err
	}
	if function.Recv != nil {
		return ActionPlan{}, compiler.SourceError(positionForNode(source, fset, function.Pos()), "@go action %q: method declarations are not supported; declare a package function", source.Name)
	}
	if function.Name.Name != source.Function {
		return ActionPlan{}, compiler.SourceError(positionForNode(source, fset, function.Name.Pos()), "@go action %q: expected function %s", source.Name, source.Function)
	}
	contextAlias := contextImportAlias(imports)
	if contextAlias == "" {
		return ActionPlan{}, compiler.SourceError(positionForNode(source, fset, function.Type.Pos()), "@go action %q must import context to use context.Context", source.Name)
	}
	inputName, outputName, err := validateSignature(source, fset, function, contextAlias, schemas)
	if err != nil {
		return ActionPlan{}, err
	}
	importPaths := make([]string, len(imports))
	for index, imported := range imports {
		importPaths[index] = imported.Path
	}
	return ActionPlan{Source: source, InputSchema: schemas[inputName], OutputSchema: schemas[outputName], ImportPaths: importPaths, function: function, imports: imports}, nil
}

func rejectMultiHopSchemaTypeInSignature(source model.ActionSource) error {
	goSource := "package goactions\n" + source.Source
	fset := token.NewFileSet()
	file := fset.AddFile(source.Name+".go", fset.Base(), len(goSource))
	var goScanner scanner.Scanner
	goScanner.Init(file, []byte(goSource), nil, scanner.ScanComments)
	type scannedToken struct {
		position token.Pos
		kind     token.Token
		literal  string
	}
	var tokens []scannedToken
	for {
		position, kind, literal := goScanner.Scan()
		if kind == token.EOF {
			break
		}
		if kind != token.COMMENT {
			tokens = append(tokens, scannedToken{position: position, kind: kind, literal: literal})
		}
	}
	for index, current := range tokens {
		if current.kind != token.FUNC || index+1 >= len(tokens) || tokens[index+1].kind != token.IDENT || tokens[index+1].literal != source.Function {
			continue
		}
		for signature := index + 2; signature < len(tokens) && tokens[signature].kind != token.LBRACE; signature++ {
			if tokens[signature].kind != token.IDENT {
				continue
			}
			parts := []string{tokens[signature].literal}
			last := signature
			for last+2 < len(tokens) && tokens[last+1].kind == token.PERIOD && tokens[last+2].kind == token.IDENT {
				parts = append(parts, tokens[last+2].literal)
				last += 2
			}
			if len(parts) > 2 {
				position := positionForNode(source, fset, tokens[signature].position)
				return rejectMultiHopSchemaType(position, fmt.Sprintf("@go action %q signature", source.Name), strings.Join(parts, "."))
			}
		}
	}
	return nil
}

func parseActionDeclarations(source model.ActionSource, fset *token.FileSet, file *ast.File) (*ast.FuncDecl, []importSpec, error) {
	if len(file.Decls) == 0 {
		return nil, nil, compiler.SourceError(source.Position, "@go action %q: expected exactly one handler function", source.Name)
	}
	var function *ast.FuncDecl
	var imports []importSpec
	seenImportPaths := make(map[string]compiler.Position)
	seenAliases := make(map[string]string)
	for _, declaration := range file.Decls {
		switch node := declaration.(type) {
		case *ast.FuncDecl:
			if function != nil {
				return nil, nil, compiler.SourceError(positionForNode(source, fset, node.Pos()), "@go action %q: exactly one function declaration is supported per block", source.Name)
			}
			function = node
		case *ast.GenDecl:
			parsed, err := parseImportDeclaration(source, fset, node, seenImportPaths, seenAliases)
			if err != nil {
				return nil, nil, err
			}
			imports = append(imports, parsed...)
		default:
			return nil, nil, compiler.SourceError(positionForNode(source, fset, declaration.Pos()), "@go action %q: unsupported Go declaration %T", source.Name, declaration)
		}
	}
	if function == nil {
		return nil, nil, compiler.SourceError(source.Position, "@go action %q: expected exactly one handler function", source.Name)
	}
	return function, imports, nil
}

func parseImportDeclaration(source model.ActionSource, fset *token.FileSet, declaration *ast.GenDecl, seenPaths map[string]compiler.Position, seenAliases map[string]string) ([]importSpec, error) {
	if declaration.Tok != token.IMPORT {
		return nil, compiler.SourceError(positionForNode(source, fset, declaration.Pos()), "@go action %q: only imports and one function declaration are supported", source.Name)
	}
	imports := make([]importSpec, 0, len(declaration.Specs))
	for _, spec := range declaration.Specs {
		imported, ok := spec.(*ast.ImportSpec)
		if !ok {
			return nil, compiler.SourceError(positionForNode(source, fset, spec.Pos()), "@go action %q: invalid import declaration", source.Name)
		}
		parsed, err := validateImport(source, fset, imported, seenPaths, seenAliases)
		if err != nil {
			return nil, err
		}
		imports = append(imports, parsed)
	}
	return imports, nil
}

func contextImportAlias(imports []importSpec) string {
	for _, imported := range imports {
		if imported.Path == "context" {
			if imported.Alias == "" {
				return "context"
			}
			return imported.Alias
		}
	}
	return ""
}

type importSpec struct {
	Path     string
	Alias    string
	Position compiler.Position
}

func validateImport(source model.ActionSource, fset *token.FileSet, spec *ast.ImportSpec, seenPaths map[string]compiler.Position, seenAliases map[string]string) (importSpec, error) {
	position := positionForNode(source, fset, spec.Pos())
	importPath, err := strconv.Unquote(spec.Path.Value)
	if err != nil {
		return importSpec{}, compiler.SourceError(position, "@go action %q has an invalid quoted import path: %v", source.Name, err)
	}
	if err := module.CheckImportPath(importPath); err != nil {
		return importSpec{}, compiler.SourceError(position, "@go action %q import %q is invalid: %v", source.Name, importPath, err)
	}
	if prior, exists := seenPaths[importPath]; exists {
		return importSpec{}, compiler.SourceError(position, "@go action %q imports %q more than once (first imported at %s:%d)", source.Name, importPath, prior.File, prior.Line)
	}
	seenPaths[importPath] = position
	alias := ""
	if spec.Name != nil {
		alias = spec.Name.Name
		if alias != "." && alias != "_" && !validGoIdentifier(alias) {
			return importSpec{}, compiler.SourceError(position, "@go action %q import alias %q is not a valid Go identifier", source.Name, alias)
		}
	}
	if importPath == "context" && (alias == "." || alias == "_") {
		return importSpec{}, compiler.SourceError(position, "@go action %q must import context with a usable package name for context.Context", source.Name)
	}
	if alias == "" {
		alias = defaultImportName(importPath)
	}
	if alias != "." && alias != "_" && !validGoIdentifier(alias) {
		return importSpec{}, compiler.SourceError(position, "@go action %q import %q needs an explicit valid package alias", source.Name, importPath)
	}
	if alias != "." && alias != "_" {
		if prior, exists := seenAliases[alias]; exists {
			return importSpec{}, compiler.SourceError(position, "@go action %q imports %q and %q with the same alias %q", source.Name, prior, importPath, alias)
		}
		seenAliases[alias] = importPath
	}
	return importSpec{Path: importPath, Alias: alias, Position: position}, nil
}

func validateSignature(source model.ActionSource, fset *token.FileSet, function *ast.FuncDecl, contextAlias string, schemas map[string]schema.Schema) (inputType, outputType string, err error) {
	position := positionForNode(source, fset, function.Type.Pos())
	if function.Type.TypeParams != nil {
		return "", "", compiler.SourceError(position, "@go action %q: generic handlers are not supported", source.Name)
	}
	if !validHandlerSignatureShape(function.Type) {
		return "", "", compiler.SourceError(position, "@go action %q handler signature must be func(context.Context, InputSchema) (OutputSchema, error)", source.Name)
	}
	first := function.Type.Params.List[0]
	if !validContextParameter(first, contextAlias) {
		return "", "", compiler.SourceError(positionForNode(source, fset, first.Pos()), "@go action %q first parameter must be named %s.Context", source.Name, contextAlias)
	}
	second := function.Type.Params.List[1]
	inputName, inputOK := namedSchemaIdentifier(second.Type)
	if !inputOK {
		inputName, inputOK = qualifiedSchemaIdentifier(second.Type)
	}
	if !inputOK || len(second.Names) > 1 {
		return "", "", compiler.SourceError(positionForNode(source, fset, second.Pos()), "@go action %q second parameter must be a named @schema type", source.Name)
	}
	if err := rejectMultiHopSchemaType(positionForNode(source, fset, second.Type.Pos()), fmt.Sprintf("@go action %q input", source.Name), inputName); err != nil {
		return "", "", err
	}
	firstResult := function.Type.Results.List[0]
	outputName, outputOK := namedSchemaIdentifier(firstResult.Type)
	if !outputOK {
		outputName, outputOK = qualifiedSchemaIdentifier(firstResult.Type)
	}
	if !outputOK {
		return "", "", compiler.SourceError(positionForNode(source, fset, firstResult.Pos()), "@go action %q first result must be a named @schema type", source.Name)
	}
	if err := rejectMultiHopSchemaType(positionForNode(source, fset, firstResult.Type.Pos()), fmt.Sprintf("@go action %q output", source.Name), outputName); err != nil {
		return "", "", err
	}
	secondResult := function.Type.Results.List[1]
	errorType, errorOK := secondResult.Type.(*ast.Ident)
	if !errorOK || errorType.Name != "error" {
		return "", "", compiler.SourceError(positionForNode(source, fset, secondResult.Pos()), "@go action %q second result must be error", source.Name)
	}
	if _, found := schemas[inputName]; !found {
		return "", "", compiler.SourceError(positionForNode(source, fset, second.Pos()), "@go action %q input type %q is not declared by @schema", source.Name, inputName)
	}
	if _, found := schemas[outputName]; !found {
		return "", "", compiler.SourceError(positionForNode(source, fset, firstResult.Pos()), "@go action %q output type %q is not declared by @schema", source.Name, outputName)
	}
	return inputName, outputName, nil
}

func validHandlerSignatureShape(function *ast.FuncType) bool {
	return function.Params != nil && len(function.Params.List) == 2 &&
		function.Results != nil && len(function.Results.List) == 2 &&
		fieldNameCount(function.Params.List) == 2 && fieldNameCount(function.Results.List) == 2
}

func validContextParameter(parameter *ast.Field, expectedAlias string) bool {
	contextType, ok := parameter.Type.(*ast.SelectorExpr)
	if !ok || contextType.Sel.Name != "Context" || len(parameter.Names) > 1 {
		return false
	}
	contextPackage, ok := contextTypePackage(contextType)
	return ok && contextPackage == expectedAlias
}

func namedSchemaIdentifier(expression ast.Expr) (string, bool) {
	ident, ok := expression.(*ast.Ident)
	if !ok || !validGoIdentifier(ident.Name) {
		return "", false
	}
	return ident.Name, true
}

func qualifiedSchemaIdentifier(expression ast.Expr) (string, bool) {
	parts := make([]string, 0, 3)
	var collect func(ast.Expr) bool
	collect = func(current ast.Expr) bool {
		switch node := current.(type) {
		case *ast.Ident:
			if !validGoIdentifier(node.Name) {
				return false
			}
			parts = append(parts, node.Name)
			return true
		case *ast.SelectorExpr:
			if !collect(node.X) || !validGoIdentifier(node.Sel.Name) {
				return false
			}
			parts = append(parts, node.Sel.Name)
			return true
		default:
			return false
		}
	}
	if !collect(expression) || len(parts) < 2 {
		return "", false
	}
	return strings.Join(parts, "."), true
}

func contextTypePackage(expression *ast.SelectorExpr) (string, bool) {
	if expression == nil {
		return "", false
	}
	ident, ok := expression.X.(*ast.Ident)
	if !ok {
		return "", false
	}
	return ident.Name, true
}

func validateActionSchema(declared schema.Schema, schemas map[string]schema.Schema, visiting map[string]bool) error {
	if visiting[declared.Name] {
		return nil
	}
	visiting[declared.Name] = true
	defer delete(visiting, declared.Name)
	seenGoFields := make(map[string]compiler.Position, len(declared.Fields))
	for index := range declared.Fields {
		field := &declared.Fields[index]
		if field.JSONName == "-" {
			continue
		}
		position := field.Position
		if field.Embed != "" {
			return compiler.SourceError(position, "@go: schema %s field %q uses embedded fields, which are not supported in typed Go actions", declared.Name, field.Name)
		}
		if field.Map {
			return compiler.SourceError(position, "@go: schema %s field %q uses a map type, which is not supported in typed Go actions", declared.Name, field.Name)
		}
		goName, err := exportedFieldName(field.Name)
		if err != nil {
			return compiler.SourceError(position, "@go: schema %s field %q: %v", declared.Name, field.Name, err)
		}
		if prior, exists := seenGoFields[goName]; exists {
			return compiler.SourceError(position, "@go: schema %s fields map to duplicate Go field %q (previous field at %s:%d)", declared.Name, goName, prior.File, prior.Line)
		}
		seenGoFields[goName] = position
		if field.Kind == schema.KindStruct {
			nestedName := schemaTypeName(*field)
			if err := rejectMultiHopSchemaType(position, fmt.Sprintf("@go schema %q field %q", declared.Name, field.Name), nestedName); err != nil {
				return err
			}
			nestedName = resolveNestedSchemaName(declared.Name, *field, schemas)
			nested, exists := schemas[nestedName]
			if !exists {
				return compiler.SourceError(position, "@go: schema %s field %q references undeclared nested @schema type %q", declared.Name, field.Name, nestedName)
			}
			if includeNamespace, _, qualified := strings.Cut(nestedName, "."); qualified && !compiler.IsValidNamespaceQualifier(includeNamespace) {
				return compiler.SourceError(position,
					"@go: schema %s field %q references include namespace %q, which cannot be used as a Go import alias; give the @include an explicit Go-safe AS alias such as AS my_utils",
					declared.Name, field.Name, includeNamespace)
			}
			if err := validateActionSchema(nested, schemas, visiting); err != nil {
				return err
			}
		}
		if _, err := schemaGoType(*field, schemas, declared.Name, nil); err != nil {
			return compiler.SourceError(position, "@go: schema %s field %q: %v", declared.Name, field.Name, err)
		}
	}
	return nil
}

func schemaGoType(field schema.Field, schemas map[string]schema.Schema, parentName string, localGoNames map[string]string) (string, error) {
	if field.Map {
		return "", errors.New("map fields are not supported yet")
	}
	rawType := strings.TrimSpace(field.Type)
	baseType := strings.TrimPrefix(rawType, "*")
	if withoutSlicePrefix, found := strings.CutPrefix(baseType, "[]"); found {
		baseType = strings.TrimSpace(withoutSlicePrefix)
	}
	if field.Slice && strings.HasPrefix(baseType, "*") {
		return "", errors.New("slice fields with pointer elements are not supported yet")
	}
	base, err := schemaGoBaseTypeForParent(field, baseType, schemas, parentName, localGoNames)
	if err != nil {
		return "", err
	}
	if field.Slice {
		base = "[]" + base
	}
	if field.Pointer {
		base = "*" + base
	}
	return base, nil
}

func schemaGoBaseTypeForParent(field schema.Field, baseType string, schemas map[string]schema.Schema, parentName string, localGoNames map[string]string) (string, error) {
	if field.EnumType != "" {
		return "string", nil
	}
	switch field.Kind {
	case schema.KindString:
		return "string", nil
	case schema.KindInt:
		if isOneOf(baseType, "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64") {
			return baseType, nil
		}
	case schema.KindFloat:
		if isOneOf(baseType, "float32", "float64") {
			return baseType, nil
		}
	case schema.KindBool:
		return "bool", nil
	case schema.KindDuration:
		if isOneOf(baseType, "duration", "time.Duration") {
			return "goactionstime.Duration", nil
		}
	case schema.KindSecret:
		return "goactionssecret.Value", nil
	case schema.KindAny:
		return "any", nil
	case schema.KindStruct:
		if !validQualifiedGoIdentifier(baseType) {
			break
		}
		nestedName := resolveNestedSchemaName(parentName, field, schemas)
		if _, exists := schemas[nestedName]; !exists {
			return "", fmt.Errorf("nested schema type %q is not declared locally", baseType)
		}
		if generatedName, renamed := localGoNames[nestedName]; renamed {
			return generatedName, nil
		}
		return baseType, nil
	}
	return "", fmt.Errorf("field type %q is not supported yet", field.Type)
}

func rejectMultiHopSchemaType(position compiler.Position, owner, name string) error {
	if strings.Count(name, ".") <= 1 {
		return nil
	}
	return compiler.SourceError(position,
		"%s uses multi-hop qualified @schema type %q; include the schema's module directly and refer to it through that include alias", owner, name)
}

func resolveNestedSchemaName(parentName string, field schema.Field, schemas map[string]schema.Schema) string {
	name := schemaTypeName(field)
	if _, exists := schemas[name]; exists {
		return name
	}
	if separator := strings.LastIndexByte(parentName, '.'); separator >= 0 {
		namespaced := parentName[:separator+1] + name
		if _, exists := schemas[namespaced]; exists {
			return namespaced
		}
	}
	return name
}

func isOneOf(value string, choices ...string) bool {
	return slices.Contains(choices, value)
}

func generateSchemasForModuleWithImports(schemas []schema.Schema, all map[string]schema.Schema, localSchemas map[string]struct{}, modulePackages map[string]string) (string, error) {
	var source strings.Builder
	source.WriteString("package goactions\n\nimport (\n")
	for _, imported := range schemaGenerationImports(schemas, localSchemas, modulePackages) {
		fmt.Fprintf(&source, "\t%s %s\n", imported.Alias, strconv.Quote(imported.Path))
	}
	source.WriteString(")\n\n")
	indexes := schemaIndexes(schemas)
	localGoNames := localSchemaGoTypeNames(schemas, localSchemas, modulePackages)
	localTypes, err := generateLocalSchemaTypes(schemas, all, localSchemas, localGoNames)
	if err != nil {
		return "", err
	}
	source.WriteString(localTypes)
	descriptors, err := generateSchemaDescriptors(schemas, all, indexes)
	if err != nil {
		return "", err
	}
	source.WriteString(descriptors)
	formatted, err := format.Source([]byte(source.String()))
	if err != nil {
		return "", fmt.Errorf("format generated Go-action schemas: %w", err)
	}
	return string(formatted), nil
}

func schemaGenerationImports(schemas []schema.Schema, localSchemas map[string]struct{}, modulePackages map[string]string) []generatedModuleImport {
	imports := make([]generatedModuleImport, 0)
	if len(localSchemas) > 0 {
		imports = append(imports,
			generatedModuleImport{Alias: "goactionsjson", Path: "encoding/json"},
			generatedModuleImport{Alias: "goactionsxerr", Path: "github.com/nexssp/kernel/xerr"},
		)
	}
	if len(schemas) > 0 {
		imports = append(imports, generatedModuleImport{Alias: "goactionsschema", Path: "github.com/nexssp/flow/extensions/schema"})
	}
	needsTime, needsSecret := false, false
	for _, declared := range schemas {
		_, local := localSchemas[declared.Name]
		for fieldIndex := range declared.Fields {
			field := &declared.Fields[fieldIndex]
			if schemaJSONName(*field) == "-" {
				continue
			}
			needsTime = needsTime || (field.Kind == schema.KindDuration && (local || field.HasTypedDefault))
			needsSecret = needsSecret || (local && field.Kind == schema.KindSecret)
		}
	}
	if needsTime {
		imports = append(imports, generatedModuleImport{Alias: "goactionstime", Path: "time"})
	}
	if needsSecret {
		imports = append(imports, generatedModuleImport{Alias: "goactionssecret", Path: "github.com/nexssp/flow/compiler/secret"})
	}
	return append(imports, moduleImportsForSchemas(schemas, localSchemas, modulePackages)...)
}

func schemaIndexes(schemas []schema.Schema) map[string]int {
	indexes := make(map[string]int, len(schemas))
	for index, declared := range schemas {
		indexes[declared.Name] = index
	}
	return indexes
}

func localSchemaGoTypeNames(schemas []schema.Schema, localSchemas map[string]struct{}, modulePackages map[string]string) map[string]string {
	if len(localSchemas) == 0 || len(modulePackages) == 0 {
		return nil
	}
	occupied := make(map[string]struct{}, len(schemas)+len(modulePackages))
	for alias := range modulePackages {
		occupied[alias] = struct{}{}
	}
	for _, declared := range schemas {
		occupied[declared.Name] = struct{}{}
	}
	renamed := make(map[string]string)
	for _, declared := range schemas {
		if _, local := localSchemas[declared.Name]; !local {
			continue
		}
		if _, collision := modulePackages[declared.Name]; !collision {
			continue
		}
		candidate := declared.Name + "__flow"
		for {
			if _, exists := occupied[candidate]; !exists {
				break
			}
			candidate += "_"
		}
		renamed[declared.Name] = candidate
		occupied[candidate] = struct{}{}
	}
	if len(renamed) == 0 {
		return nil
	}
	return renamed
}

func generateLocalSchemaTypes(schemas []schema.Schema, all map[string]schema.Schema, localSchemas map[string]struct{}, localGoNames map[string]string) (string, error) {
	var source strings.Builder
	for index, declared := range schemas {
		if _, local := localSchemas[declared.Name]; !local {
			continue
		}
		goTypeName := declared.Name
		if renamed, ok := localGoNames[declared.Name]; ok {
			goTypeName = renamed
		}
		fmt.Fprintf(&source, "type %s struct {\n", goTypeName)
		for fieldIndex := range declared.Fields {
			field := &declared.Fields[fieldIndex]
			if schemaJSONName(*field) == "-" {
				continue
			}
			name, err := exportedFieldName(field.Name)
			if err != nil {
				return "", compiler.SourceError(field.Position, "@go: schema %s field %q: %v", declared.Name, field.Name, err)
			}
			fieldType, err := schemaGoType(*field, all, declared.Name, localGoNames)
			if err != nil {
				return "", compiler.SourceError(field.Position, "@go: schema %s field %q: %v", declared.Name, field.Name, err)
			}
			tag := structTag(*field)
			if tag != "" {
				tag = " " + strconv.Quote(tag)
			}
			fmt.Fprintf(&source, "\t%s %s%s\n", name, fieldType, tag)
		}
		source.WriteString("}\n\n")
		fmt.Fprintf(&source, "type _flowSchemaAlias%d %s\n\n", index, goTypeName)
		fmt.Fprintf(&source, "func (value *%s) UnmarshalJSON(data []byte) error {\n", goTypeName)
		fmt.Fprintf(&source, "\teffective, err := goactionsschema.ApplyJSONDefaults(_flowSchema%d, data)\n", index)
		fmt.Fprintf(&source, "\tif err != nil { return goactionsxerr.Validation(\"schema %s: \" + err.Error()) }\n", declared.Name)
		fmt.Fprintf(&source, "\tencoded, err := goactionsjson.Marshal(effective)\n\tif err != nil { return goactionsxerr.Validation(\"schema %s: \" + err.Error()) }\n", declared.Name)
		fmt.Fprintf(&source, "\tif err := goactionsjson.Unmarshal(encoded, (*_flowSchemaAlias%d)(value)); err != nil { return goactionsxerr.Validation(\"schema %s: decode typed input: \" + err.Error()) }\n\treturn nil\n}\n\n", index, declared.Name)
	}
	return source.String(), nil
}

func generateSchemaDescriptors(schemas []schema.Schema, all map[string]schema.Schema, indexes map[string]int) (string, error) {
	var source strings.Builder
	for index, declared := range schemas {
		fmt.Fprintf(&source, "var _flowSchema%d = goactionsschema.Schema{Name:%s, Fields: []goactionsschema.Field{\n", index, strconv.Quote(declared.Name))
		for fieldIndex := range declared.Fields {
			field := &declared.Fields[fieldIndex]
			if schemaJSONName(*field) == "-" {
				continue
			}
			fieldExpr, err := schemaFieldExpression(*field, indexes, declared.Name, all)
			if err != nil {
				return "", compiler.SourceError(field.Position, "@go: schema %s field %q: %v", declared.Name, field.Name, err)
			}
			fmt.Fprintf(&source, "%s,\n", fieldExpr)
		}
		source.WriteString("}}\n\n")
	}
	return source.String(), nil
}

func structTag(field schema.Field) string {
	tags := make(map[string]string, len(field.Tags)+1)
	maps.Copy(tags, field.Tags)
	_, options, hasOptions := strings.Cut(tags["json"], ",")
	jsonName := schemaJSONName(field)
	if hasOptions && options != "" {
		jsonName += "," + options
	}
	tags["json"] = jsonName
	keys := make([]string, 0, len(tags))
	for key := range tags {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+":"+strconv.Quote(tags[key]))
	}
	return strings.Join(parts, " ")
}

func schemaFieldExpression(field schema.Field, indexes map[string]int, parentName string, schemas map[string]schema.Schema) (string, error) {
	var expression strings.Builder
	fmt.Fprintf(&expression, "goactionsschema.Field{Name:%s, JSONName:%s, Type:%s, Kind:goactionsschema.Kind(%d), Required:%t, ElemType:%s, Pointer:%t, Slice:%t, Map:%t",
		strconv.Quote(field.Name), strconv.Quote(schemaJSONName(field)), strconv.Quote(field.Type), field.Kind, field.Required,
		strconv.Quote(field.ElemType), field.Pointer, field.Slice, field.Map)
	if len(field.Tags) > 0 {
		keys := make([]string, 0, len(field.Tags))
		for key := range field.Tags {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		expression.WriteString(", Tags:map[string]string{")
		for _, key := range keys {
			fmt.Fprintf(&expression, "%s:%s,", strconv.Quote(key), strconv.Quote(field.Tags[key]))
		}
		expression.WriteByte('}')
	}
	if field.Embed != "" {
		expression.WriteString(", Embed:")
		expression.WriteString(strconv.Quote(field.Embed))
	}
	if field.EnumType != "" {
		expression.WriteString(", EnumType:")
		expression.WriteString(strconv.Quote(field.EnumType))
	}
	if len(field.EnumValues) > 0 {
		expression.WriteString(", EnumValues:[]string{")
		for _, value := range field.EnumValues {
			expression.WriteString(strconv.Quote(value))
			expression.WriteByte(',')
		}
		expression.WriteByte('}')
	}
	if field.HasTypedDefault {
		value, err := defaultExpression(field.TypedDefault)
		if err != nil {
			return "", fmt.Errorf("typed default cannot be represented in generated Go: %w", err)
		}
		fmt.Fprintf(&expression, ", TypedDefault:%s, HasTypedDefault:true", value)
	}
	if field.Kind == schema.KindStruct {
		name := resolveNestedSchemaName(parentName, field, schemas)
		if index, exists := indexes[name]; exists {
			fmt.Fprintf(&expression, ", NestedSchema:&_flowSchema%d", index)
		}
	}
	expression.WriteByte('}')
	return expression.String(), nil
}

func defaultExpression(value any) (string, error) {
	switch typed := value.(type) {
	case string:
		return strconv.Quote(typed), nil
	case bool:
		return strconv.FormatBool(typed), nil
	case int:
		return strconv.Itoa(typed), nil
	case int8, int16, int32, int64:
		return fmt.Sprintf("%d", typed), nil
	case uint, uint8, uint16, uint32, uint64:
		return fmt.Sprintf("%d", typed), nil
	case float32:
		return strconv.FormatFloat(float64(typed), 'g', -1, 32), nil
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64), nil
	case time.Duration:
		return fmt.Sprintf("goactionstime.Duration(%d)", typed), nil
	case map[string]any:
		return defaultMapExpression(typed)
	case []any:
		return defaultSliceExpression(typed)
	default:
		return "", fmt.Errorf("unsupported value type %T", value)
	}
}

func defaultMapExpression(values map[string]any) (string, error) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var source strings.Builder
	source.WriteString("map[string]any{")
	for _, key := range keys {
		value, err := defaultExpression(values[key])
		if err != nil {
			return "", fmt.Errorf("default member %q: %w", key, err)
		}
		fmt.Fprintf(&source, "%s:%s,", strconv.Quote(key), value)
	}
	source.WriteByte('}')
	return source.String(), nil
}

func defaultSliceExpression(values []any) (string, error) {
	var source strings.Builder
	source.WriteString("[]any{")
	for index, item := range values {
		value, err := defaultExpression(item)
		if err != nil {
			return "", fmt.Errorf("default item %d: %w", index, err)
		}
		source.WriteString(value)
		source.WriteByte(',')
	}
	source.WriteByte('}')
	return source.String(), nil
}

type generatedModuleImport struct {
	Alias string
	Path  string
}

func moduleImportsForAction(action ActionPlan, modulePackages map[string]string) ([]generatedModuleImport, error) {
	used := make(map[string]struct{})
	ast.Inspect(action.function, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		ident, ok := selector.X.(*ast.Ident)
		if ok {
			if ident.Obj != nil {
				return true
			}
			if _, exists := modulePackages[ident.Name]; exists {
				used[ident.Name] = struct{}{}
			}
		}
		return true
	})
	for alias := range used {
		for _, imported := range action.imports {
			if imported.Alias == alias {
				return nil, compiler.SourceError(action.Source.Position,
					"@go action %q import alias %q conflicts with the @include namespace used for schema types", action.Source.Name, alias)
			}
		}
	}
	aliases := make([]string, 0, len(used))
	for alias := range used {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	imports := make([]generatedModuleImport, 0, len(aliases))
	for _, alias := range aliases {
		imports = append(imports, generatedModuleImport{Alias: alias, Path: modulePackages[alias]})
	}
	return imports, nil
}

func moduleImportsForSchemas(schemas []schema.Schema, localSchemas map[string]struct{}, modulePackages map[string]string) []generatedModuleImport {
	used := make(map[string]struct{})
	for _, declared := range schemas {
		if _, local := localSchemas[declared.Name]; !local {
			continue
		}
		for fieldIndex := range declared.Fields {
			field := &declared.Fields[fieldIndex]
			if field.Kind != schema.KindStruct {
				continue
			}
			alias, _, qualified := strings.Cut(schemaTypeName(*field), ".")
			if qualified {
				if _, exists := modulePackages[alias]; exists {
					used[alias] = struct{}{}
				}
			}
		}
	}
	aliases := make([]string, 0, len(used))
	for alias := range used {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	imports := make([]generatedModuleImport, 0, len(aliases))
	for _, alias := range aliases {
		imports = append(imports, generatedModuleImport{Alias: alias, Path: modulePackages[alias]})
	}
	return imports
}

func generateActionFileWithImports(action ActionPlan, sourceName string, imports []generatedModuleImport) string {
	var source strings.Builder
	source.WriteString("package goactions\n")
	if len(imports) > 0 {
		source.WriteString("\nimport (\n")
		for _, imported := range imports {
			fmt.Fprintf(&source, "%s %s\n", imported.Alias, strconv.Quote(imported.Path))
		}
		source.WriteString(")\n")
	}
	positionFile := action.Source.Position.File
	if positionFile == "" {
		positionFile = sourceName
	}
	positionFile = filepath.ToSlash(positionFile)
	firstBodyLine := action.Source.Position.Line + 1
	if firstBodyLine <= 0 {
		firstBodyLine = 1
	}
	fmt.Fprintf(&source, "\n//line %s:%d\n", positionFile, firstBodyLine)
	source.WriteString(action.Source.Source)
	if !strings.HasSuffix(action.Source.Source, "\n") {
		source.WriteByte('\n')
	}
	return source.String()
}

func generateBundleGlueForModule(actions []ActionPlan, schemas []schema.Schema, localSchemas map[string]struct{}, namespace string, modulePackages map[string]string) (string, error) {
	indexes := make(map[string]int, len(schemas))
	for index, declared := range schemas {
		indexes[declared.Name] = index
	}
	var source strings.Builder
	source.WriteString("package goactions\n\nimport (\n\tgoctx \"context\"\n\tflowcompiler \"github.com/nexssp/flow/compiler\"\n\tgoactionsschema \"github.com/nexssp/flow/extensions/schema\"\n\tkernelaction \"github.com/nexssp/kernel/action\"\n\tkernelxerr \"github.com/nexssp/kernel/xerr\"\n")
	usedPackages := make(map[string]struct{})
	for index := range actions {
		for _, declared := range []schema.Schema{actions[index].InputSchema, actions[index].OutputSchema} {
			if dot := strings.IndexByte(declared.Name, '.'); dot > 0 {
				usedPackages[declared.Name[:dot]] = struct{}{}
			}
		}
	}
	aliases := make([]string, 0, len(usedPackages))
	for alias := range usedPackages {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	for _, alias := range aliases {
		importPath, exists := modulePackages[alias]
		if !exists {
			return "", compiler.SourceError(actions[0].Source.Position, "@go action refers to included schema namespace %q, but no generated module package is available", alias)
		}
		fmt.Fprintf(&source, "\t%s %s\n", alias, strconv.Quote(importPath))
	}
	source.WriteString(")\n\n")
	source.WriteString(`type _flowActionBoundary struct {
	kernelaction.AnyAction
	input goactionsschema.Schema
}

func (boundary _flowActionBoundary) DoAny(ctx goctx.Context, request any) (any, error) {
	values, err := goactionsschema.NormalizeInputObject(boundary.input, request)
	if err != nil { return nil, err }
	effective, err := goactionsschema.ApplyDefaultsAndValidate(ctx, boundary.input, values)
	if err != nil { return nil, err }
	return boundary.AnyAction.DoAny(ctx, effective)
}

func (boundary _flowActionBoundary) ExecuteDecoded(ctx goctx.Context, decode kernelaction.DecodeFunc) (any, error) {
	if decode == nil { return boundary.DoAny(ctx, nil) }
	var request map[string]any
	if err := decode(&request); err != nil { return nil, kernelxerr.Validation("decode Go-action input: " + err.Error()) }
	return boundary.DoAny(ctx, request)
}

func (boundary _flowActionBoundary) ReqPayload() any {
	if typed, ok := boundary.AnyAction.(kernelaction.TypedPayload); ok { return typed.ReqPayload() }
	return nil
}

func (boundary _flowActionBoundary) ResPayload() any {
	if typed, ok := boundary.AnyAction.(kernelaction.TypedPayload); ok { return typed.ResPayload() }
	return nil
}

func (boundary _flowActionBoundary) CloneWithHooks(hooks ...kernelaction.AnyHook) kernelaction.AnyAction {
	return _flowActionBoundary{AnyAction: boundary.AnyAction.CloneWithHooks(hooks...), input: boundary.input}
}

	`)
	fmt.Fprintf(&source, "func Bundle() flowcompiler.Bundle {\n\treturn flowcompiler.Bundle{ID:%s, Libraries: []kernelaction.Library{{Name:%s, Actions: []kernelaction.AnyAction{\n", strconv.Quote(GeneratedBundleID), strconv.Quote(goActionLibraryName(namespace)))
	localGoNames := localSchemaGoTypeNames(schemas, localSchemas, modulePackages)
	schemaGoTypeName := func(name string) string {
		if renamed, ok := localGoNames[name]; ok {
			return renamed
		}
		return name
	}
	for index := range actions {
		declaration := &actions[index]
		inputIndex := indexes[declaration.InputSchema.Name]
		outputIndex := indexes[declaration.OutputSchema.Name]
		inputTypeName := schemaGoTypeName(declaration.InputSchema.Name)
		outputTypeName := schemaGoTypeName(declaration.OutputSchema.Name)
		canonicalName := qualifiedGoActionName(namespace, declaration.Source.Name)
		fmt.Fprintf(&source, "_flowActionBoundary{AnyAction:kernelaction.New(%s, func(ctx goctx.Context, request %s) (%s, error) {\n", strconv.Quote(canonicalName), inputTypeName, outputTypeName)
		fmt.Fprintf(&source, "response, err := %s(ctx, request); if err != nil { return response, err }\n", declaration.Source.Function)
		fmt.Fprintf(&source, "if err := _flowValidateOutput(ctx, _flowSchema%d, response); err != nil { var zero %s; return zero, err }\nreturn response, nil\n}).Build(), input:_flowSchema%d},\n", outputIndex, outputTypeName, inputIndex)
	}
	source.WriteString("}}}}\n}\n\n")
	fmt.Fprintf(&source, "func RuntimeBundle() flowcompiler.RuntimeBundle { return flowcompiler.RuntimeBundle{ID:%s, Libraries: Bundle().Libraries} }\n\n", strconv.Quote(GeneratedBundleID))
	source.WriteString("func _flowValidateOutput(ctx goctx.Context, descriptor goactionsschema.Schema, value any) error {\n")
	source.WriteString("values, err := goactionsschema.NormalizeObject(value); if err != nil { return err }; return goactionsschema.ValidateWithoutDefaults(ctx, descriptor, values)\n}\n")
	formatted, err := format.Source([]byte(source.String()))
	if err != nil {
		return "", fmt.Errorf("format generated Go-action bundle glue: %w", err)
	}
	return string(formatted), nil
}

func (plan Plan) usedSchemas() ([]schema.Schema, error) {
	used := make(map[string]bool)
	var visit func(schema.Schema) error
	visit = func(declared schema.Schema) error {
		if used[declared.Name] {
			return nil
		}
		used[declared.Name] = true
		for fieldIndex := range declared.Fields {
			field := &declared.Fields[fieldIndex]
			if schemaJSONName(*field) == "-" || field.Kind != schema.KindStruct {
				continue
			}
			name := resolveNestedSchemaName(declared.Name, *field, plan.schemaByName)
			nested, exists := plan.schemaByName[name]
			if !exists {
				return compiler.SourceError(field.Position, "@go: schema %s field %q references undeclared nested @schema type %q", declared.Name, field.Name, name)
			}
			if err := visit(nested); err != nil {
				return err
			}
		}
		return nil
	}
	for index := range plan.Actions {
		action := &plan.Actions[index]
		if err := visit(action.InputSchema); err != nil {
			return nil, err
		}
		if err := visit(action.OutputSchema); err != nil {
			return nil, err
		}
	}
	out := make([]schema.Schema, 0, len(used))
	for _, declared := range plan.Schemas {
		if used[declared.Name] {
			out = append(out, declared)
		}
	}
	return out, nil
}

func (plan Plan) typeDescriptor(declared schema.Schema, request bool) compiler.TypeDescriptor {
	object := plan.objectContract(declared, request, make(map[string]bool))
	typeOf := plan.analysisType(declared, make(map[string]bool))
	return compiler.TypeDescriptor{
		Type:           typeOf,
		ContainsSecret: secret.TypeContains(typeOf),
		Object:         object,
	}
}

func (plan Plan) analysisType(declared schema.Schema, visiting map[string]bool) reflect.Type {
	if visiting[declared.Name] {
		return reflect.TypeFor[any]()
	}
	visiting[declared.Name] = true
	defer delete(visiting, declared.Name)
	fields := make([]reflect.StructField, 0, len(declared.Fields))
	for fieldIndex := range declared.Fields {
		field := &declared.Fields[fieldIndex]
		name := schemaJSONName(*field)
		if name == "" || name == "-" {
			continue
		}
		valueType := plan.analysisFieldType(declared.Name, *field, visiting)
		fields = append(fields, reflect.StructField{
			Name: fmt.Sprintf("Field%d", len(fields)),
			Type: valueType,
			Tag:  reflect.StructTag("json:" + strconv.Quote(name) + " flow_input_schema:\"true\""),
		})
	}
	if len(fields) == 0 {
		return reflect.TypeFor[struct{}]()
	}
	return reflect.StructOf(fields)
}

func (plan Plan) analysisFieldType(parentName string, field schema.Field, visiting map[string]bool) reflect.Type {
	var valueType reflect.Type
	switch {
	case field.Kind == schema.KindStruct:
		nestedName := resolveNestedSchemaName(parentName, field, plan.schemaByName)
		if nested, exists := plan.schemaByName[nestedName]; exists {
			valueType = plan.analysisType(nested, visiting)
		}
	case field.EnumType != "":
		valueType = reflect.TypeFor[string]()
	case field.Kind == schema.KindString:
		valueType = reflect.TypeFor[string]()
	case field.Kind == schema.KindInt:
		valueType = reflectTypeByName(schemaBaseType(field))
	case field.Kind == schema.KindFloat:
		valueType = reflectTypeByName(schemaBaseType(field))
	case field.Kind == schema.KindBool:
		valueType = reflect.TypeFor[bool]()
	case field.Kind == schema.KindDuration:
		valueType = reflect.TypeFor[time.Duration]()
	case field.Kind == schema.KindSecret:
		valueType = reflect.TypeFor[secret.Value]()
	case field.Kind == schema.KindAny:
		valueType = reflect.TypeFor[any]()
	}
	if valueType == nil {
		return reflect.TypeFor[any]()
	}
	if field.Slice {
		valueType = reflect.SliceOf(valueType)
	}
	if field.Pointer {
		valueType = reflect.PointerTo(valueType)
	}
	return valueType
}

func reflectTypeByName(name string) reflect.Type {
	switch name {
	case "int":
		return reflect.TypeFor[int]()
	case "int8":
		return reflect.TypeFor[int8]()
	case "int16":
		return reflect.TypeFor[int16]()
	case "int32":
		return reflect.TypeFor[int32]()
	case "int64":
		return reflect.TypeFor[int64]()
	case "uint":
		return reflect.TypeFor[uint]()
	case "uint8":
		return reflect.TypeFor[uint8]()
	case "uint16":
		return reflect.TypeFor[uint16]()
	case "uint32":
		return reflect.TypeFor[uint32]()
	case "uint64":
		return reflect.TypeFor[uint64]()
	case "float32":
		return reflect.TypeFor[float32]()
	case "float64":
		return reflect.TypeFor[float64]()
	default:
		return nil
	}
}

func (plan Plan) objectContract(declared schema.Schema, request bool, visiting map[string]bool) *compiler.ObjectContract {
	if visiting[declared.Name] {
		return nil
	}
	visiting[declared.Name] = true
	defer delete(visiting, declared.Name)
	contract := &compiler.ObjectContract{
		SchemaName:    declared.Name,
		Fields:        make(map[string]compiler.FieldContract, len(declared.Fields)),
		OrderedFields: make([]string, 0, len(declared.Fields)),
	}
	for fieldIndex := range declared.Fields {
		field := &declared.Fields[fieldIndex]
		name := schemaJSONName(*field)
		if name == "" || name == "-" {
			continue
		}
		fieldType := plan.analysisFieldType(declared.Name, *field, make(map[string]bool))
		_, hasDefault := field.Tags["default"]
		hasDefault = hasDefault || field.HasTypedDefault
		required := field.Required || topLevelRequired(field.Tags["validate"])
		if request && hasDefault {
			required = false
		}
		label := field.Type
		if field.EnumType != "" {
			label = field.EnumType
		}
		if field.Kind == schema.KindAny && !field.Slice && !field.Map {
			label = "dynamic JSON"
		}
		var nested *compiler.ObjectContract
		if field.Kind == schema.KindStruct {
			nestedName := resolveNestedSchemaName(declared.Name, *field, plan.schemaByName)
			if nestedSchema, exists := plan.schemaByName[nestedName]; exists {
				nested = plan.objectContract(nestedSchema, request, visiting)
			}
		}
		contract.Fields[name] = compiler.FieldContract{
			Name:            name,
			Type:            fieldType,
			TypeLabel:       label,
			Required:        required,
			HasDefault:      hasDefault,
			ExplicitDynamic: field.Kind == schema.KindAny && !field.Slice && !field.Map,
			Nested:          nested,
		}
		contract.OrderedFields = append(contract.OrderedFields, name)
	}
	return contract
}

func topLevelRequired(tag string) bool {
	for rule := range strings.SplitSeq(tag, ",") {
		switch strings.TrimSpace(rule) {
		case "dive":
			return false
		case "required":
			return true
		}
	}
	return false
}

func schemaJSONName(field schema.Field) string {
	if field.JSONName != "" {
		return field.JSONName
	}
	return lowerFirst(field.Name)
}

func lowerFirst(value string) string {
	for index, char := range value {
		return string(unicode.ToLower(char)) + value[index+len(string(char)):]
	}
	return ""
}

func schemaTypeName(field schema.Field) string {
	return schemaBaseType(field)
}

func schemaBaseType(field schema.Field) string {
	name := strings.TrimSpace(field.Type)
	name = strings.TrimPrefix(name, "*")
	name = strings.TrimPrefix(name, "[]")
	return strings.TrimSpace(name)
}

func exportedFieldName(name string) (string, error) {
	if name == "" {
		return "", errors.New("field name must not be empty")
	}
	first, size := utf8.DecodeRuneInString(name)
	fieldName := string(unicode.ToUpper(first)) + name[size:]
	if !validGoIdentifier(fieldName) {
		return "", fmt.Errorf("field name %q cannot be represented as an exported Go field", name)
	}
	return fieldName, nil
}

func validGoIdentifier(name string) bool {
	return token.IsIdentifier(name) && !token.Lookup(name).IsKeyword()
}

func validQualifiedGoIdentifier(name string) bool {
	parts := strings.Split(name, ".")
	if len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		if !validGoIdentifier(part) {
			return false
		}
	}
	return true
}

func isGeneratedPackageName(name string) bool {
	switch name {
	case "Bundle", "RuntimeBundle", "_flowValidateInput", "_flowValidateOutput",
		"goactionsjson", "goactionsschema", "goactionstime", "goactionssecret", "goactionsxerr",
		"goctx", "flowcompiler", "kernelaction":
		return true
	default:
		return strings.HasPrefix(name, "_flowSchema")
	}
}

func sourceErrorForParse(source model.ActionSource, err error) error {
	message := strings.TrimPrefix(err.Error(), source.Name+".go:")
	var scannerErrors scanner.ErrorList
	if errors.As(err, &scannerErrors) && len(scannerErrors) > 0 {
		first := scannerErrors[0]
		position := compiler.Position{File: source.Position.File, Line: source.Position.Line + first.Pos.Line - 1, Col: first.Pos.Column}
		return compiler.SourceError(position, "@go action %q: %s", source.Name, strings.TrimSpace(first.Msg))
	}
	return compiler.SourceError(source.Position, "@go action %q: Go syntax: %s", source.Name, strings.TrimSpace(message))
}

func positionForNode(source model.ActionSource, fset *token.FileSet, position token.Pos) compiler.Position {
	if !position.IsValid() {
		return source.Position
	}
	line := fset.Position(position).Line
	mapped := source.Position.Line + line - 1
	if line <= 1 {
		mapped = source.Position.Line
	}
	return compiler.Position{File: source.Position.File, Line: mapped, Col: fset.Position(position).Column}
}

func schemaPosition(declared schema.Schema) compiler.Position {
	for index := range declared.Fields {
		field := &declared.Fields[index]
		if field.Position.File != "" || field.Position.Line > 0 {
			return field.Position
		}
	}
	return compiler.Position{}
}

func defaultImportName(importPath string) string {
	name := path.Base(importPath)
	if len(name) > 1 && name[0] == 'v' && allDigits(name[1:]) {
		name = path.Base(path.Dir(importPath))
	}
	if dot := strings.LastIndex(name, ".v"); dot > 0 && allDigits(name[dot+2:]) {
		name = name[:dot]
	}
	return name
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func fieldNameCount(fields []*ast.Field) int {
	count := 0
	for _, field := range fields {
		if len(field.Names) == 0 {
			count++
			continue
		}
		count += len(field.Names)
	}
	return count
}
