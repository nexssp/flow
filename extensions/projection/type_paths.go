package projection

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"

	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/internal/identifier"
	"github.com/nexssp/flow/internal/lexical"
)

type projectionMissingFieldError struct {
	parentType reflect.Type
	selector   string
}

func (err *projectionMissingFieldError) Error() string {
	return fmt.Sprintf("type %s has no field %q", err.parentType, err.selector)
}

func isProjectionSchemaType(valueType reflect.Type) bool {
	for valueType != nil && valueType.Kind() == reflect.Pointer {
		valueType = valueType.Elem()
	}
	if valueType == nil || valueType.Kind() != reflect.Struct {
		return false
	}
	for field := range valueType.Fields() {
		if field.Tag.Get("flow_projection") != "true" {
			return false
		}
	}
	return true
}

func projectionExpressionProxyDepth(source string) int {
	tree, err := parser.Parse(source)
	if err != nil {
		return strings.Count(source, ".") + strings.Count(source, "[") + strings.Count(source, "(") + 1
	}
	depth := 1
	ast.Walk(&tree.Node, projectionProxyDepthVisitor{depth: &depth})
	return depth
}

type projectionProxyDepthVisitor struct {
	depth *int
}

//nolint:gocritic // ast.Visitor requires a *ast.Node parameter.
func (visitor projectionProxyDepthVisitor) Visit(node *ast.Node) {
	if depth := projectionASTPathDepth(*node); depth > *visitor.depth {
		*visitor.depth = depth
	}
}

func projectionASTPathDepth(node ast.Node) int {
	switch current := node.(type) {
	case *ast.MemberNode:
		return projectionASTPathDepth(current.Node) + 1
	case *ast.CallNode:
		return projectionASTPathDepth(current.Callee) + 1
	case *ast.ChainNode:
		return projectionASTPathDepth(current.Node)
	default:
		return 0
	}
}

func validateTypedExpressionPaths(source string, pos compiler.Position, staticTypes map[string]reflect.Type, checkBareIdentifiers bool) error {
	tree, err := parser.Parse(source)
	if err != nil {
		return compiler.SourceError(pos, "projection: %v", err)
	}
	return validateTypedExpressionPathsNode(tree.Node, source, pos, staticTypes, checkBareIdentifiers)
}

func validateTypedExpressionPathsNode(root ast.Node, source string, pos compiler.Position, staticTypes map[string]reflect.Type, checkBareIdentifiers bool) error {
	localTypes := maps.Clone(staticTypes)
	if localTypes == nil {
		localTypes = make(map[string]reflect.Type)
	}
	if err := collectProjectionLocalTypes(root, localTypes); err != nil {
		return compiler.SourceError(pos, "projection: %v", err)
	}
	optionalMembers := make(map[ast.Node]struct{})
	optionalIdentifiers := make(map[string]struct{})
	ast.Walk(&root, projectionNullCoalesceVisitor{members: optionalMembers, identifiers: optionalIdentifiers})
	validator := projectionStaticPathValidator{types: localTypes, optionalMembers: optionalMembers}
	ast.Walk(&root, &validator)
	if validator.err != nil {
		return compiler.SourceError(pos, "projection: %w", validator.err)
	}
	if checkBareIdentifiers {
		if err := validateBareProjectionIdentifiers(source, localTypes, optionalIdentifiers); err != nil {
			return compiler.SourceError(pos, "projection: %v", err)
		}
	}
	return nil
}

func collectProjectionLocalTypes(node ast.Node, staticTypes map[string]reflect.Type) error {
	switch current := node.(type) {
	case *ast.VariableDeclaratorNode:
		valueType, known, err := projectionASTNodeType(current.Value, staticTypes)
		if err != nil {
			return err
		}
		if !known || valueType == nil {
			valueType = reflect.TypeFor[any]()
		}
		staticTypes[current.Name] = valueType
		return collectProjectionLocalTypes(current.Expr, staticTypes)
	case *ast.SequenceNode:
		for _, child := range current.Nodes {
			if err := collectProjectionLocalTypes(child, staticTypes); err != nil {
				return err
			}
		}
	}
	return nil
}

type projectionStaticPathValidator struct {
	types           map[string]reflect.Type
	optionalMembers map[ast.Node]struct{}
	err             error
}

