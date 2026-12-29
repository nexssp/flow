package builder

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	exprast "github.com/expr-lang/expr/ast"
	exprparser "github.com/expr-lang/expr/parser"

	"github.com/nexssp/flow/compiler"
	flowprojection "github.com/nexssp/flow/extensions/projection"
)

// generatedProjectionFilterBuiltin is the expr builtin name used by the
// generated-projection subset dispatch below.
const generatedProjectionFilterBuiltin = "filter"

const generatedProjectionStringBuiltin = "string"

func generatedProjectionExpression(node *compiler.ProjectionExpr, sourceName string, state *generatedLoweringState) (string, error) {
	return generatedProjectionExpressionWithValues(node, sourceName, state, nil)
}

//nolint:gocyclo // Root-node dispatch stays flat so supported structured nodes can avoid nested closures.
func generatedProjectionExpressionWithValues(node *compiler.ProjectionExpr, sourceName string, state *generatedLoweringState, flowValues map[string]string) (string, error) {
	prepared, err := flowprojection.GeneratedExpressionSource(node.Raw, state.expressionNames, state.pipelineInputNames)
	if err != nil {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot prepare projection expression: %v; use nflow build --embedded", err)
	}
	tree, err := exprparser.Parse(prepared)
	if err != nil {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot parse projection expression: %v; use nflow build --embedded", err)
	}
	var projectionBody string
	switch root := tree.Node.(type) {
	case *exprast.MapNode:
		body, bodyErr := generatedProjectionMapBody(root, "environment", state.functions, true)
		if bodyErr != nil {
			position := generatedExpressionPosition(node, sourceName)
			return "", compiler.SourceError(position, "precompiled build cannot lower projection expression: %v; use nflow build --embedded", bodyErr)
		}
		projectionBody = body
	case *exprast.ArrayNode:
		body, bodyErr := generatedProjectionArrayBody(root, "environment", state.functions, true)
		if bodyErr != nil {
			position := generatedExpressionPosition(node, sourceName)
			return "", compiler.SourceError(position, "precompiled build cannot lower projection expression: %v; use nflow build --embedded", bodyErr)
		}
		projectionBody = body
	case *exprast.UnaryNode, *exprast.MemberNode, *exprast.ConditionalNode, *exprast.SliceNode, *exprast.ChainNode, *exprast.CallNode, *exprast.BuiltinNode, *exprast.SequenceNode:
		const target = "generatedProjectionResult"
		statements, bodyErr := generatedProjectionAssignStatements(root, "environment", state.functions, target)
		if bodyErr != nil {
			position := generatedExpressionPosition(node, sourceName)
			return "", compiler.SourceError(position, "precompiled build cannot lower projection expression: %v; use nflow build --embedded", bodyErr)
		}
		projectionBody = "var " + target + " any; " + statements + "; return " + target + ", nil"
	case *exprast.BinaryNode:
		if generatedProjectionCanFlattenBinary(root) {
			const target = "generatedProjectionResult"
			statements, bodyErr := generatedProjectionAssignStatements(root, "environment", state.functions, target)
			if bodyErr != nil {
				position := generatedExpressionPosition(node, sourceName)
				return "", compiler.SourceError(position, "precompiled build cannot lower projection expression: %v; use nflow build --embedded", bodyErr)
			}
			projectionBody = "var " + target + " any; " + statements + "; return " + target + ", nil"
			break
		}
		code, codeErr := generatedProjectionNodeCodeWithFunctions(tree.Node, "environment", state.functions)
		if codeErr != nil {
			position := generatedExpressionPosition(node, sourceName)
			return "", compiler.SourceError(position, "precompiled build cannot lower projection expression: %v; use nflow build --embedded", codeErr)
		}
		projectionBody = "return " + code
	default:
		code, codeErr := generatedProjectionNodeCodeWithFunctions(tree.Node, "environment", state.functions)
		if codeErr != nil {
			position := generatedExpressionPosition(node, sourceName)
			return "", compiler.SourceError(position, "precompiled build cannot lower projection expression: %v; use nflow build --embedded", codeErr)
		}
		projectionBody = "return " + code
	}
	functions, err := generatedProjectionFunctionsCode(state.functions)
	if err != nil {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot lower @func declarations: %v; use nflow build --embedded", err)
	}
	constructor := "runner.NewGeneratedProjection"
	if functions != "nil" {
		constructor = "runner.NewGeneratedProjectionWithFunctions"
	}
	referencedBindings := generatedProjectionReferencedBindings(node.Raw, state.expressionNames)
	var bindingArgs strings.Builder
	for _, name := range referencedBindings {
		fmt.Fprintf(&bindingArgs, ", %s", strconv.Quote(name))
	}
	if len(flowValues) != 0 {
		names := make([]string, 0, len(flowValues))
		for name := range flowValues {
			names = append(names, name)
		}
		sort.Strings(names)
		var literal strings.Builder
		literal.WriteString("map[string]action.AnyAction{")
		for _, name := range names {
			fmt.Fprintf(&literal, "%s:%s,", strconv.Quote(name), flowValues[name])
		}
		literal.WriteString("}")
		return fmt.Sprintf("runner.NewGeneratedProjectionWithFunctionsAndValues(%s, nil, %s, %s, func(environment map[string]any) (any, error) { %s }%s)",
			generatedPosition(node.Pos, sourceName), functions, literal.String(), projectionBody, bindingArgs.String()), nil
	}
	if constructor == "runner.NewGeneratedProjection" {
		return fmt.Sprintf("%s(%s, nil, func(environment map[string]any) (any, error) { %s }%s)", constructor, generatedPosition(node.Pos, sourceName), projectionBody, bindingArgs.String()), nil
	}
	return fmt.Sprintf("%s(%s, nil, %s, func(environment map[string]any) (any, error) { %s }%s)", constructor, generatedPosition(node.Pos, sourceName), functions, projectionBody, bindingArgs.String()), nil
}

func generatedProjectionReferencedBindings(raw string, bindingNames map[string]struct{}) []string {
	if len(bindingNames) == 0 {
		return nil
	}
	candidates := make([]string, 0, len(bindingNames))
	for name := range bindingNames {
		candidates = append(candidates, name)
	}
	sort.Strings(candidates)
	return flowprojection.ReferencedBindingNames(raw, candidates)
}

func generatedProjectionFunctionsCode(functions map[string]flowprojection.FunctionDefinition) (string, error) {
	if len(functions) == 0 {
		return "nil", nil
	}
	names := make([]string, 0, len(functions))
	for name := range functions {
		names = append(names, name)
	}
	sort.Strings(names)
	var output strings.Builder
	output.WriteString("map[string]runner.GeneratedProjectionFunction{")
	for _, name := range names {
		definition := functions[name]
		source, err := compiler.RewriteInterpolatedStrings(definition.Body)
		if err != nil {
			return "", compiler.SourceError(definition.Position, "@func %s: cannot rewrite body: %v", name, err)
		}
		tree, err := exprparser.Parse(source)
		if err != nil {
			return "", compiler.SourceError(definition.Position, "@func %s: cannot parse body: %v", name, err)
		}
		body, err := generatedProjectionAssignStatements(tree.Node, "localEnvironment", functions, "generatedFunctionResult")
		if err != nil {
			return "", compiler.SourceError(definition.Position, "@func %s: cannot lower body: %v", name, err)
		}
		var function strings.Builder
		fmt.Fprintf(&function, "runner.GeneratedProjectionFunction(func(environment map[string]any, arguments []any) (any, error) { if len(arguments) != %d { return nil, runner.GeneratedProjectionFunctionArgumentCount(%s, %d, len(arguments)) }; localEnvironment := runner.GeneratedProjectionFunctionEnvironment(environment);", len(definition.Parameters), strconv.Quote(name), len(definition.Parameters))
		for index, parameter := range definition.Parameters {
			fmt.Fprintf(&function, "argument%d, err := runner.GeneratedProjectionCoerceFunctionValue(arguments[%d], %s); if err != nil { return nil, err }; localEnvironment[%s] = argument%d;", index, index, strconv.Quote(parameter.Type), strconv.Quote(parameter.Name), index)
		}
		fmt.Fprintf(&function, "var generatedFunctionResult any\n%s\nreturn runner.GeneratedProjectionCoerceFunctionValue(generatedFunctionResult, %s) })", body, strconv.Quote(definition.Result))
		fmt.Fprintf(&output, "%s:%s,", strconv.Quote(name), function.String())
	}
	output.WriteString("}")
	return output.String(), nil
}

func generatedProjectionNodeCode(node exprast.Node) (string, error) {
	return generatedProjectionNodeCodeWithFunctions(node, "environment", nil)
}

func generatedProjectionNodeCodeWithFunctions(node exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	if node == nil {
		return "", errors.New("empty expression node")
	}
	if code, handled, err := generatedProjectionLeafCode(node, environment, functions); handled || err != nil {
		return code, err
	}
	return generatedProjectionCompositeCode(node, environment, functions)
}

