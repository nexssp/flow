package builder

import (
	"fmt"
	"strconv"
	"strings"

	exprast "github.com/expr-lang/expr/ast"
	exprparser "github.com/expr-lang/expr/parser"

	"github.com/nexssp/flow/compiler"
	flowprojection "github.com/nexssp/flow/extensions/projection"
)

func generatedProjectionExpression(node *compiler.ProjectionExpr, sourceName string, state *generatedLoweringState) (string, error) {
	prepared, err := flowprojection.GeneratedExpressionSource(node.Raw, state.expressionNames)
	if err != nil {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot prepare projection expression: %v; use nflow build without --precompiled", err)
	}
	tree, err := exprparser.Parse(prepared)
	if err != nil {
		return "", compiler.SourceError(generatedExpressionPosition(node, sourceName), "precompiled build cannot parse projection expression: %v; use nflow build without --precompiled", err)
	}
	code, err := generatedProjectionNodeCode(tree.Node, "environment")
	if err != nil {
		position := generatedExpressionPosition(node, sourceName)
		return "", compiler.SourceError(position, "precompiled build cannot lower projection expression: %v; use nflow build without --precompiled", err)
	}
	return fmt.Sprintf("runner.NewGeneratedProjection(%s, nil, func(environment map[string]any) (any, error) { return %s })", generatedPosition(node.Pos, sourceName), code), nil
}