//nolint:gocritic // ast.Visitor requires a *ast.Node parameter.
func (validator *projectionStaticPathValidator) Visit(node *ast.Node) {
	if validator.err != nil {
		return
	}
	switch current := (*node).(type) {
	case *ast.MemberNode:
		_, _, validator.err = projectionASTNodeType(current, validator.types)
		if validator.err != nil {
			if _, optional := validator.optionalMembers[current]; optional {
				var missingField *projectionMissingFieldError
				if errors.As(validator.err, &missingField) && isProjectionSchemaType(missingField.parentType) {
					validator.err = nil
				}
			}
		}
	case *ast.CallNode, *ast.SliceNode:
		_, _, validator.err = projectionASTNodeType(current, validator.types)
	}
}

type projectionNullCoalesceVisitor struct {
	members     map[ast.Node]struct{}
	identifiers map[string]struct{}
}

//nolint:gocritic // ast.Visitor requires a *ast.Node parameter.
func (visitor projectionNullCoalesceVisitor) Visit(node *ast.Node) {
	if binary, ok := (*node).(*ast.BinaryNode); ok && binary.Operator == "??" {
		addOptionalProjectionPath(binary.Left, visitor.members, visitor.identifiers)
	}
}

func addOptionalProjectionPath(node ast.Node, members map[ast.Node]struct{}, identifiers map[string]struct{}) {
	switch current := node.(type) {
	case *ast.MemberNode:
		members[current] = struct{}{}
	case *ast.IdentifierNode:
		identifiers[current.Value] = struct{}{}
	case *ast.ChainNode:
		addOptionalProjectionPath(current.Node, members, identifiers)
	}
}

func projectionASTNodeType(node ast.Node, staticTypes map[string]reflect.Type) (reflect.Type, bool, error) {
	switch current := node.(type) {
	case *ast.IdentifierNode:
		valueType, exists := staticTypes[current.Value]
		return valueType, exists, nil
	case *ast.MemberNode:
		return projectionASTMemberType(current, staticTypes)
	case *ast.CallNode:
		return projectionASTCallType(current, staticTypes)
	case *ast.BuiltinNode:
		return projectionASTBuiltinType(current, staticTypes)
	case *ast.BinaryNode:
		return projectionASTBinaryType(current, staticTypes)
	case *ast.UnaryNode:
		return projectionASTUnaryType(current, staticTypes)
	case *ast.ConditionalNode:
		return projectionASTConditionalType(current, staticTypes)
	case *ast.PointerNode:
		valueType, exists := staticTypes["#"]
		return valueType, exists, nil
	case *ast.ChainNode:
		return projectionASTNodeType(current.Node, staticTypes)
	case *ast.SliceNode:
		return projectionASTSliceType(current, staticTypes)
	case *ast.MapNode, *ast.ArrayNode, *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.StringNode, *ast.NilNode, *ast.ConstantNode:
		return projectionOutputType(node), true, nil
	default:
		return nil, false, nil
	}
}