func generatedProjectionLeafCode(node exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (code string, handled bool, err error) {
	wrap := generatedProjectionWrap
	switch current := node.(type) {
	case *exprast.StringNode:
		if compiler.IsGeneratedConfigCLIIdentifier(current.Value) {
			return wrap("return runner.GeneratedProjectionLookup(" + environment + ", " + strconv.Quote(current.Value) + "), nil"), true, nil
		}
		return wrap("return " + strconv.Quote(current.Value) + ", nil"), true, nil
	case *exprast.IntegerNode:
		return wrap("return int64(" + strconv.FormatInt(int64(current.Value), 10) + "), nil"), true, nil
	case *exprast.FloatNode:
		return wrap("return float64(" + strconv.FormatFloat(current.Value, 'g', -1, 64) + "), nil"), true, nil
	case *exprast.BoolNode:
		return wrap("return " + strconv.FormatBool(current.Value) + ", nil"), true, nil
	case *exprast.NilNode:
		return wrap("return nil, nil"), true, nil
	case *exprast.BytesNode:
		return wrap("return []byte(" + strconv.Quote(string(current.Value)) + "), nil"), true, nil
	case *exprast.ConstantNode:
		code, err := generatedProjectionConstantCode(current.Value)
		return code, true, err
	case *exprast.IdentifierNode:
		return wrap("return runner.GeneratedProjectionLookup(" + environment + ", " + strconv.Quote(current.Value) + "), nil"), true, nil
	case *exprast.PointerNode:
		return wrap("return runner.GeneratedProjectionPointer(" + environment + ", " + strconv.Quote(current.Name) + "), nil"), true, nil
	case *exprast.ChainNode:
		code, err := generatedProjectionChainCode(current, environment, functions)
		return code, true, err
	case *exprast.VariableDeclaratorNode:
		if current.Value == nil || current.Expr == nil {
			return "", true, errors.New("let declaration is missing its value or body")
		}
		valueCode, err := generatedProjectionNodeCodeWithFunctions(current.Value, environment, functions)
		if err != nil {
			return "", true, fmt.Errorf("let %q value: %w", current.Name, err)
		}
		bodyCode, err := generatedProjectionNodeCodeWithFunctions(current.Expr, "localEnvironment", functions)
		if err != nil {
			return "", true, fmt.Errorf("let %q body: %w", current.Name, err)
		}
		return generatedProjectionWrap("value, err := " + valueCode + "; if err != nil { return nil, err }; localEnvironment := runner.GeneratedProjectionBind(" + environment + ", " + strconv.Quote(current.Name) + ", value); _ = localEnvironment; return " + bodyCode), true, nil
	case *exprast.PairNode:
		return "", true, errors.New("standalone object entry is unsupported")
	case *exprast.PredicateNode:
		code, err := generatedProjectionNodeCodeWithFunctions(current.Node, environment, functions)
		return code, true, err
	default:
		return "", false, nil
	}
}

func generatedProjectionChainCode(node *exprast.ChainNode, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	type chainStep struct {
		optional bool
		member   *exprast.MemberNode
		slice    *exprast.SliceNode
	}
	var steps []chainStep
	base := node.Node
collect:
	for {
		switch current := base.(type) {
		case *exprast.MemberNode:
			steps = append(steps, chainStep{optional: current.Optional, member: current})
			base = current.Node
		case *exprast.SliceNode:
			steps = append(steps, chainStep{optional: current.Optional, slice: current})
			base = current.Node
		default:
			break collect
		}
	}
	baseCode, err := generatedProjectionNodeCodeWithFunctions(base, environment, functions)
	if err != nil {
		return "", err
	}
	var body strings.Builder
	fmt.Fprintf(&body, "value, err := %s; if err != nil { return nil, err }; ", baseCode)
	for index, current := range slices.Backward(steps) {
		if current.optional {
			body.WriteString("if runner.GeneratedProjectionIsNil(value) { return nil, nil }; ")
		}
		if current.member != nil {
			propertyCode, err := generatedProjectionNodeCodeWithFunctions(current.member.Property, environment, functions)
			if err != nil {
				return "", fmt.Errorf("member property: %w", err)
			}
			fmt.Fprintf(&body, "property%d, err := %s; if err != nil { return nil, err }; ", index, propertyCode)
			fmt.Fprintf(&body, "value, err = runner.GeneratedProjectionMember(value, property%d, %t); if err != nil { return nil, err }; ", index, current.optional)
			continue
		}
		fmt.Fprintf(&body, "var from%d, to%d any; ", index, index)
		if current.slice.To != nil {
			toCode, err := generatedProjectionNodeCodeWithFunctions(current.slice.To, environment, functions)
			if err != nil {
				return "", fmt.Errorf("slice end: %w", err)
			}
			fmt.Fprintf(&body, "to%d, err = %s; if err != nil { return nil, err }; ", index, toCode)
		}
		if current.slice.From != nil {
			fromCode, err := generatedProjectionNodeCodeWithFunctions(current.slice.From, environment, functions)
			if err != nil {
				return "", fmt.Errorf("slice start: %w", err)
			}
			fmt.Fprintf(&body, "from%d, err = %s; if err != nil { return nil, err }; ", index, fromCode)
		}
		fmt.Fprintf(&body, "value, err = runner.GeneratedProjectionSlice(value, from%d, %t, to%d, %t, %t); if err != nil { return nil, err }; ", index, current.slice.From != nil, index, current.slice.To != nil, current.optional)
	}
	body.WriteString("return value, nil")
	return "func() (any, error) { " + body.String() + " }()", nil
}

func generatedProjectionCompositeCode(node exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	wrap := generatedProjectionWrap
	switch current := node.(type) {
	case *exprast.MemberNode:
		object, err := generatedProjectionNodeCodeWithFunctions(current.Node, environment, functions)
		if err != nil {
			return "", err
		}
		property, err := generatedProjectionNodeCodeWithFunctions(current.Property, environment, functions)
		if err != nil {
			return "", err
		}
		return wrap("object, err := " + object + "; if err != nil { return nil, err }; property, err := " + property + "; if err != nil { return nil, err }; return runner.GeneratedProjectionMember(object, property, " + strconv.FormatBool(current.Optional) + ")"), nil
	case *exprast.SliceNode:
		return generatedProjectionSliceCode(current, environment, functions)
	case *exprast.UnaryNode:
		value, err := generatedProjectionNodeCodeWithFunctions(current.Node, environment, functions)
		if err != nil {
			return "", err
		}
		return wrap("value, err := " + value + "; if err != nil { return nil, err }; return runner.GeneratedProjectionUnary(" + strconv.Quote(current.Operator) + ", value)"), nil
	case *exprast.BinaryNode:
		return generatedProjectionBinaryCode(current, environment, functions)
	case *exprast.ConditionalNode:
		return generatedProjectionConditionalCode(current, environment, functions)
	case *exprast.ArrayNode:
		code, err := generatedProjectionArrayCode(current, environment, functions)
		return generatedProjectionCharged(environment, code, err)
	case *exprast.MapNode:
		code, err := generatedProjectionMapCode(current, environment, functions)
		return generatedProjectionCharged(environment, code, err)
	case *exprast.SequenceNode:
		return generatedProjectionSequenceCode(current, environment, functions)
	case *exprast.BuiltinNode:
		return generatedProjectionBuiltinCode(current.Name, current.Arguments, environment, functions)
	case *exprast.CallNode:
		return generatedProjectionCallCode(current, environment, functions, nil)
	default:
		return "", fmt.Errorf("expression node %T is not in the generated subset", node)
	}
}

func generatedProjectionWrap(body string) string {
	if strings.HasPrefix(body, "return ") && strings.HasSuffix(body, ", nil") && !strings.ContainsAny(body, ";\n") {
		value := strings.TrimSuffix(strings.TrimPrefix(body, "return "), ", nil")
		return "runner.GeneratedProjectionValue(" + value + ")"
	}
	return "func() (any, error) { " + body + " }()"
}

func generatedProjectionConditionalCode(node *exprast.ConditionalNode, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	condition, err := generatedProjectionNodeCodeWithFunctions(node.Cond, environment, functions)
	if err != nil {
		return "", err
	}
	thenCode, err := generatedProjectionNodeCodeWithFunctions(node.Exp1, environment, functions)
	if err != nil {
		return "", err
	}
	elseCode, err := generatedProjectionNodeCodeWithFunctions(node.Exp2, environment, functions)
	if err != nil {
		return "", err
	}
	body := "conditionValue, err := " + condition + "; if err != nil { return nil, err }; condition, err := runner.GeneratedProjectionCondition(conditionValue); if err != nil { return nil, err }; if condition { return " + thenCode + " }; return " + elseCode
	return generatedProjectionWrap(body), nil
}

func generatedProjectionArrayCode(node *exprast.ArrayNode, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	body, err := generatedProjectionArrayBody(node, environment, functions, false)
	if err != nil {
		return "", err
	}
	return generatedProjectionWrap(body), nil
}

func generatedProjectionArrayBody(node *exprast.ArrayNode, environment string, functions map[string]flowprojection.FunctionDefinition, charge bool) (string, error) {
	const target = "generatedProjectionResult"
	block, err := generatedProjectionArrayStatements(node, environment, functions, target, charge)
	if err != nil {
		return "", err
	}
	return "var " + target + " any; " + block + "; return " + target + ", nil", nil
}

func generatedProjectionArrayStatements(node *exprast.ArrayNode, environment string, functions map[string]flowprojection.FunctionDefinition, target string, charge bool) (string, error) {
	var body strings.Builder
	body.WriteString("{ values := make([]any, 0, " + strconv.Itoa(len(node.Nodes)) + "); ")
	for index, child := range node.Nodes {
		valueVar := fmt.Sprintf("%sEntry%d", target, index)
		switch nested := child.(type) {
		case *exprast.MapNode:
			block, err := generatedProjectionMapStatements(nested, environment, functions, valueVar, true)
			if err != nil {
				return "", fmt.Errorf("array item %d: %w", index, err)
			}
			body.WriteString("var " + valueVar + " any; " + block + "; ")
			body.WriteString("values = append(values, " + valueVar + "); ")
			continue
		case *exprast.ArrayNode:
			block, err := generatedProjectionArrayStatements(nested, environment, functions, valueVar, true)
			if err != nil {
				return "", fmt.Errorf("array item %d: %w", index, err)
			}
			body.WriteString("var " + valueVar + " any; " + block + "; ")
			body.WriteString("values = append(values, " + valueVar + "); ")
			continue
		case *exprast.BinaryNode:
			if !generatedProjectionCanFlattenBinary(nested) {
				break
			}
			statements, err := generatedProjectionAssignStatements(nested, environment, functions, valueVar)
			if err != nil {
				return "", fmt.Errorf("array item %d: %w", index, err)
			}
			body.WriteString("var " + valueVar + " any; " + statements + "; ")
			body.WriteString("values = append(values, " + valueVar + "); ")
			continue
		case *exprast.UnaryNode, *exprast.MemberNode, *exprast.SliceNode, *exprast.ChainNode, *exprast.CallNode, *exprast.BuiltinNode, *exprast.SequenceNode:
			statements, err := generatedProjectionAssignStatements(child, environment, functions, valueVar)
			if err != nil {
				return "", fmt.Errorf("array item %d: %w", index, err)
			}
			body.WriteString("var " + valueVar + " any; " + statements + "; ")
			body.WriteString("values = append(values, " + valueVar + "); ")
			continue
		case *exprast.ConditionalNode:
			statements, err := generatedProjectionAssignStatements(child, environment, functions, valueVar)
			if err != nil {
				return "", fmt.Errorf("array item %d: %w", index, err)
			}
			body.WriteString("var " + valueVar + " any; " + statements + "; ")
			body.WriteString("values = append(values, " + valueVar + "); ")
			continue
		}
		valueCode, err := generatedProjectionNodeCodeWithFunctions(child, environment, functions)
		if err != nil {
			return "", fmt.Errorf("array item %d: %w", index, err)
		}
		fmt.Fprintf(&body, "%s, err := %s; if err != nil { return nil, err }; values = append(values, %s); ", valueVar, valueCode, valueVar)
	}
	if charge {
		body.WriteString("var chargeErr error; " + target + ", chargeErr = runner.GeneratedProjectionMeter(" + environment + ").Charge(values, nil); if chargeErr != nil { return nil, chargeErr }; ")
	} else {
		body.WriteString(target + " = values; ")
	}
	body.WriteString("}")
	return body.String(), nil
}

func generatedProjectionMapCode(node *exprast.MapNode, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	body, err := generatedProjectionMapBody(node, environment, functions, false)
	if err != nil {
		return "", err
	}
	return generatedProjectionWrap(body), nil
}

func generatedProjectionMapBody(node *exprast.MapNode, environment string, functions map[string]flowprojection.FunctionDefinition, charge bool) (string, error) {
	const target = "generatedProjectionResult"
	block, err := generatedProjectionMapStatements(node, environment, functions, target, charge)
	if err != nil {
		return "", err
	}
	return "var " + target + " any; " + block + "; return " + target + ", nil", nil
}

func generatedProjectionMapStatements(node *exprast.MapNode, environment string, functions map[string]flowprojection.FunctionDefinition, target string, charge bool) (string, error) {
	var body strings.Builder
	body.WriteString("{ values := make(map[string]any, " + strconv.Itoa(len(node.Pairs)) + "); ")
	for index, item := range node.Pairs {
		pair, ok := item.(*exprast.PairNode)
		if !ok {
			return "", fmt.Errorf("object entry %d is not a key-value pair", index)
		}
		keyCode, err := generatedProjectionNodeCodeWithFunctions(pair.Key, environment, functions)
		if err != nil {
			return "", fmt.Errorf("object key %d: %w", index, err)
		}
		fmt.Fprintf(&body, "key%d, err := %s; if err != nil { return nil, err }; keyText%d, err := runner.GeneratedProjectionStringKey(key%d); if err != nil { return nil, err }; ", index, keyCode, index, index)
		valueVar := fmt.Sprintf("%sEntry%d", target, index)
		switch nested := pair.Value.(type) {
		case *exprast.MapNode:
			block, err := generatedProjectionMapStatements(nested, environment, functions, valueVar, true)
			if err != nil {
				return "", fmt.Errorf("object value %d: %w", index, err)
			}
			body.WriteString("var " + valueVar + " any; " + block + "; ")
		case *exprast.ArrayNode:
			block, err := generatedProjectionArrayStatements(nested, environment, functions, valueVar, true)
			if err != nil {
				return "", fmt.Errorf("object value %d: %w", index, err)
			}
			body.WriteString("var " + valueVar + " any; " + block + "; ")
		case *exprast.UnaryNode, *exprast.MemberNode, *exprast.SliceNode, *exprast.ChainNode, *exprast.CallNode, *exprast.BuiltinNode, *exprast.SequenceNode:
			statements, err := generatedProjectionAssignStatements(nested, environment, functions, valueVar)
			if err != nil {
				return "", fmt.Errorf("object value %d: %w", index, err)
			}
			body.WriteString("var " + valueVar + " any; " + statements + "; ")
		case *exprast.ConditionalNode:
			statements, err := generatedProjectionAssignStatements(nested, environment, functions, valueVar)
			if err != nil {
				return "", fmt.Errorf("object value %d: %w", index, err)
			}
			body.WriteString("var " + valueVar + " any; " + statements + "; ")
		default:
			if binary, ok := pair.Value.(*exprast.BinaryNode); ok && generatedProjectionCanFlattenBinary(binary) {
				statements, err := generatedProjectionAssignStatements(binary, environment, functions, valueVar)
				if err != nil {
					return "", fmt.Errorf("object value %d: %w", index, err)
				}
				body.WriteString("var " + valueVar + " any; " + statements + "; ")
				break
			}
			valueCode, err := generatedProjectionNodeCodeWithFunctions(pair.Value, environment, functions)
			if err != nil {
				return "", fmt.Errorf("object value %d: %w", index, err)
			}
			fmt.Fprintf(&body, "%s, err := %s; if err != nil { return nil, err }; ", valueVar, valueCode)
		}
		fmt.Fprintf(&body, "values[keyText%d] = %s; ", index, valueVar)
	}
	if charge {
		body.WriteString("var chargeErr error; " + target + ", chargeErr = runner.GeneratedProjectionMeter(" + environment + ").Charge(values, nil); if chargeErr != nil { return nil, chargeErr }; ")
	} else {
		body.WriteString(target + " = values; ")
	}
	body.WriteString("}")
	return body.String(), nil
}

func generatedProjectionCanFlattenBinary(node *exprast.BinaryNode) bool {
	return node != nil && (node.Operator == "|" || generatedProjectionBinaryOperatorSupported(node.Operator))
}

// generatedProjectionAssignStatements lowers a supported eager node into
// statements assigning an already-declared target variable. It is used by
// structured projection lowering to avoid another nested closure.
//
//nolint:gocyclo // Flat dispatch over statement-flattenable projection node types.
func generatedProjectionAssignStatements(node exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition, target string) (string, error) {
	switch current := node.(type) {
	case *exprast.MapNode:
		return generatedProjectionMapStatements(current, environment, functions, target, true)
	case *exprast.ArrayNode:
		return generatedProjectionArrayStatements(current, environment, functions, target, true)
	case *exprast.BinaryNode:
		if current.Operator == "|" {
			switch right := current.Right.(type) {
			case *exprast.BuiltinNode:
				arguments := append([]exprast.Node{current.Left}, right.Arguments...)
				statements, handled, err := generatedProjectionBuiltinCallStatements(right.Name, arguments, environment, functions, target)
				if err != nil {
					return "", err
				}
				if !handled {
					return "", fmt.Errorf("function %q is not in the generated subset", right.Name)
				}
				return statements, nil
			case *exprast.CallNode:
				clone := *right
				clone.Arguments = append([]exprast.Node{current.Left}, right.Arguments...)
				return generatedProjectionAssignStatements(&clone, environment, functions, target)
			default:
				return "", fmt.Errorf("pipeline right side %T is unsupported", current.Right)
			}
		}
		if !generatedProjectionCanFlattenBinary(current) {
			break
		}
		if err := generatedProjectionValidatePattern(current); err != nil {
			return "", err
		}
		leftTarget, rightTarget := target+"Left", target+"Right"
		left, err := generatedProjectionAssignStatements(current.Left, environment, functions, leftTarget)
		if err != nil {
			return "", err
		}
		if generatedProjectionIsLogicalOperator(current.Operator) {
			right, rightErr := generatedProjectionAssignStatements(current.Right, environment, functions, rightTarget)
			if rightErr != nil {
				return "", rightErr
			}
			var code strings.Builder
			code.WriteString("{\nvar " + leftTarget + " any\n" + left + "\n")
			if current.Operator == "??" {
				code.WriteString("if !runner.GeneratedProjectionIsNil(" + leftTarget + ") {\n" + target + " = " + leftTarget +
					"\n} else {\nvar " + rightTarget + " any\n" + right + "\n" + target + " = " + rightTarget + "\n}\n}")
				return code.String(), nil
			}
			code.WriteString("var generatedLeftCondition bool\nvar generatedBinaryErr error\ngeneratedLeftCondition, generatedBinaryErr = runner.GeneratedProjectionCondition(" +
				leftTarget + ")\nif generatedBinaryErr != nil { return nil, generatedBinaryErr }\n")
			if current.Operator == "and" || current.Operator == "&&" {
				code.WriteString(target + " = false\nif generatedLeftCondition {\nvar " + rightTarget + " any\n" + right +
					"\nvar generatedRightCondition bool\ngeneratedRightCondition, generatedBinaryErr = runner.GeneratedProjectionCondition(" +
					rightTarget + ")\nif generatedBinaryErr != nil { return nil, generatedBinaryErr }\n" + target +
					" = generatedRightCondition\n}\n}")
			} else {
				code.WriteString(target + " = true\nif !generatedLeftCondition {\nvar " + rightTarget + " any\n" + right +
					"\nvar generatedRightCondition bool\ngeneratedRightCondition, generatedBinaryErr = runner.GeneratedProjectionCondition(" +
					rightTarget + ")\nif generatedBinaryErr != nil { return nil, generatedBinaryErr }\n" + target +
					" = generatedRightCondition\n}\n}")
			}
			return code.String(), nil
		}
		right, err := generatedProjectionAssignStatements(current.Right, environment, functions, rightTarget)
		if err != nil {
			return "", err
		}
		return "{\nvar " + leftTarget + " any\n" + left + "\nvar " + rightTarget + " any\n" + right +
			"\nvar generatedBinaryErr error\n" + target + ", generatedBinaryErr = runner.GeneratedProjectionBinary(" +
			strconv.Quote(current.Operator) + ", " + leftTarget + ", " + rightTarget +
			")\nif generatedBinaryErr != nil { return nil, generatedBinaryErr }\n}", nil
	case *exprast.UnaryNode:
		operandTarget := target + "Operand"
		operand, err := generatedProjectionAssignStatements(current.Node, environment, functions, operandTarget)
		if err != nil {
			return "", err
		}
		return "{\nvar " + operandTarget + " any\n" + operand +
			"\nvar generatedUnaryErr error\n" + target + ", generatedUnaryErr = runner.GeneratedProjectionUnary(" +
			strconv.Quote(current.Operator) + ", " + operandTarget +
			")\nif generatedUnaryErr != nil { return nil, generatedUnaryErr }\n}", nil
	case *exprast.MemberNode:
		objectTarget, propertyTarget := target+"Object", target+"Property"
		object, err := generatedProjectionAssignStatements(current.Node, environment, functions, objectTarget)
		if err != nil {
			return "", err
		}
		property, err := generatedProjectionAssignStatements(current.Property, environment, functions, propertyTarget)
		if err != nil {
			return "", err
		}
		return "{\nvar " + objectTarget + " any\n" + object + "\nvar " + propertyTarget + " any\n" + property +
			"\nvar generatedMemberErr error\n" + target + ", generatedMemberErr = runner.GeneratedProjectionMember(" +
			objectTarget + ", " + propertyTarget + ", " + strconv.FormatBool(current.Optional) +
			")\nif generatedMemberErr != nil { return nil, generatedMemberErr }\n}", nil
	case *exprast.ConditionalNode:
		conditionTarget := target + "ConditionValue"
		condition, err := generatedProjectionAssignStatements(current.Cond, environment, functions, conditionTarget)
		if err != nil {
			return "", err
		}
		thenStatements, err := generatedProjectionAssignStatements(current.Exp1, environment, functions, target)
		if err != nil {
			return "", err
		}
		elseStatements, err := generatedProjectionAssignStatements(current.Exp2, environment, functions, target)
		if err != nil {
			return "", err
		}
		return "{\nvar " + conditionTarget + " any\n" + condition +
			"\nvar generatedCondition bool\nvar generatedConditionErr error\n" +
			"generatedCondition, generatedConditionErr = runner.GeneratedProjectionCondition(" + conditionTarget + ")\n" +
			"if generatedConditionErr != nil { return nil, generatedConditionErr }\n" +
			"if generatedCondition {\n" + thenStatements + "\n} else {\n" + elseStatements + "\n}\n}", nil
	case *exprast.SliceNode:
		baseTarget := target + "Base"
		base, err := generatedProjectionAssignStatements(current.Node, environment, functions, baseTarget)
		if err != nil {
			return "", err
		}
		fromTarget, toTarget := target+"From", target+"To"
		fromStatements, toStatements := "", ""
		if current.From != nil {
			fromStatements, err = generatedProjectionAssignStatements(current.From, environment, functions, fromTarget)
			if err != nil {
				return "", fmt.Errorf("slice start: %w", err)
			}
		}
		if current.To != nil {
			toStatements, err = generatedProjectionAssignStatements(current.To, environment, functions, toTarget)
			if err != nil {
				return "", fmt.Errorf("slice end: %w", err)
			}
		}
		var code strings.Builder
		code.WriteString("{\nvar " + baseTarget + " any\n" + base + "\n")
		if current.From != nil {
			code.WriteString("var " + fromTarget + " any\n" + fromStatements + "\n")
		}
		if current.To != nil {
			code.WriteString("var " + toTarget + " any\n" + toStatements + "\n")
		}
		fromValue, toValue := "nil", "nil"
		if current.From != nil {
			fromValue = fromTarget
		}
		if current.To != nil {
			toValue = toTarget
		}
		code.WriteString("var generatedSliceErr error\n" + target + ", generatedSliceErr = runner.GeneratedProjectionSlice(" +
			baseTarget + ", " + fromValue + ", " + strconv.FormatBool(current.From != nil) + ", " +
			toValue + ", " + strconv.FormatBool(current.To != nil) + ", " + strconv.FormatBool(current.Optional) +
			")\nif generatedSliceErr != nil { return nil, generatedSliceErr }\n}")
		return code.String(), nil
	case *exprast.ChainNode:
		type chainStep struct {
			optional bool
			member   *exprast.MemberNode
			slice    *exprast.SliceNode
		}
		var steps []chainStep
		base := current.Node
	collect:
		for {
			switch node := base.(type) {
			case *exprast.MemberNode:
				steps = append(steps, chainStep{optional: node.Optional, member: node})
				base = node.Node
			case *exprast.SliceNode:
				steps = append(steps, chainStep{optional: node.Optional, slice: node})
				base = node.Node
			default:
				break collect
			}
		}
		var code strings.Builder
		code.WriteString("{\nvar generatedChainValue any\n")
		baseStatements, err := generatedProjectionAssignStatements(base, environment, functions, "generatedChainValue")
		if err != nil {
			return "", err
		}
		code.WriteString(baseStatements + "\nvar generatedChainDone bool\nvar generatedChainErr error\n")
		for index, step := range slices.Backward(steps) {
			if step.optional {
				code.WriteString("if !generatedChainDone && runner.GeneratedProjectionIsNil(generatedChainValue) { " + target + " = nil; generatedChainDone = true }\n")
			}
			code.WriteString("if !generatedChainDone {\n")
			if step.member != nil {
				propertyTarget := fmt.Sprintf("generatedChainProperty%d", index)
				property, err := generatedProjectionAssignStatements(step.member.Property, environment, functions, propertyTarget)
				if err != nil {
					return "", err
				}
				code.WriteString("var " + propertyTarget + " any\n" + property + "\n")
				fmt.Fprintf(&code, "generatedChainValue, generatedChainErr = runner.GeneratedProjectionMember(generatedChainValue, %s, %t)\n", propertyTarget, step.member.Optional)
			} else {
				fromTarget := fmt.Sprintf("generatedChainFrom%d", index)
				toTarget := fmt.Sprintf("generatedChainTo%d", index)
				fromValue, toValue := "nil", "nil"
				if step.slice.From != nil {
					fromStatements, err := generatedProjectionAssignStatements(step.slice.From, environment, functions, fromTarget)
					if err != nil {
						return "", err
					}
					code.WriteString("var " + fromTarget + " any\n" + fromStatements + "\n")
					fromValue = fromTarget
				}
				if step.slice.To != nil {
					toStatements, err := generatedProjectionAssignStatements(step.slice.To, environment, functions, toTarget)
					if err != nil {
						return "", err
					}
					code.WriteString("var " + toTarget + " any\n" + toStatements + "\n")
					toValue = toTarget
				}
				fmt.Fprintf(&code, "generatedChainValue, generatedChainErr = runner.GeneratedProjectionSlice(generatedChainValue, %s, %t, %s, %t, %t)\n",
					fromValue, step.slice.From != nil, toValue, step.slice.To != nil, step.slice.Optional)
			}
			code.WriteString("if generatedChainErr != nil { return nil, generatedChainErr }\n}\n")
		}
		code.WriteString("if !generatedChainDone { " + target + " = generatedChainValue }\n}")
		return code.String(), nil
	case *exprast.CallNode:
		if identifier, ok := current.Callee.(*exprast.IdentifierNode); ok {
			statements, handled, err := generatedProjectionBuiltinCallStatements(identifier.Value, current.Arguments, environment, functions, target)
			if handled || err != nil {
				return statements, err
			}
		}
		if name, ok := generatedProjectionStaticCalleeName(current.Callee); ok {
			if _, exists := functions[name]; exists {
				arguments := make([]string, 0, len(current.Arguments))
				var code strings.Builder
				code.WriteString("{\n")
				for index, argument := range current.Arguments {
					argumentTarget := fmt.Sprintf("generatedFunctionArgument%d", index)
					statements, err := generatedProjectionAssignStatements(argument, environment, functions, argumentTarget)
					if err != nil {
						return "", fmt.Errorf("@func %s argument %d: %w", name, index, err)
					}
					code.WriteString("var " + argumentTarget + " any\n" + statements + "\n")
					arguments = append(arguments, argumentTarget)
				}
				code.WriteString("var generatedFunctionErr error\n" + target + ", generatedFunctionErr = runner.GeneratedProjectionCallNamed(" +
					environment + ", " + strconv.Quote(name) + ", []any{")
				code.WriteString(strings.Join(arguments, ", "))
				code.WriteString("})\nif generatedFunctionErr != nil { return nil, generatedFunctionErr }\n}")
				return code.String(), nil
			}
		}
		calleeTarget := target + "Callee"
		callee, err := generatedProjectionAssignStatements(current.Callee, environment, functions, calleeTarget)
		if err != nil {
			return "", fmt.Errorf("call target: %w", err)
		}
		argumentTargets := make([]string, len(current.Arguments))
		var call strings.Builder
		call.WriteString("{\nvar " + calleeTarget + " any\n" + callee + "\n")
		for index, argument := range current.Arguments {
			argumentTargets[index] = fmt.Sprintf("generatedCallArgument%d", index)
			statements, err := generatedProjectionAssignStatements(argument, environment, functions, argumentTargets[index])
			if err != nil {
				return "", fmt.Errorf("call argument %d: %w", index, err)
			}
			call.WriteString("var " + argumentTargets[index] + " any\n" + statements + "\n")
		}
		call.WriteString("var generatedCallErr error\n")
		if identifier, ok := current.Callee.(*exprast.IdentifierNode); ok {
			call.WriteString(target + ", generatedCallErr = runner.GeneratedProjectionCallNamedOrValue(" + environment + ", " +
				strconv.Quote(identifier.Value) + ", " + calleeTarget + ", []any{" + strings.Join(argumentTargets, ", ") + "})\n")
		} else {
			call.WriteString(target + ", generatedCallErr = runner.GeneratedProjectionCall(" + calleeTarget + ", []any{" +
				strings.Join(argumentTargets, ", ") + "})\n")
		}
		call.WriteString("if generatedCallErr != nil { return nil, generatedCallErr }\n}")
		return call.String(), nil
	case *exprast.BuiltinNode:
		statements, handled, err := generatedProjectionBuiltinCallStatements(current.Name, current.Arguments, environment, functions, target)
		if handled || err != nil {
			return statements, err
		}
	case *exprast.SequenceNode:
		if len(current.Nodes) == 0 {
			return "", errors.New("empty expression sequence")
		}
		if len(current.Nodes) == 1 {
			return generatedProjectionAssignStatements(current.Nodes[0], environment, functions, target)
		}
		var code strings.Builder
		code.WriteString("{\nlocalEnvironment := make(map[string]any, len(" + environment + "))\nfor name, value := range " + environment + " { localEnvironment[name] = value }\n")
		for index, expression := range current.Nodes[:len(current.Nodes)-1] {
			declaration, ok := expression.(*exprast.VariableDeclaratorNode)
			if !ok {
				return "", fmt.Errorf("sequence item %d is not a supported let declaration", index)
			}
			letTarget := fmt.Sprintf("generatedLetValue%d", index)
			letValue, err := generatedProjectionAssignStatements(declaration.Value, "localEnvironment", functions, letTarget)
			if err != nil {
				return "", fmt.Errorf("let %q: %w", declaration.Name, err)
			}
			code.WriteString("var " + letTarget + " any\n" + letValue + "\nlocalEnvironment = runner.GeneratedProjectionBind(localEnvironment, " + strconv.Quote(declaration.Name) + ", " + letTarget + ")\n")
		}
		const resultTarget = "generatedSequenceResult"
		last, err := generatedProjectionAssignStatements(current.Nodes[len(current.Nodes)-1], "localEnvironment", functions, resultTarget)
		if err != nil {
			return "", err
		}
		code.WriteString("var " + resultTarget + " any\n" + last + "\n" + target + " = " + resultTarget + "\n}")
		return code.String(), nil
	default:
		code, err := generatedProjectionNodeCodeWithFunctions(node, environment, functions)
		if err != nil {
			return "", err
		}
		return "{ generatedAssigned, err := " + code + "; if err != nil { return nil, err }; " + target + " = generatedAssigned }", nil
	}
	code, err := generatedProjectionNodeCodeWithFunctions(node, environment, functions)
	if err != nil {
		return "", err
	}
	return "{ generatedAssigned, err := " + code + "; if err != nil { return nil, err }; " + target + " = generatedAssigned }", nil
}

//nolint:goconst,gocyclo // Builtin name sets mirror the generated lowering dispatch.
func generatedProjectionBuiltinCallStatements(name string, arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition, target string) (statements string, handled bool, err error) {
	switch name {
	case "map", generatedProjectionFilterBuiltin, "all", "any", "none", "one", "count":
		if len(arguments) != 2 {
			return "", false, nil
		}
		sequenceTarget := target + "Sequence"
		sequence, err := generatedProjectionAssignStatements(arguments[0], environment, functions, sequenceTarget)
		if err != nil {
			return "", true, err
		}
		callback, err := generatedProjectionCallbackFunction(arguments[1], environment, functions)
		if err != nil {
			return "", true, err
		}
		helper := "GeneratedProjectionMap"
		switch name {
		case generatedProjectionFilterBuiltin:
			helper = "GeneratedProjectionFilter"
		case "all", "any", "none", "one", "count":
			helper = "GeneratedProjection" + strings.ToUpper(name[:1]) + name[1:]
		}
		return "{\nvar " + sequenceTarget + " any\n" + sequence + "\nvar generatedBuiltinErr error\n" + target +
			", generatedBuiltinErr = runner." + helper + "(" + sequenceTarget + ", " + callback +
			")\nif generatedBuiltinErr != nil { return nil, generatedBuiltinErr }\n}", true, nil
	case "take":
		if len(arguments) != 2 {
			return "", false, nil
		}
		sequenceTarget, countTarget := target+"Sequence", target+"Count"
		sequence, err := generatedProjectionAssignStatements(arguments[0], environment, functions, sequenceTarget)
		if err != nil {
			return "", true, err
		}
		count, err := generatedProjectionAssignStatements(arguments[1], environment, functions, countTarget)
		if err != nil {
			return "", true, err
		}
		return "{\nvar " + sequenceTarget + " any\n" + sequence + "\nvar " + countTarget + " any\n" + count +
			"\nvar generatedBuiltinErr error\n" + target + ", generatedBuiltinErr = runner.GeneratedProjectionTake(" +
			sequenceTarget + ", " + countTarget + ")\nif generatedBuiltinErr != nil { return nil, generatedBuiltinErr }\n}", true, nil
	case "sortBy":
		if len(arguments) != 2 && len(arguments) != 3 {
			return "", false, nil
		}
		descending := false
		if len(arguments) == 3 {
			direction, ok := arguments[2].(*exprast.StringNode)
			if !ok || direction.Value != "asc" && direction.Value != "desc" {
				return "", false, nil
			}
			descending = direction.Value == "desc"
		}
		sequenceTarget := target + "Sequence"
		sequence, err := generatedProjectionAssignStatements(arguments[0], environment, functions, sequenceTarget)
		if err != nil {
			return "", true, err
		}
		callback, err := generatedProjectionCallbackFunction(arguments[1], environment, functions)
		if err != nil {
			return "", true, err
		}
		return "{\nvar " + sequenceTarget + " any\n" + sequence + "\nvar generatedBuiltinErr error\n" + target +
			", generatedBuiltinErr = runner.GeneratedProjectionSortByDirection(" + sequenceTarget + ", " +
			strconv.FormatBool(descending) + ", " + callback +
			")\nif generatedBuiltinErr != nil { return nil, generatedBuiltinErr }\n}", true, nil
	case "merge":
		var code strings.Builder
		code.WriteString("{\n")
		argumentTargets := make([]string, len(arguments))
		for index, argument := range arguments {
			argumentTargets[index] = fmt.Sprintf("generatedMergeArgument%d", index)
			statements, err := generatedProjectionAssignStatements(argument, environment, functions, argumentTargets[index])
			if err != nil {
				return "", true, err
			}
			code.WriteString("var " + argumentTargets[index] + " any\n" + statements + "\n")
		}
		code.WriteString("var generatedBuiltinErr error\n" + target + ", generatedBuiltinErr = runner.GeneratedProjectionMerge(" +
			strings.Join(argumentTargets, ", ") + ")\nif generatedBuiltinErr != nil { return nil, generatedBuiltinErr }\n}")
		return code.String(), true, nil
	case "uniq":
		if len(arguments) != 1 {
			return "", false, nil
		}
		argumentTarget := target + "Argument"
		argument, err := generatedProjectionAssignStatements(arguments[0], environment, functions, argumentTarget)
		if err != nil {
			return "", true, err
		}
		return "{\nvar " + argumentTarget + " any\n" + argument + "\nvar generatedBuiltinErr error\n" + target +
			", generatedBuiltinErr = runner.GeneratedProjectionUniq(" + argumentTarget +
			")\nif generatedBuiltinErr != nil { return nil, generatedBuiltinErr }\n}", true, nil
	case "len", "sum", "type", "int", "float", generatedProjectionStringBuiltin:
		if len(arguments) != 1 {
			return "", false, nil
		}
		argumentTarget := target + "Argument"
		argument, err := generatedProjectionAssignStatements(arguments[0], environment, functions, argumentTarget)
		if err != nil {
			return "", true, err
		}
		switch name {
		case "len":
			return "{\nvar " + argumentTarget + " any\n" + argument + "\nvar generatedBuiltinErr error\n" +
				target + ", generatedBuiltinErr = runner.GeneratedProjectionLen(" + argumentTarget +
				")\nif generatedBuiltinErr != nil { return nil, generatedBuiltinErr }\n}", true, nil
		case "sum":
			return "{\nvar " + argumentTarget + " any\n" + argument + "\nvar generatedBuiltinErr error\n" +
				target + ", generatedBuiltinErr = runner.GeneratedProjectionSum(" + argumentTarget +
				")\nif generatedBuiltinErr != nil { return nil, generatedBuiltinErr }\n}", true, nil
		case "type":
			return "{\nvar " + argumentTarget + " any\n" + argument + "\n" +
				target + " = runner.GeneratedProjectionType(" + argumentTarget + ")\n}", true, nil
		case generatedProjectionStringBuiltin:
			return "{\nvar " + argumentTarget + " any\n" + argument + "\n" +
				target + " = runner.GeneratedProjectionString(" + argumentTarget + ")\n}", true, nil
		default:
			return "{\nvar " + argumentTarget + " any\n" + argument + "\nvar generatedBuiltinErr error\n" +
				target + ", generatedBuiltinErr = runner.GeneratedProjectionConvert(" + argumentTarget + ", " +
				strconv.Quote(name) + ")\nif generatedBuiltinErr != nil { return nil, generatedBuiltinErr }\n}", true, nil
		}
	case "toJSON", "fromJSON", "concat", "flatten", "get", "max", "min", "now", "reverse", "sort",
		"first", "last", "keys", "values", "toPairs", "fromPairs", "toBase64", "fromBase64":
		var code strings.Builder
		code.WriteString("{\n")
		argumentTargets := make([]string, len(arguments))
		for index, argument := range arguments {
			argumentTargets[index] = fmt.Sprintf("generatedBuiltinArgument%d", index)
			statements, err := generatedProjectionAssignStatements(argument, environment, functions, argumentTargets[index])
			if err != nil {
				return "", true, err
			}
			code.WriteString("var " + argumentTargets[index] + " any\n" + statements + "\n")
		}
		code.WriteString("var generatedBuiltinErr error\n" + target + ", generatedBuiltinErr = runner.GeneratedProjectionBuiltin(" +
			strconv.Quote(name))
		for _, argumentTarget := range argumentTargets {
			code.WriteString(", " + argumentTarget)
		}
		code.WriteString(")\nif generatedBuiltinErr != nil { return nil, generatedBuiltinErr }\n}")
		return code.String(), true, nil
	case "upper", "lower", "trim", "trimPrefix", "trimSuffix", "replace", "split", "splitAfter", "repeat", "join", "indexOf", "lastIndexOf", "hasPrefix", "hasSuffix":
		var code strings.Builder
		code.WriteString("{\n")
		argumentTargets := make([]string, len(arguments))
		for index, argument := range arguments {
			argumentTargets[index] = fmt.Sprintf("generatedBuiltinArgument%d", index)
			statements, err := generatedProjectionAssignStatements(argument, environment, functions, argumentTargets[index])
			if err != nil {
				return "", true, err
			}
			code.WriteString("var " + argumentTargets[index] + " any\n" + statements + "\n")
		}
		code.WriteString("var generatedBuiltinErr error\n" + target + ", generatedBuiltinErr = runner.GeneratedProjectionStringBuiltin(" +
			strconv.Quote(name))
		for _, argumentTarget := range argumentTargets {
			code.WriteString(", " + argumentTarget)
		}
		code.WriteString(")\nif generatedBuiltinErr != nil { return nil, generatedBuiltinErr }\n}")
		return code.String(), true, nil
	default:
		return "", false, nil
	}
}

func generatedProjectionSequenceCode(node *exprast.SequenceNode, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	if len(node.Nodes) == 0 {
		return "", errors.New("empty expression sequence")
	}
	if len(node.Nodes) == 1 {
		return generatedProjectionNodeCodeWithFunctions(node.Nodes[0], environment, functions)
	}
	var body strings.Builder
	body.WriteString("localEnvironment := make(map[string]any, len(" + environment + ")); for name, value := range " + environment + " { localEnvironment[name] = value };")
	for index, expression := range node.Nodes[:len(node.Nodes)-1] {
		declaration, ok := expression.(*exprast.VariableDeclaratorNode)
		if !ok {
			return "", fmt.Errorf("sequence item %d is not a supported let declaration", index)
		}
		valueCode, err := generatedProjectionNodeCodeWithFunctions(declaration.Value, "localEnvironment", functions)
		if err != nil {
			return "", fmt.Errorf("let %q: %w", declaration.Name, err)
		}
		fmt.Fprintf(&body, "letValue%d, err := %s; if err != nil { return nil, err }; localEnvironment = runner.GeneratedProjectionBind(localEnvironment, %s, letValue%d);", index, valueCode, strconv.Quote(declaration.Name), index)
	}
	lastCode, err := generatedProjectionNodeCodeWithFunctions(node.Nodes[len(node.Nodes)-1], "localEnvironment", functions)
	if err != nil {
		return "", err
	}
	body.WriteString("return " + lastCode)
	return generatedProjectionWrap(body.String()), nil
}

func generatedProjectionSliceCode(node *exprast.SliceNode, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	base, err := generatedProjectionNodeCodeWithFunctions(node.Node, environment, functions)
	if err != nil {
		return "", err
	}
	var body strings.Builder
	fmt.Fprintf(&body, "value, err := %s; if err != nil { return nil, err }; var from, to any;", base)
	if node.To != nil {
		to, err := generatedProjectionNodeCodeWithFunctions(node.To, environment, functions)
		if err != nil {
			return "", fmt.Errorf("slice end: %w", err)
		}
		fmt.Fprintf(&body, "to, err = %s; if err != nil { return nil, err };", to)
	}
	if node.From != nil {
		from, err := generatedProjectionNodeCodeWithFunctions(node.From, environment, functions)
		if err != nil {
			return "", fmt.Errorf("slice start: %w", err)
		}
		fmt.Fprintf(&body, "from, err = %s; if err != nil { return nil, err };", from)
	}
	fmt.Fprintf(&body, "return runner.GeneratedProjectionSlice(value, from, %t, to, %t, %t)", node.From != nil, node.To != nil, node.Optional)
	return "func() (any, error) { " + body.String() + " }()", nil
}

func generatedProjectionCallCode(node *exprast.CallNode, environment string, functions map[string]flowprojection.FunctionDefinition, prefix []exprast.Node) (string, error) {
	arguments := append(append([]exprast.Node(nil), prefix...), node.Arguments...)
	if identifier, ok := node.Callee.(*exprast.IdentifierNode); ok && identifier.Value == "__spread__" {
		return generatedProjectionSpreadCallCode(arguments, environment, functions)
	}
	if identifier, ok := node.Callee.(*exprast.IdentifierNode); ok && generatedProjectionIsBuiltin(identifier.Value) {
		return generatedProjectionBuiltinCode(identifier.Value, arguments, environment, functions)
	}
	if name, ok := generatedProjectionStaticCalleeName(node.Callee); ok {
		if _, exists := functions[name]; exists {
			return generatedProjectionNamedCallCode(name, arguments, environment, functions)
		}
	}
	callee, err := generatedProjectionNodeCodeWithFunctions(node.Callee, environment, functions)
	if err != nil {
		return "", fmt.Errorf("call target: %w", err)
	}
	var body strings.Builder
	fmt.Fprintf(&body, "callee, err := %s; if err != nil { return nil, err }; arguments := make([]any, 0, %d);", callee, len(arguments))
	for index, argument := range arguments {
		value, err := generatedProjectionNodeCodeWithFunctions(argument, environment, functions)
		if err != nil {
			return "", fmt.Errorf("call argument %d: %w", index, err)
		}
		fmt.Fprintf(&body, "argument%d, err := %s; if err != nil { return nil, err }; arguments = append(arguments, argument%d);", index, value, index)
	}
	if identifier, ok := node.Callee.(*exprast.IdentifierNode); ok {
		fmt.Fprintf(&body, "return runner.GeneratedProjectionCallNamedOrValue(%s, %s, callee, arguments)", environment, strconv.Quote(identifier.Value))
	} else {
		body.WriteString("return runner.GeneratedProjectionCall(callee, arguments)")
	}
	return "func() (any, error) { " + body.String() + " }()", nil
}

func generatedProjectionSpreadCallCode(arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	var body strings.Builder
	fmt.Fprintf(&body, "arguments := make([]any, 0, %d);", len(arguments))
	for index, argument := range arguments {
		value, err := generatedProjectionNodeCodeWithFunctions(argument, environment, functions)
		if err != nil {
			return "", fmt.Errorf("spread argument %d: %w", index, err)
		}
		fmt.Fprintf(&body, "argument%d, err := %s; if err != nil { return nil, err }; arguments = append(arguments, argument%d);", index, value, index)
	}
	body.WriteString("return runner.GeneratedProjectionSpread(arguments...)")
	return "func() (any, error) { " + body.String() + " }()", nil
}

func generatedProjectionNamedCallCode(name string, arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	var body strings.Builder
	fmt.Fprintf(&body, "arguments := make([]any, 0, %d);", len(arguments))
	for index, argument := range arguments {
		value, err := generatedProjectionNodeCodeWithFunctions(argument, environment, functions)
		if err != nil {
			return "", fmt.Errorf("@func %s argument %d: %w", name, index, err)
		}
		fmt.Fprintf(&body, "argument%d, err := %s; if err != nil { return nil, err }; arguments = append(arguments, argument%d);", index, value, index)
	}
	fmt.Fprintf(&body, "return runner.GeneratedProjectionCallNamed(%s, %s, arguments)", environment, strconv.Quote(name))
	return "func() (any, error) { " + body.String() + " }()", nil
}

func generatedProjectionStaticCalleeName(node exprast.Node) (string, bool) {
	switch current := node.(type) {
	case *exprast.IdentifierNode:
		return current.Value, true
	case *exprast.MemberNode:
		prefix, ok := generatedProjectionStaticCalleeName(current.Node)
		property, propertyOK := current.Property.(*exprast.StringNode)
		if !ok || !propertyOK {
			return "", false
		}
		return prefix + "." + property.Value, true
	default:
		return "", false
	}
}

func generatedProjectionIsBuiltin(name string) bool {
	switch name {
	case "len", "sum", "type", "int", "float", "map", generatedProjectionFilterBuiltin, "take", "sortBy", "merge",
		"all", "any", "none", "one", "count",
		"toJSON", "fromJSON", "concat", "flatten", "get", "max", "min", "now", "reverse", "sort",
		"first", "last", "keys", "values", "toPairs", "fromPairs", "toBase64", "fromBase64",
		"upper", "lower", "trim", "trimPrefix", "trimSuffix", "replace", "split", "splitAfter", "repeat", "join", "indexOf", "lastIndexOf", "hasPrefix", "hasSuffix":
		return true
	default:
		return false
	}
}

func generatedProjectionConstantCode(value any) (string, error) {
	switch current := value.(type) {
	case nil:
		return "runner.GeneratedProjectionValue(nil)", nil
	case string:
		return "runner.GeneratedProjectionValue(" + strconv.Quote(current) + ")", nil
	case bool:
		return "runner.GeneratedProjectionValue(" + strconv.FormatBool(current) + ")", nil
	case int:
		return "runner.GeneratedProjectionValue(int64(" + strconv.Itoa(current) + "))", nil
	case float64:
		return "runner.GeneratedProjectionValue(float64(" + strconv.FormatFloat(current, 'g', -1, 64) + "))", nil
	default:
		return "", fmt.Errorf("constant type %T is unsupported", value)
	}
}

func generatedProjectionBinaryCode(node *exprast.BinaryNode, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	if node.Operator == "|" {
		return generatedProjectionPipelineCode(node, environment, functions)
	}
	if !generatedProjectionBinaryOperatorSupported(node.Operator) {
		return "", fmt.Errorf("binary operator %q is unsupported in precompiled projections", node.Operator)
	}
	if err := generatedProjectionValidatePattern(node); err != nil {
		return "", err
	}
	left, err := generatedProjectionNodeCodeWithFunctions(node.Left, environment, functions)
	if err != nil {
		return "", err
	}
	if generatedProjectionIsLogicalOperator(node.Operator) {
		return generatedProjectionLogicalBinaryCode(node, left, environment, functions)
	}
	return generatedProjectionEagerBinaryCode(node, left, environment, functions)
}

func generatedProjectionPipelineCode(node *exprast.BinaryNode, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	switch right := node.Right.(type) {
	case *exprast.BuiltinNode:
		arguments := append([]exprast.Node{node.Left}, right.Arguments...)
		return generatedProjectionBuiltinCode(right.Name, arguments, environment, functions)
	case *exprast.CallNode:
		return generatedProjectionCallCode(right, environment, functions, []exprast.Node{node.Left})
	default:
		return "", fmt.Errorf("pipeline right side %T is unsupported", node.Right)
	}
}

func generatedProjectionValidatePattern(node *exprast.BinaryNode) error {
	pattern, ok := node.Right.(*exprast.StringNode)
	if ok && node.Operator == "matches" {
		if _, err := regexp.Compile(pattern.Value); err != nil {
			return fmt.Errorf("invalid matches pattern %q: %w", pattern.Value, err)
		}
	}
	return nil
}

func generatedProjectionIsLogicalOperator(operator string) bool {
	switch operator {
	case "and", "&&", "or", "||", "??":
		return true
	default:
		return false
	}
}

func generatedProjectionLogicalBinaryCode(node *exprast.BinaryNode, left, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	var body strings.Builder
	fmt.Fprintf(&body, "left, err := %s; if err != nil { return nil, err };", left)
	switch node.Operator {
	case "and", "&&":
		body.WriteString("condition, err := runner.GeneratedProjectionCondition(left); if err != nil { return nil, err }; if !condition { return false, nil };")
	case "or", "||":
		body.WriteString("condition, err := runner.GeneratedProjectionCondition(left); if err != nil { return nil, err }; if condition { return true, nil };")
	case "??":
		body.WriteString("if !runner.GeneratedProjectionIsNil(left) { return left, nil };")
	}
	rightCode, err := generatedProjectionNodeCodeWithFunctions(node.Right, environment, functions)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&body, "right, err := %s; if err != nil { return nil, err };", rightCode)
	if node.Operator == "and" || node.Operator == "&&" || node.Operator == "or" || node.Operator == "||" {
		body.WriteString("condition, err = runner.GeneratedProjectionCondition(right); if err != nil { return nil, err }; return condition, nil")
	} else {
		body.WriteString("return right, nil")
	}
	return "func() (any, error) { " + body.String() + " }()", nil
}