func generatedProjectionNodeCode(node exprast.Node, environment string) (string, error) {
	if node == nil {
		return "", fmt.Errorf("empty expression node")
	}
	wrap := func(body string) string { return "func() (any, error) { " + body + " }()" }
	switch current := node.(type) {
	case *exprast.StringNode:
		return wrap("return " + strconv.Quote(current.Value) + ", nil"), nil
	case *exprast.IntegerNode:
		return wrap("return int64(" + strconv.FormatInt(int64(current.Value), 10) + "), nil"), nil
	case *exprast.FloatNode:
		return wrap("return float64(" + strconv.FormatFloat(current.Value, 'g', -1, 64) + "), nil"), nil
	case *exprast.BoolNode:
		return wrap("return " + strconv.FormatBool(current.Value) + ", nil"), nil
	case *exprast.NilNode:
		return wrap("return nil, nil"), nil
	case *exprast.BytesNode:
		return wrap("return []byte(" + strconv.Quote(string(current.Value)) + "), nil"), nil
	case *exprast.ConstantNode:
		return generatedProjectionConstantCode(current.Value)
	case *exprast.IdentifierNode:
		return wrap("return runner.GeneratedProjectionLookup(" + environment + ", " + strconv.Quote(current.Value) + "), nil"), nil
	case *exprast.PointerNode:
		return wrap("return runner.GeneratedProjectionPointer(" + environment + ", " + strconv.Quote(current.Name) + "), nil"), nil
	case *exprast.ChainNode:
		return generatedProjectionNodeCode(current.Node, environment)
	case *exprast.MemberNode:
		object, err := generatedProjectionNodeCode(current.Node, environment)
		if err != nil {
			return "", err
		}
		property, err := generatedProjectionNodeCode(current.Property, environment)
		if err != nil {
			return "", err
		}
		return wrap("object, err := " + object + "; if err != nil { return nil, err }; property, err := " + property + "; if err != nil { return nil, err }; return runner.GeneratedProjectionMember(object, property, " + strconv.FormatBool(current.Optional) + ")"), nil
	case *exprast.SliceNode:
		return "", fmt.Errorf("slice expressions are not yet supported")
	case *exprast.UnaryNode:
		value, err := generatedProjectionNodeCode(current.Node, environment)
		if err != nil {
			return "", err
		}
		return wrap("value, err := " + value + "; if err != nil { return nil, err }; return runner.GeneratedProjectionUnary(" + strconv.Quote(current.Operator) + ", value)"), nil
	case *exprast.BinaryNode:
		return generatedProjectionBinaryCode(current, environment)
	case *exprast.ConditionalNode:
		condition, err := generatedProjectionNodeCode(current.Cond, environment)
		if err != nil {
			return "", err
		}
		thenCode, err := generatedProjectionNodeCode(current.Exp1, environment)
		if err != nil {
			return "", err
		}
		elseCode, err := generatedProjectionNodeCode(current.Exp2, environment)
		if err != nil {
			return "", err
		}
		return wrap("conditionValue, err := " + condition + "; if err != nil { return nil, err }; condition, err := runner.GeneratedProjectionCondition(conditionValue); if err != nil { return nil, err }; if condition { return " + thenCode + " }; return " + elseCode), nil
	case *exprast.ArrayNode:
		var body strings.Builder
		body.WriteString("values := make([]any, 0, " + strconv.Itoa(len(current.Nodes)) + ");")
		for index, child := range current.Nodes {
			valueCode, err := generatedProjectionNodeCode(child, environment)
			if err != nil {
				return "", fmt.Errorf("array item %d: %w", index, err)
			}
			fmt.Fprintf(&body, "value%d, err := %s; if err != nil { return nil, err }; values = append(values, value%d);", index, valueCode, index)
		}
		body.WriteString("return values, nil")
		return wrap(body.String()), nil
	case *exprast.MapNode:
		var body strings.Builder
		body.WriteString("values := make(map[string]any, " + strconv.Itoa(len(current.Pairs)) + ");")
		for index, item := range current.Pairs {
			pair, ok := item.(*exprast.PairNode)
			if !ok {
				return "", fmt.Errorf("object entry %d is not a key-value pair", index)
			}
			keyCode, err := generatedProjectionNodeCode(pair.Key, environment)
			if err != nil {
				return "", fmt.Errorf("object key %d: %w", index, err)
			}
			valueCode, err := generatedProjectionNodeCode(pair.Value, environment)
			if err != nil {
				return "", fmt.Errorf("object value %d: %w", index, err)
			}
			fmt.Fprintf(&body, "key%d, err := %s; if err != nil { return nil, err }; keyText%d, err := runner.GeneratedProjectionStringKey(key%d); if err != nil { return nil, err }; value%d, err := %s; if err != nil { return nil, err }; values[keyText%d] = value%d;", index, keyCode, index, index, index, valueCode, index, index)
		}
		body.WriteString("return values, nil")
		return wrap(body.String()), nil
	case *exprast.SequenceNode:
		if len(current.Nodes) == 0 {
			return "", fmt.Errorf("empty expression sequence")
		}
		if len(current.Nodes) == 1 {
			return generatedProjectionNodeCode(current.Nodes[0], environment)
		}
		var body strings.Builder
		body.WriteString("localEnvironment := make(map[string]any, len(" + environment + ")); for name, value := range " + environment + " { localEnvironment[name] = value };")
		for index, expression := range current.Nodes[:len(current.Nodes)-1] {
			declaration, ok := expression.(*exprast.VariableDeclaratorNode)
			if !ok {
				return "", fmt.Errorf("sequence item %d is not a supported let declaration", index)
			}
			valueCode, err := generatedProjectionNodeCode(declaration.Value, "localEnvironment")
			if err != nil {
				return "", fmt.Errorf("let %q: %w", declaration.Name, err)
			}
			fmt.Fprintf(&body, "letValue%d, err := %s; if err != nil { return nil, err }; localEnvironment[%s] = letValue%d;", index, valueCode, strconv.Quote(declaration.Name), index)
		}
		lastCode, err := generatedProjectionNodeCode(current.Nodes[len(current.Nodes)-1], "localEnvironment")
		if err != nil {
			return "", err
		}
		body.WriteString("return " + lastCode)
		return wrap(body.String()), nil
	case *exprast.VariableDeclaratorNode:
		return generatedProjectionNodeCode(current.Expr, environment)
	case *exprast.PairNode:
		return "", fmt.Errorf("standalone object entry is unsupported")
	case *exprast.PredicateNode:
		return generatedProjectionNodeCode(current.Node, environment)
	case *exprast.BuiltinNode:
		return generatedProjectionBuiltinCode(current.Name, current.Arguments, environment)
	case *exprast.CallNode:
		callee, ok := current.Callee.(*exprast.IdentifierNode)
		if !ok {
			return "", fmt.Errorf("dynamic function calls are unsupported")
		}
		return generatedProjectionBuiltinCode(callee.Value, current.Arguments, environment)
	default:
		return "", fmt.Errorf("expression node %T is not in the generated subset", node)
	}
}