//nolint:gocyclo // Builtin result kinds are a flat dispatch table keyed by expr builtin names.
func projectionASTBuiltinType(node *ast.BuiltinNode, staticTypes map[string]reflect.Type) (reflect.Type, bool, error) {
	switch node.Name {
	case "map":
		if len(node.Arguments) != 2 {
			return nil, false, nil
		}
		inputType := projectionOutputTypeWithStaticTypes(node.Arguments[0], staticTypes)
		predicate, ok := node.Arguments[1].(*ast.PredicateNode)
		if !ok || inputType == nil || (inputType.Kind() != reflect.Slice && inputType.Kind() != reflect.Array) {
			return nil, false, nil
		}
		previous, hadPointer := staticTypes["#"]
		staticTypes["#"] = inputType.Elem()
		defer func() {
			if hadPointer {
				staticTypes["#"] = previous
			} else {
				delete(staticTypes, "#")
			}
		}()
		elementType := projectionOutputTypeWithStaticTypes(predicate.Node, staticTypes)
		if elementType == nil {
			return nil, false, nil
		}
		return reflect.SliceOf(elementType), true, nil
	case "filter", "sort", "sortBy", "uniq":
		if len(node.Arguments) == 0 {
			return nil, false, nil
		}
		inputType := projectionOutputTypeWithStaticTypes(node.Arguments[0], staticTypes)
		if inputType != nil && (inputType.Kind() == reflect.Slice || inputType.Kind() == reflect.Array) {
			return inputType, true, nil
		}
	case "reverse", "take":
		if len(node.Arguments) == 0 {
			return nil, false, nil
		}
		inputType := projectionOutputTypeWithStaticTypes(node.Arguments[0], staticTypes)
		if inputType != nil && (inputType.Kind() == reflect.Slice || inputType.Kind() == reflect.Array) {
			return inputType, true, nil
		}
		if inputType == reflect.TypeFor[string]() {
			return inputType, true, nil
		}
	case "flatten":
		if len(node.Arguments) != 1 {
			return nil, false, nil
		}
		inputType := projectionOutputTypeWithStaticTypes(node.Arguments[0], staticTypes)
		if inputType != nil && (inputType.Kind() == reflect.Slice || inputType.Kind() == reflect.Array) &&
			(inputType.Elem().Kind() == reflect.Slice || inputType.Elem().Kind() == reflect.Array) {
			return inputType.Elem(), true, nil
		}
	case "concat":
		if len(node.Arguments) == 0 {
			return nil, false, nil
		}
		firstType := projectionOutputTypeWithStaticTypes(node.Arguments[0], staticTypes)
		if firstType == nil || (firstType.Kind() != reflect.Slice && firstType.Kind() != reflect.Array) {
			return nil, false, nil
		}
		for _, argument := range node.Arguments[1:] {
			nextType := projectionOutputTypeWithStaticTypes(argument, staticTypes)
			if nextType == nil || (nextType.Kind() != reflect.Slice && nextType.Kind() != reflect.Array) ||
				nextType.Elem() != firstType.Elem() {
				return nil, false, nil
			}
		}
		return reflect.SliceOf(firstType.Elem()), true, nil
	case "join":
		return reflect.TypeFor[string](), true, nil
	case "len":
		return reflect.TypeFor[int](), true, nil
	case "upper", "lower", "trim", "trimPrefix", "trimSuffix", "replace":
		return reflect.TypeFor[string](), true, nil
	case "hasPrefix", "hasSuffix", "all", "any", "none", "one", "contains":
		return reflect.TypeFor[bool](), true, nil
	case "split":
		return reflect.TypeFor[[]string](), true, nil
	}
	return nil, false, nil
}

//nolint:gocyclo // Each operator family has a distinct static-result rule.
func projectionASTBinaryType(node *ast.BinaryNode, staticTypes map[string]reflect.Type) (reflect.Type, bool, error) {
	switch node.Operator {
	case "&&", "and", "||", "or", "==", "!=", "<", "<=", ">", ">=",
		"in", "not in", "contains", "startsWith", "endsWith", "matches":
		return reflect.TypeFor[bool](), true, nil
	case "??":
		if leftType, leftKnown, err := projectionASTNodeType(node.Left, staticTypes); err != nil {
			return nil, false, err
		} else if leftKnown && leftType != nil && leftType.Kind() != reflect.Interface {
			return leftType, true, nil
		}
		if rightType, rightKnown, err := projectionASTNodeType(node.Right, staticTypes); err != nil {
			return nil, false, err
		} else if rightKnown && rightType != nil && rightType.Kind() != reflect.Interface {
			return rightType, true, nil
		}
		return nil, false, nil
	}
	leftType, leftKnown, err := projectionASTNodeType(node.Left, staticTypes)
	if err != nil {
		return nil, false, err
	}
	rightType, rightKnown, err := projectionASTNodeType(node.Right, staticTypes)
	if err != nil {
		return nil, false, err
	}
	if !leftKnown || !rightKnown || leftType == nil || rightType == nil {
		if inferred := node.Type(); inferred != nil && inferred.Kind() != reflect.Interface {
			return inferred, true, nil
		}
		return nil, false, nil
	}
	switch node.Operator {
	case "+":
		if leftType.Kind() == reflect.String && rightType.Kind() == reflect.String {
			return reflect.TypeFor[string](), true, nil
		}
		fallthrough
	case "-", "*", "/", "%":
		if leftType.Kind() >= reflect.Int && leftType.Kind() <= reflect.Float64 {
			if leftType.Kind() == reflect.Float64 || rightType.Kind() == reflect.Float64 {
				return reflect.TypeFor[float64](), true, nil
			}
			if leftType == rightType {
				return leftType, true, nil
			}
		}
	}
	if inferred := node.Type(); inferred != nil && inferred.Kind() != reflect.Interface {
		return inferred, true, nil
	}
	return nil, false, nil
}