func generatedProjectionEagerBinaryCode(node *exprast.BinaryNode, left, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	right, err := generatedProjectionNodeCodeWithFunctions(node.Right, environment, functions)
	if err != nil {
		return "", err
	}
	if node.Operator == ".." {
		return "func() (any, error) { left, err := " + left + "; if err != nil { return nil, err }; right, err := " + right + "; if err != nil { return nil, err }; return runner.GeneratedProjectionMeter(" + environment + ").Range(left, right) }()", nil
	}
	return "func() (any, error) { left, err := " + left + "; if err != nil { return nil, err }; right, err := " + right + "; if err != nil { return nil, err }; return runner.GeneratedProjectionBinary(" + strconv.Quote(node.Operator) + ", left, right) }()", nil
}

func generatedProjectionBinaryOperatorSupported(operator string) bool {
	switch operator {
	case "and", "&&", "or", "||", "??",
		"==", "!=", "<", "<=", ">", ">=", "+", "-", "*", "/", "%", "**", "^",
		"in", "matches", "contains", "startsWith", "endsWith", "..":
		return true
	default:
		return false
	}
}

// generatedProjectionCharged counts the collection built by code against the
// evaluation's memory budget.
func generatedProjectionCharged(environment, code string, err error) (string, error) {
	if err != nil {
		return "", err
	}
	return "runner.GeneratedProjectionMeter(" + environment + ").Charge(" + code + ")", nil
}

