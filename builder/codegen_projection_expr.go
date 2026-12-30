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
	default:
		const target = "generatedProjectionResult"
		statements, bodyErr := generatedProjectionAssignStatements(tree.Node, "environment", state.functions, target)
		if bodyErr != nil {
			position := generatedExpressionPosition(node, sourceName)
			return "", compiler.SourceError(position, "precompiled build cannot lower projection expression: %v; use nflow build --embedded", bodyErr)
		}
		projectionBody = "var " + target + " any; " + statements + "; return " + target + ", nil"
	}
	functions := generatedProjectionFunctionsReference(state.functions)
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
			fmt.Fprintf(&function, "argument%d, err := %s; if err != nil { return nil, err }; localEnvironment[%s] = argument%d;", index, generatedFunctionCoercion(fmt.Sprintf("arguments[%d]", index), parameter.Type), strconv.Quote(parameter.Name), index)
		}
		fmt.Fprintf(&function, "var generatedFunctionResult any\n%s\nreturn %s })", body, generatedFunctionCoercion("generatedFunctionResult", definition.Result))
		fmt.Fprintf(&output, "%s:%s,", strconv.Quote(name), function.String())
	}
	output.WriteString("}")
	return output.String(), nil
}

func generatedProjectionFunctionsReference(functions map[string]flowprojection.FunctionDefinition) string {
	if len(functions) == 0 {
		return "nil"
	}
	return "generatedProjectionFunctions"
}

func generatedFunctionCoercion(expression, typeName string) string {
	if _, primitive := flowprojection.ParseFunctionType(typeName); primitive {
		return fmt.Sprintf("runner.GeneratedProjectionCoerceFunctionValue(%s, %s)", expression, strconv.Quote(typeName))
	}
	return fmt.Sprintf("runner.GeneratedProjectionCoerceSchemaValue(%s, generatedSchemaRegistry(), %s)", expression, strconv.Quote(typeName))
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
		statements, err := generatedProjectionAssignStatements(child, environment, functions, valueVar)
		if err != nil {
			return "", fmt.Errorf("array item %d: %w", index, err)
		}
		body.WriteString("var " + valueVar + " any; " + statements + "; ")
		body.WriteString("values = append(values, " + valueVar + "); ")
	}
	if charge {
		body.WriteString("var chargeErr error; " + target + ", chargeErr = runner.GeneratedProjectionMeter(" + environment + ").Charge(values, nil); if chargeErr != nil { return nil, chargeErr }; ")
	} else {
		body.WriteString(target + " = values; ")
	}
	body.WriteString("}")
	return body.String(), nil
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
		keyTarget := fmt.Sprintf("%sKey%d", target, index)
		keyStatements, err := generatedProjectionAssignStatements(pair.Key, environment, functions, keyTarget)
		if err != nil {
			return "", fmt.Errorf("object key %d: %w", index, err)
		}
		keyTextTarget := fmt.Sprintf("%sKeyText%d", target, index)
		fmt.Fprintf(&body, "var %s any; %s; %s, err := runner.GeneratedProjectionStringKey(%s); if err != nil { return nil, err }; ",
			keyTarget, keyStatements, keyTextTarget, keyTarget)
		valueVar := fmt.Sprintf("%sEntry%d", target, index)
		valueStatements, err := generatedProjectionAssignStatements(pair.Value, environment, functions, valueVar)
		if err != nil {
			return "", fmt.Errorf("object value %d: %w", index, err)
		}
		body.WriteString("var " + valueVar + " any; " + valueStatements + "; ")
		fmt.Fprintf(&body, "values[%s] = %s; ", keyTextTarget, valueVar)
	}
	if charge {
		body.WriteString("var chargeErr error; " + target + ", chargeErr = runner.GeneratedProjectionMeter(" + environment + ").Charge(values, nil); if chargeErr != nil { return nil, chargeErr }; ")
	} else {
		body.WriteString(target + " = values; ")
	}
	body.WriteString("}")
	return body.String(), nil
}