func projectionASTUnaryType(node *ast.UnaryNode, staticTypes map[string]reflect.Type) (reflect.Type, bool, error) {
	switch node.Operator {
	case "!", "not":
		return reflect.TypeFor[bool](), true, nil
	case "+", "-":
		if valueType, known, err := projectionASTNodeType(node.Node, staticTypes); err != nil || (known && valueType != nil) {
			return valueType, known, err
		}
	}
	if inferred := node.Type(); inferred != nil && inferred.Kind() != reflect.Interface {
		return inferred, true, nil
	}
	return nil, false, nil
}

func projectionASTConditionalType(node *ast.ConditionalNode, staticTypes map[string]reflect.Type) (reflect.Type, bool, error) {
	firstType, firstKnown, err := projectionASTNodeType(node.Exp1, staticTypes)
	if err != nil || !firstKnown || firstType == nil {
		return nil, false, err
	}
	secondType, secondKnown, err := projectionASTNodeType(node.Exp2, staticTypes)
	if err != nil || !secondKnown || secondType == nil {
		return nil, false, err
	}
	if firstType == secondType {
		return firstType, true, nil
	}
	if inferred := node.Type(); inferred != nil && inferred.Kind() != reflect.Interface {
		return inferred, true, nil
	}
	return nil, false, nil
}

func projectionASTMemberType(member *ast.MemberNode, staticTypes map[string]reflect.Type) (reflect.Type, bool, error) {
	baseType, known, err := projectionASTNodeType(member.Node, staticTypes)
	if err != nil || !known {
		return nil, false, err
	}
	name, isString := member.Property.(*ast.StringNode)
	if member.Method {
		if !isString {
			return nil, false, nil
		}
		return projectionStaticMethodType(baseType, name.Value)
	}
	if isString {
		return projectionStaticMemberType(baseType, name.Value)
	}
	return projectionStaticIndexType(baseType)
}

func projectionASTCallType(call *ast.CallNode, staticTypes map[string]reflect.Type) (reflect.Type, bool, error) {
	calleeType, known, err := projectionASTNodeType(call.Callee, staticTypes)
	if err != nil || !known || calleeType == nil || calleeType.Kind() != reflect.Func || calleeType.NumOut() == 0 {
		return nil, false, err
	}
	return calleeType.Out(0), true, nil
}

func projectionASTSliceType(slice *ast.SliceNode, staticTypes map[string]reflect.Type) (reflect.Type, bool, error) {
	baseType, known, err := projectionASTNodeType(slice.Node, staticTypes)
	if err != nil || !known {
		return nil, false, err
	}
	for baseType != nil && baseType.Kind() == reflect.Pointer {
		baseType = baseType.Elem()
	}
	if baseType != nil && (baseType.Kind() == reflect.Slice || baseType.Kind() == reflect.Array) {
		return reflect.SliceOf(baseType.Elem()), true, nil
	}
	return nil, false, nil
}

func projectionStaticMemberType(valueType reflect.Type, selector string) (reflect.Type, bool, error) {
	for valueType != nil && valueType.Kind() == reflect.Pointer {
		valueType = valueType.Elem()
	}
	if valueType == nil || valueType.Kind() == reflect.Interface {
		return nil, false, nil
	}
	if valueType.Kind() == reflect.Map {
		return valueType.Elem(), true, nil
	}
	if valueType.Kind() != reflect.Struct {
		return nil, false, &projectionMissingFieldError{parentType: valueType, selector: selector}
	}
	fieldType, found := projectionStaticFieldType(valueType, selector)
	if found {
		return fieldType, true, nil
	}
	if _, found := valueType.MethodByName(selector); found {
		return nil, true, nil
	}
	return nil, false, &projectionMissingFieldError{parentType: valueType, selector: selector}
}