func generatedProjectionConstantCode(value any) (string, error) {
	switch current := value.(type) {
	case nil:
		return "func() (any, error) { return nil, nil }()", nil
	case string:
		return "func() (any, error) { return " + strconv.Quote(current) + ", nil }()", nil
	case bool:
		return "func() (any, error) { return " + strconv.FormatBool(current) + ", nil }()", nil
	case int:
		return "func() (any, error) { return int64(" + strconv.Itoa(current) + "), nil }()", nil
	case float64:
		return "func() (any, error) { return float64(" + strconv.FormatFloat(current, 'g', -1, 64) + "), nil }()", nil
	default:
		return "", fmt.Errorf("constant type %T is unsupported", value)
	}
}

func generatedProjectionBinaryCode(node *exprast.BinaryNode, environment string) (string, error) {
	if node.Operator == "|" {
		switch right := node.Right.(type) {
		case *exprast.BuiltinNode:
			arguments := append([]exprast.Node{node.Left}, right.Arguments...)
			return generatedProjectionBuiltinCode(right.Name, arguments, environment)
		case *exprast.CallNode:
			callee, ok := right.Callee.(*exprast.IdentifierNode)
			if !ok {
				return "", fmt.Errorf("dynamic pipeline calls are unsupported")
			}
			arguments := append([]exprast.Node{node.Left}, right.Arguments...)
			return generatedProjectionBuiltinCode(callee.Value, arguments, environment)
		default:
			return "", fmt.Errorf("pipeline right side %T is unsupported", node.Right)
		}
	}
	left, err := generatedProjectionNodeCode(node.Left, environment)
	if err != nil {
		return "", err
	}
	if node.Operator == "and" || node.Operator == "&&" || node.Operator == "or" || node.Operator == "||" || node.Operator == "??" {
		var body strings.Builder
		fmt.Fprintf(&body, "left, err := %s; if err != nil { return nil, err };", left)
		switch node.Operator {
		case "and", "&&":
			body.WriteString("condition, err := runner.GeneratedProjectionCondition(left); if err != nil { return nil, err }; if !condition { return false, nil };")
		case "or", "||":
			body.WriteString("condition, err := runner.GeneratedProjectionCondition(left); if err != nil { return nil, err }; if condition { return true, nil };")
		case "??":
			body.WriteString("if left != nil { return left, nil };")
		}
		right, err := generatedProjectionNodeCode(node.Right, environment)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&body, "right, err := %s; if err != nil { return nil, err };", right)
		if node.Operator == "and" || node.Operator == "&&" || node.Operator == "or" || node.Operator == "||" {
			body.WriteString("condition, err = runner.GeneratedProjectionCondition(right); if err != nil { return nil, err }; return condition, nil")
		} else {
			body.WriteString("return right, nil")
		}
		return "func() (any, error) { " + body.String() + " }()", nil
	}
	right, err := generatedProjectionNodeCode(node.Right, environment)
	if err != nil {
		return "", err
	}
	return "func() (any, error) { left, err := " + left + "; if err != nil { return nil, err }; right, err := " + right + "; if err != nil { return nil, err }; return runner.GeneratedProjectionBinary(" + strconv.Quote(node.Operator) + ", left, right) }()", nil
}