// generatedProjectionAssignStatements lowers a supported eager node into
// statements assigning an already-declared target variable. It is used by
// structured projection lowering to avoid another nested closure.
//
//nolint:gocyclo // Flat dispatch over statement-flattenable projection node types.
func generatedProjectionAssignStatements(node exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition, target string) (string, error) {
	switch current := node.(type) {
	case *exprast.StringNode:
		if compiler.IsGeneratedConfigCLIIdentifier(current.Value) {
			return target + " = runner.GeneratedProjectionLookup(" + environment + ", " + strconv.Quote(current.Value) + ")", nil
		}
		return target + " = " + strconv.Quote(current.Value), nil
	case *exprast.IntegerNode:
		return target + " = int64(" + strconv.FormatInt(int64(current.Value), 10) + ")", nil
	case *exprast.FloatNode:
		return target + " = float64(" + strconv.FormatFloat(current.Value, 'g', -1, 64) + ")", nil
	case *exprast.BoolNode:
		return target + " = " + strconv.FormatBool(current.Value), nil
	case *exprast.NilNode:
		return target + " = nil", nil
	case *exprast.BytesNode:
		return target + " = []byte(" + strconv.Quote(string(current.Value)) + ")", nil
	case *exprast.ConstantNode:
		expression, err := generatedProjectionConstantCode(current.Value)
		if err != nil {
			return "", err
		}
		return target + " = " + expression, nil
	case *exprast.IdentifierNode:
		return target + " = runner.GeneratedProjectionLookup(" + environment + ", " + strconv.Quote(current.Value) + ")", nil
	case *exprast.PointerNode:
		return target + " = runner.GeneratedProjectionPointer(" + environment + ", " + strconv.Quote(current.Name) + ")", nil
	case *exprast.PredicateNode:
		return generatedProjectionAssignStatements(current.Node, environment, functions, target)
	case *exprast.VariableDeclaratorNode:
		if current.Value == nil || current.Expr == nil {
			return "", errors.New("let declaration is missing its value or body")
		}
		valVar := target + "Let"
		valueStatements, err := generatedProjectionAssignStatements(current.Value, environment, functions, valVar)
		if err != nil {
			return "", fmt.Errorf("let %q value: %w", current.Name, err)
		}
		bodyStatements, err := generatedProjectionAssignStatements(current.Expr, "localEnvironment", functions, target)
		if err != nil {
			return "", fmt.Errorf("let %q body: %w", current.Name, err)
		}
		return fmt.Sprintf("{\nvar %s any\n%s\nlocalEnvironment := runner.GeneratedProjectionBind(%s, %s, %s)\n_ = localEnvironment\n%s\n}",
			valVar, valueStatements, environment, strconv.Quote(current.Name), valVar, bodyStatements), nil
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
		if !generatedProjectionBinaryOperatorSupported(current.Operator) {
			return "", fmt.Errorf("binary operator %q is unsupported in precompiled projections", current.Operator)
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
		if current.Operator == ".." {
			return "{\nvar " + leftTarget + " any\n" + left + "\nvar " + rightTarget + " any\n" + right +
				"\nvar generatedBinaryErr error\n" + target + ", generatedBinaryErr = runner.GeneratedProjectionMeter(" + environment +
				").Range(" + leftTarget + ", " + rightTarget +
				")\nif generatedBinaryErr != nil { return nil, generatedBinaryErr }\n}", nil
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
			if identifier.Value == "__spread__" {
				var code strings.Builder
				code.WriteString("{\n")
				arguments := make([]string, len(current.Arguments))
				for index, argument := range current.Arguments {
					arguments[index] = fmt.Sprintf("generatedSpreadArgument%d", index)
					statements, err := generatedProjectionAssignStatements(argument, environment, functions, arguments[index])
					if err != nil {
						return "", fmt.Errorf("spread argument %d: %w", index, err)
					}
					code.WriteString("var " + arguments[index] + " any\n" + statements + "\n")
				}
				code.WriteString("var generatedSpreadErr error\n" + target + ", generatedSpreadErr = runner.GeneratedProjectionSpread(" +
					strings.Join(arguments, ", ") + ")\nif generatedSpreadErr != nil { return nil, generatedSpreadErr }\n}")
				return code.String(), nil
			}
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
		return "", fmt.Errorf("function %q is not in the generated subset", current.Name)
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
			code.WriteString("var " + letTarget + " any\n" + letValue + "\nrunner.GeneratedProjectionBindMutable(localEnvironment, " + strconv.Quote(declaration.Name) + ", " + letTarget + ")\n")
		}
		const resultTarget = "generatedSequenceResult"
		last, err := generatedProjectionAssignStatements(current.Nodes[len(current.Nodes)-1], "localEnvironment", functions, resultTarget)
		if err != nil {
			return "", err
		}
		code.WriteString("var " + resultTarget + " any\n" + last + "\n" + target + " = " + resultTarget + "\n}")
		return code.String(), nil
	default:
		return "", fmt.Errorf("expression node %T is not in the generated subset", node)
	}
}

func generatedProjectionBuiltinCharges(name string) bool {
	switch name {
	case "map", generatedProjectionFilterBuiltin, "take", "sortBy", "merge", "uniq",
		"concat", "flatten", "reverse", "sort", "keys", "values", "toPairs", "fromPairs":
		return true
	default:
		return false
	}
}

// generatedProjectionBuiltinCallStatements lowers a builtin call and charges
// collection-producing builtins against the evaluation's memory budget.
func generatedProjectionBuiltinCallStatements(name string, arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition, target string) (statements string, handled bool, err error) {
	statements, handled, err = generatedProjectionBuiltinCallStatementsUncharged(name, arguments, environment, functions, target)
	if err != nil || !handled || !generatedProjectionBuiltinCharges(name) {
		return statements, handled, err
	}
	return statements + "\n{\nvar generatedBuiltinChargeErr error\n" + target +
		", generatedBuiltinChargeErr = runner.GeneratedProjectionMeter(" + environment + ").Charge(" + target +
		", nil)\nif generatedBuiltinChargeErr != nil { return nil, generatedBuiltinChargeErr }\n}", true, nil
}

//nolint:gocyclo // Flat dispatch over the generated projection builtin subset.
func generatedProjectionBuiltinCallStatementsUncharged(name string, arguments []exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition, target string) (statements string, handled bool, err error) {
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

func generatedProjectionConstantCode(value any) (string, error) {
	switch current := value.(type) {
	case nil:
		return "nil", nil
	case string:
		return strconv.Quote(current), nil
	case bool:
		return strconv.FormatBool(current), nil
	case int:
		return "int64(" + strconv.Itoa(current) + ")", nil
	case float64:
		return "float64(" + strconv.FormatFloat(current, 'g', -1, 64) + ")", nil
	default:
		return "", fmt.Errorf("constant type %T is unsupported", value)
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

func generatedProjectionCallbackFunction(expression exprast.Node, environment string, functions map[string]flowprojection.FunctionDefinition) (string, error) {
	if wrapper, ok := expression.(*exprast.PredicateNode); ok {
		expression = wrapper.Node
	}
	const target = "generatedCallbackResult"
	statements, err := generatedProjectionAssignStatements(expression, "itemEnvironment", functions, target)
	if err != nil {
		return "", err
	}
	if !strings.Contains(statements, "itemEnvironment") {
		return "func() func(item any, index int) (any, error) { return func(item any, index int) (any, error) { var " +
			target + " any; " + statements + "; return " + target + ", nil } }()", nil
	}
	return "func() func(item any, index int) (any, error) { rootFields := runner.GeneratedProjectionRootFields(" +
		environment + "); return func(item any, index int) (any, error) { itemEnvironment := runner.GeneratedProjectionChildEnvironmentWithRootFields(" +
		environment + ", item, index, rootFields); var " + target + " any; " + statements + "; return " + target + ", nil } }()", nil
}