func generatedProjectionBuiltinCode(name string, arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	code, err := generatedProjectionUnchargedBuiltinCode(name, arguments, environment, functions)
	switch name {
	case "map", generatedProjectionFilterBuiltin, "take", "sortBy", "merge", "uniq",
		"concat", "flatten", "reverse", "sort", "keys", "values", "toPairs", "fromPairs":
		return generatedProjectionCharged(environment, code, err)
	default:
		return code, err
	}
}

//nolint:gocyclo // Flat dispatch over the generated projection builtin subset.
func generatedProjectionUnchargedBuiltinCode(name string, arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	switch name {
	case "len", "sum":
		return generatedProjectionSingleArgumentBuiltin(name, arguments, environment, functions)
	case generatedProjectionStringBuiltin:
		if len(arguments) != 1 {
			return "", errors.New("string expects one argument")
		}
		argument, err := generatedProjectionNodeCodeWithFunctions(arguments[0], environment, functions)
		if err != nil {
			return "", err
		}
		return "func() (any, error) { value, err := " + argument + "; if err != nil { return nil, err }; return runner.GeneratedProjectionString(value), nil }()", nil
	case "type":
		if len(arguments) != 1 {
			return "", errors.New("type expects one argument")
		}
		argument, err := generatedProjectionNodeCodeWithFunctions(arguments[0], environment, functions)
		if err != nil {
			return "", err
		}
		return "func() (any, error) { value, err := " + argument + "; if err != nil { return nil, err }; return runner.GeneratedProjectionType(value), nil }()", nil
	case "int", "float":
		if len(arguments) != 1 {
			return "", fmt.Errorf("%s expects one argument", name)
		}
		argument, err := generatedProjectionNodeCodeWithFunctions(arguments[0], environment, functions)
		if err != nil {
			return "", err
		}
		return "func() (any, error) { value, err := " + argument + "; if err != nil { return nil, err }; return runner.GeneratedProjectionConvert(value, " + strconv.Quote(name) + ") }()", nil
	case "map", generatedProjectionFilterBuiltin:
		return generatedProjectionMapFilterBuiltin(name, arguments, environment, functions)
	case "all", "any", "none", "one", "count":
		return generatedProjectionCollectionPredicateBuiltin(name, arguments, environment, functions)
	case "toJSON", "fromJSON", "concat", "flatten", "get", "max", "min", "now", "reverse", "sort",
		"first", "last", "keys", "values", "toPairs", "fromPairs", "toBase64", "fromBase64":
		return generatedProjectionGenericBuiltinCode(name, arguments, environment, functions)
	case "upper", "lower", "trim", "trimPrefix", "trimSuffix", "replace", "split", "splitAfter", "repeat", "join", "indexOf", "lastIndexOf", "hasPrefix", "hasSuffix":
		return generatedProjectionStringBuiltinCode(name, arguments, environment, functions)
	case "take":
		return generatedProjectionTakeBuiltin(arguments, environment, functions)
	case "sortBy":
		return generatedProjectionSortByBuiltin(arguments, environment, functions)
	case "merge":
		return generatedProjectionMergeBuiltin(arguments, environment, functions)
	case "uniq":
		if len(arguments) != 1 {
			return "", errors.New("uniq expects one argument")
		}
		argument, err := generatedProjectionNodeCodeWithFunctions(arguments[0], environment, functions)
		if err != nil {
			return "", err
		}
		return "func() (any, error) { value, err := " + argument + "; if err != nil { return nil, err }; return runner.GeneratedProjectionUniq(value) }()", nil
	default:
		return "", fmt.Errorf("function %q is not in the generated subset", name)
	}
}