func generatedProjectionBuiltinCode(name string, arguments []exprast.Node, environment string) (string, error) {
	if name == "len" || name == "sum" {
		if len(arguments) != 1 {
			return "", fmt.Errorf("%s expects one argument", name)
		}
		argument, err := generatedProjectionNodeCode(arguments[0], environment)
		if err != nil {
			return "", err
		}
		helper := "GeneratedProjectionLen"
		if name == "sum" {
			helper = "GeneratedProjectionSum"
		}
		return "func() (any, error) { value, err := " + argument + "; if err != nil { return nil, err }; return runner." + helper + "(value) }()", nil
	}
	if name == "map" || name == "filter" {
		if len(arguments) != 2 {
			return "", fmt.Errorf("%s expects a sequence and predicate", name)
		}
		sequence, err := generatedProjectionNodeCode(arguments[0], environment)
		if err != nil {
			return "", err
		}
		predicate := arguments[1]
		if wrapper, ok := predicate.(*exprast.PredicateNode); ok {
			predicate = wrapper.Node
		}
		body, err := generatedProjectionNodeCode(predicate, "itemEnvironment")
		if err != nil {
			return "", err
		}
		helper := "GeneratedProjectionMap"
		if name == "filter" {
			helper = "GeneratedProjectionFilter"
		}
		callback := "func(item any, index int) (any, error) { itemEnvironment := runner.GeneratedProjectionChildEnvironment(" + environment + ", item, index); return " + body + " }"
		return "func() (any, error) { sequence, err := " + sequence + "; if err != nil { return nil, err }; return runner." + helper + "(sequence, " + callback + ") }()", nil
	}
	if name == "take" {
		if len(arguments) != 2 {
			return "", fmt.Errorf("take expects a sequence and count")
		}
		sequence, err := generatedProjectionNodeCode(arguments[0], environment)
		if err != nil {
			return "", err
		}
		count, err := generatedProjectionNodeCode(arguments[1], environment)
		if err != nil {
			return "", err
		}
		return "func() (any, error) { sequence, err := " + sequence + "; if err != nil { return nil, err }; count, err := " + count + "; if err != nil { return nil, err }; return runner.GeneratedProjectionTake(sequence, count) }()", nil
	}
	if name == "sortBy" {
		if len(arguments) != 2 && len(arguments) != 3 {
			return "", fmt.Errorf("sortBy expects a sequence, key expression, and optional direction")
		}
		descending := false
		if len(arguments) == 3 {
			direction, ok := arguments[2].(*exprast.StringNode)
			if !ok || direction.Value != "asc" && direction.Value != "desc" {
				return "", fmt.Errorf("sortBy direction must be the literal \"asc\" or \"desc\"")
			}
			descending = direction.Value == "desc"
		}
		sequence, err := generatedProjectionNodeCode(arguments[0], environment)
		if err != nil {
			return "", err
		}
		keyExpression := arguments[1]
		if wrapper, ok := keyExpression.(*exprast.PredicateNode); ok {
			keyExpression = wrapper.Node
		}
		key, err := generatedProjectionNodeCode(keyExpression, "itemEnvironment")
		if err != nil {
			return "", err
		}
		callback := "func(item any, index int) (any, error) { itemEnvironment := runner.GeneratedProjectionChildEnvironment(" + environment + ", item, index); return " + key + " }"
		return "func() (any, error) { sequence, err := " + sequence + "; if err != nil { return nil, err }; return runner.GeneratedProjectionSortByDirection(sequence, " + strconv.FormatBool(descending) + ", " + callback + ") }()", nil
	}
	if name == "merge" {
		var args []string
		for _, argument := range arguments {
			code, err := generatedProjectionNodeCode(argument, environment)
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
		return "func() (any, error) { " + body.String() + " }()", nil
	}
	return "", fmt.Errorf("function %q is not in the generated subset", name)
}