func projectionStaticMethodType(valueType reflect.Type, selector string) (reflect.Type, bool, error) {
	if fieldType, found := projectionStaticFieldType(valueType, selector); found {
		return fieldType, true, nil
	}
	if valueType == nil || valueType.Kind() == reflect.Interface {
		return nil, false, nil
	}
	method, found := valueType.MethodByName(selector)
	if !found {
		return nil, false, fmt.Errorf("type %s has no method %q", valueType, selector)
	}
	return boundMethodType(method.Type), true, nil
}

func projectionStaticIndexType(valueType reflect.Type) (reflect.Type, bool, error) {
	for valueType != nil && valueType.Kind() == reflect.Pointer {
		valueType = valueType.Elem()
	}
	if valueType == nil || valueType.Kind() == reflect.Interface {
		return nil, false, nil
	}
	//nolint:exhaustive // Only indexable aggregate and string kinds need explicit result types.
	switch valueType.Kind() {
	case reflect.Array, reflect.Slice, reflect.Map:
		return valueType.Elem(), true, nil
	case reflect.String:
		return reflect.TypeFor[uint8](), true, nil
	default:
		return nil, false, fmt.Errorf("type %s cannot be indexed", valueType)
	}
}

func validateBareProjectionIdentifiers(source string, staticTypes map[string]reflect.Type, optionalIdentifiers map[string]struct{}) error {
	parenDepth := 0
	for index := 0; index < len(source); {
		next, start, name, found := nextProjectionBareIdentifier(source, index, parenDepth)
		if !found {
			switch source[index] {
			case '(':
				parenDepth++
			case ')':
				if parenDepth > 0 {
					parenDepth--
				}
			}
			index = next
			continue
		}
		index = next
		if err := validateBareProjectionIdentifier(source, start, next, name, staticTypes, optionalIdentifiers); err != nil {
			return err
		}
	}
	return nil
}

func nextProjectionBareIdentifier(source string, index, parenDepth int) (next, identifierStart int, name string, found bool) {
	if source[index] == '#' {
		if lexical.HashStartsIteratorExpression(source, index) {
			return index + 1, 0, "", false
		}
		if parenDepth == 0 || lexical.IsHashLineComment(source, index) {
			for index < len(source) && source[index] != '\n' && source[index] != '\r' {
				index++
			}
			return index, 0, "", false
		}
		return index + 1, 0, "", false
	}
	if isProjectionQuote(source[index]) {
		return skipProjectionQuoted(source, index), 0, "", false
	}
	if !identifier.IsStartByte(source[index]) {
		return index + 1, 0, "", false
	}
	identifierStart = index
	index++
	for index < len(source) && identifier.IsContinueByte(source[index]) {
		index++
	}
	return index, identifierStart, source[identifierStart:index], true
}

func validateBareProjectionIdentifier(source string, start, end int, name string, staticTypes map[string]reflect.Type, optionalIdentifiers map[string]struct{}) error {
	next := nextProjectionSignificant(source, end)
	if _, hasStaticType := staticTypes[name]; hasStaticType || next == ':' || next == '(' || next == '.' && isProjectionSymbolNamespace(name) || projectionFieldIsBuiltin(name) {
		return nil
	}
	previous := previousProjectionSignificant(source, start)
	if previous == '.' || previous == ']' || previous == ')' || isProjectionKeyword(name) {
		return nil
	}
	rootType := staticTypes[expressionRootName]
	for rootType != nil && rootType.Kind() == reflect.Pointer {
		rootType = rootType.Elem()
	}
	if _, optional := optionalIdentifiers[name]; optional && isProjectionSchemaType(rootType) {
		return nil
	}
	if rootType != nil && rootType.Kind() == reflect.Struct {
		return fmt.Errorf("type %s has no field %q", rootType, name)
	}
	return nil
}

func isProjectionKeyword(name string) bool {
	switch name {
	case "true", "false", "nil", "null", "not", "in", "and", "or", "matches", "contains", "startsWith", "endsWith", "let", "if", "else":
		return true
	default:
		return false
	}
}

func isProjectionSymbolNamespace(name string) bool {
	return compiler.HasNamespace(name)
}