func generatedProjectionSingleArgumentBuiltin(name string, arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	if len(arguments) != 1 {
		return "", fmt.Errorf("%s expects one argument", name)
	}
	argument, err := generatedProjectionNodeCodeWithFunctions(arguments[0], environment, functions)
	if err != nil {
		return "", err
	}
	helper := "GeneratedProjectionLen"
	if name == "sum" {
		helper = "GeneratedProjectionSum"
	}
	return "func() (any, error) { value, err := " + argument + "; if err != nil { return nil, err }; return runner." + helper + "(value) }()", nil
}

func generatedProjectionGenericBuiltinCode(name string, arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	var body strings.Builder
	fmt.Fprintf(&body, "arguments := make([]any, 0, %d);", len(arguments))
	for index, argument := range arguments {
		value, err := generatedProjectionNodeCodeWithFunctions(argument, environment, functions)
		if err != nil {
			return "", fmt.Errorf("%s argument %d: %w", name, index+1, err)
		}
		fmt.Fprintf(&body, "argument%d, err := %s; if err != nil { return nil, err }; arguments = append(arguments, argument%d);", index, value, index)
	}
	fmt.Fprintf(&body, "return runner.GeneratedProjectionBuiltin(%s, arguments...)", strconv.Quote(name))
	return generatedProjectionWrap(body.String()), nil
}

func generatedProjectionMapFilterBuiltin(name string, arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	if len(arguments) != 2 {
		return "", fmt.Errorf("%s expects a sequence and predicate", name)
	}
	sequence, err := generatedProjectionNodeCodeWithFunctions(arguments[0], environment, functions)
	if err != nil {
		return "", err
	}
	callback, err := generatedProjectionCallbackFunction(arguments[1], environment, functions)
	if err != nil {
		return "", err
	}
	helper := "GeneratedProjectionMap"
	if name == generatedProjectionFilterBuiltin {
		helper = "GeneratedProjectionFilter"
	}
	return "func() (any, error) { sequence, err := " + sequence + "; if err != nil { return nil, err }; return runner." + helper + "(sequence, " + callback + ") }()", nil
}

func generatedProjectionCallbackFunction(expression exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	if wrapper, ok := expression.(*exprast.PredicateNode); ok {
		expression = wrapper.Node
	}
	const target = "generatedCallbackResult"
	statements, err := generatedProjectionAssignStatements(expression, "itemEnvironment", functions, target)
	if err != nil {
		return "", err
	}
	return "func(item any, index int) (any, error) { itemEnvironment := runner.GeneratedProjectionChildEnvironment(" +
		environment + ", item, index); var " + target + " any; " + statements + "; return " + target + ", nil }", nil
}

func generatedProjectionCollectionPredicateBuiltin(name string, arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	if len(arguments) != 2 {
		return "", fmt.Errorf("%s expects a sequence and predicate", name)
	}
	sequence, err := generatedProjectionNodeCodeWithFunctions(arguments[0], environment, functions)
	if err != nil {
		return "", err
	}
	callback, err := generatedProjectionCallbackFunction(arguments[1], environment, functions)
	if err != nil {
		return "", err
	}
	helper := "GeneratedProjection" + strings.ToUpper(name[:1]) + name[1:]
	return "func() (any, error) { sequence, err := " + sequence + "; if err != nil { return nil, err }; return runner." + helper + "(sequence, " + callback + ") }()", nil
}

func generatedProjectionStringBuiltinCode(name string, arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	var body strings.Builder
	fmt.Fprintf(&body, "arguments := make([]any, 0, %d);", len(arguments))
	for index, argument := range arguments {
		value, err := generatedProjectionNodeCodeWithFunctions(argument, environment, functions)
		if err != nil {
			return "", fmt.Errorf("%s argument %d: %w", name, index+1, err)
		}
		fmt.Fprintf(&body, "argument%d, err := %s; if err != nil { return nil, err }; arguments = append(arguments, argument%d);", index, value, index)
	}
	fmt.Fprintf(&body, "return runner.GeneratedProjectionStringBuiltin(%s, arguments...)", strconv.Quote(name))
	return generatedProjectionWrap(body.String()), nil
}

func generatedProjectionTakeBuiltin(arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	if len(arguments) != 2 {
		return "", errors.New("take expects a sequence and count")
	}
	sequence, err := generatedProjectionNodeCodeWithFunctions(arguments[0], environment, functions)
	if err != nil {
		return "", err
	}
	count, err := generatedProjectionNodeCodeWithFunctions(arguments[1], environment, functions)
	if err != nil {
		return "", err
	}
	return "func() (any, error) { sequence, err := " + sequence + "; if err != nil { return nil, err }; count, err := " + count + "; if err != nil { return nil, err }; return runner.GeneratedProjectionTake(sequence, count) }()", nil
}

func generatedProjectionSortByBuiltin(arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	if len(arguments) != 2 && len(arguments) != 3 {
		return "", errors.New("sortBy expects a sequence, key expression, and optional direction")
	}
	descending := false
	if len(arguments) == 3 {
		direction, ok := arguments[2].(*exprast.StringNode)
		if !ok || direction.Value != "asc" && direction.Value != "desc" {
			return "", errors.New("sortBy direction must be the literal \"asc\" or \"desc\"")
		}
		descending = direction.Value == "desc"
	}
	sequence, err := generatedProjectionNodeCodeWithFunctions(arguments[0], environment, functions)
	if err != nil {
		return "", err
	}
	callback, err := generatedProjectionCallbackFunction(arguments[1], environment, functions)
	if err != nil {
		return "", err
	}
	return "func() (any, error) { sequence, err := " + sequence + "; if err != nil { return nil, err }; return runner.GeneratedProjectionSortByDirection(sequence, " + strconv.FormatBool(descending) + ", " + callback + ") }()", nil
}

func generatedProjectionMergeBuiltin(arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	var args []string
	for _, argument := range arguments {
		code, err := generatedProjectionNodeCodeWithFunctions(argument, environment, functions)
		if err != nil {
			return "", err
		}
		args = append(args, code)
	}
	var body strings.Builder
	body.WriteString("values := make([]any, 0, " + strconv.Itoa(len(args)) + ");")
	for index, code := range args {
		fmt.Fprintf(&body, "value%d, err := %s; if err != nil { return nil, err }; values = append(values, value%d);", index, code, index)
	}
	body.WriteString("return runner.GeneratedProjectionMerge(values...)")
	return generatedProjectionWrap(body.String()), nil
}
