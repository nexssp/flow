package builder

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/nexssp/flow/compiler"
)

func generatedAtomNeedsDynamicArguments(atom *compiler.Atom) bool {
	if atom == nil {
		return false
	}
	if len(atom.ArgSpreads) != 0 {
		return true
	}
	for _, value := range atom.Args {
		if !generatedStaticValueAllowed(value) {
			return true
		}
	}
	return false
}

func generatedAtomArgumentsNeedEnvironment(atom *compiler.Atom) bool {
	if atom == nil {
		return false
	}
	if slices.ContainsFunc(atom.ArgSpreads, generatedValueNeedsEnvironment) {
		return true
	}
	for _, value := range atom.Args {
		if generatedValueNeedsEnvironment(value) {
			return true
		}
	}
	return false
}

func generatedValueNeedsEnvironment(value *compiler.Value) bool {
	if value == nil {
		return false
	}
	switch value.Kind {
	case compiler.ValueExpression:
		return true
	case compiler.ValueMap:
		if slices.ContainsFunc(value.Spreads, generatedValueNeedsEnvironment) {
			return true
		}
		for _, entry := range value.Map {
			if generatedValueNeedsEnvironment(entry.Value) {
				return true
			}
		}
	case compiler.ValueSlice:
		return slices.ContainsFunc(value.Slice, generatedValueNeedsEnvironment)
	case compiler.ValueString, compiler.ValueBare, compiler.ValueNumber, compiler.ValueBool, compiler.ValueNull, compiler.ValueRef, compiler.ValueTyped:
		return false
	}
	return false
}

func generatedDynamicArgumentsFactory(atom *compiler.Atom, sourceName string, state *generatedLoweringState) (string, error) {
	state.needsContext = true
	var source strings.Builder
	source.WriteString("func(ctx context.Context, input any, resolved action.AnyAction) (map[string]any, error) {\n")
	source.WriteString("\targuments := make(map[string]any)\n")
	if generatedAtomArgumentsNeedEnvironment(atom) {
		source.WriteString("\tenvironment := runner.MergeGeneratedCLIEnvironment(ctx, compiler.MergeSymbolNamespaces(ctx, compiler.BuildEnv(input)))\n")
	}
	paramKeys := make([]string, 0, len(atom.Params))
	for key := range atom.Params {
		paramKeys = append(paramKeys, key)
	}
	sort.Strings(paramKeys)
	for _, key := range paramKeys {
		fmt.Fprintf(&source, "\targuments[%s] = %s\n", strconv.Quote(key), strconv.Quote(atom.Params[key]))
	}
	paramValueKeys := make([]string, 0, len(atom.ParamValues))
	for key := range atom.ParamValues {
		paramValueKeys = append(paramValueKeys, key)
	}
	sort.Strings(paramValueKeys)
	for _, key := range paramValueKeys {
		expression, usesMath, usesTime, err := generatedNativeValueExpression(atom.ParamValues[key])
		if err != nil {
			return "", compiler.SourceError(atom.Pos, "precompiled build cannot lower native argument %q: %v; use nflow build --embedded", key, err)
		}
		state.needsMath = state.needsMath || usesMath
		state.needsTime = state.needsTime || usesTime
		fmt.Fprintf(&source, "\targuments[%s] = %s\n", strconv.Quote(key), expression)
	}
	for index, spread := range atom.ArgSpreads {
		statements, err := generatedDynamicValueStatements(spread, sourceName, state, fmt.Sprintf("spread%d", index))
		if err != nil {
			return "", compiler.SourceError(atom.Pos, "precompiled build cannot lower argument spread %d for action %q: %v; use nflow build --embedded", index+1, atom.Name, err)
		}
		source.WriteString(statements)
		fmt.Fprintf(&source, "\tif err := runner.GeneratedValueMergeArguments(arguments, spread%d); err != nil { return nil, err }\n", index)
	}
	argKeys := make([]string, 0, len(atom.Args))
	for key := range atom.Args {
		argKeys = append(argKeys, key)
	}
	sort.Strings(argKeys)
	for index, key := range argKeys {
		statements, err := generatedDynamicValueStatements(atom.Args[key], sourceName, state, fmt.Sprintf("argument%d", index))
		if err != nil {
			return "", compiler.SourceError(atom.Pos, "precompiled build cannot lower argument %q for action %q: %v; use nflow build --embedded", key, atom.Name, err)
		}
		source.WriteString(statements)
		fmt.Fprintf(&source, "\targuments[%s] = argument%d\n", strconv.Quote(key), index)
	}
	generatedWriteAtomMetadata(&source, atom, "arguments")
	source.WriteString("\treturn arguments, nil\n}")
	return source.String(), nil
}

//nolint:gocyclo // Flat dispatch over the supported Flow value kinds.
func generatedDynamicValueExpression(value *compiler.Value, sourceName string, state *generatedLoweringState) (string, error) {
	if value == nil {
		return "runner.GeneratedProjectionValue(nil)", nil
	}
	if value.Kind == compiler.ValueString {
		if reference, ok := generatedCLIReferenceFromString(value.Str); ok {
			return fmt.Sprintf("runner.GeneratedProjectionValue(%s)", state.cliReferenceExpression(reference)), nil
		}
	}
	switch value.Kind {
	case compiler.ValueString:
		return fmt.Sprintf("runner.GeneratedProjectionValue(%s)", strconv.Quote(value.Str)), nil
	case compiler.ValueNumber:
		expression, err := generatedFloatExpression(value.Num)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("runner.GeneratedProjectionValue(%s)", expression), nil
	case compiler.ValueBool:
		return fmt.Sprintf("runner.GeneratedProjectionValue(%t)", value.Bool), nil
	case compiler.ValueNull:
		return "runner.GeneratedProjectionValue(nil)", nil
	case compiler.ValueTyped:
		expression, usesMath, usesTime, err := generatedNativeValueExpression(value.Typed)
		if err != nil {
			return "", err
		}
		state.needsMath = state.needsMath || usesMath
		state.needsTime = state.needsTime || usesTime
		return fmt.Sprintf("runner.GeneratedProjectionValue(%s)", expression), nil
	case compiler.ValueBare:
		if symbol, found := generatedResolveSymbolDeclaration(state.meta, value.Str); found {
			expression, usesMath, usesTime, err := generatedNativeValueExpression(compiler.RuntimeSymbolValue(symbol))
			if err != nil {
				return "", fmt.Errorf("symbol %q: %w", value.Str, err)
			}
			state.needsMath = state.needsMath || usesMath
			state.needsTime = state.needsTime || usesTime
			return fmt.Sprintf("runner.GeneratedProjectionValue(%s)", expression), nil
		}
		return fmt.Sprintf("runner.GeneratedProjectionValue(%s)", strconv.Quote(value.Str)), nil
	case compiler.ValueRef:
		if reference, ok := generatedCLIReferenceFromRef(value.Ref); ok {
			return fmt.Sprintf("runner.GeneratedProjectionValue(%s)", state.cliReferenceExpression(reference)), nil
		}
		return fmt.Sprintf("runner.GeneratedProjectionValue(runner.GeneratedValuePath(input, %s))", strconv.Quote(value.Ref)), nil
	case compiler.ValueExpression:
		code, err := generatedAssertionExpressionCode(value.Expression, state.functions, state.pipelineInputNames)
		if err != nil {
			return "", fmt.Errorf("expression %q: %w", value.Expression, err)
		}
		return fmt.Sprintf("(%s)(environment)", code), nil
	case compiler.ValueMap:
		return generatedDynamicMapExpression(value, sourceName, state)
	case compiler.ValueSlice:
		return generatedDynamicSliceExpression(value, sourceName, state)
	default:
		return "", fmt.Errorf("value kind %d is outside the supported generated subset", value.Kind)
	}
}

func generatedDynamicMapExpression(value *compiler.Value, sourceName string, state *generatedLoweringState) (string, error) {
	var source strings.Builder
	source.WriteString("func() (any, error) {\n")
	fmt.Fprintf(&source, "value := make(map[string]any, %d)\n", len(value.Map))
	for index, spread := range value.Spreads {
		expression, err := generatedDynamicValueExpression(spread, sourceName, state)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&source, "spread%d, err := %s\n", index, expression)
		source.WriteString("if err != nil { return nil, err }\n")
		fmt.Fprintf(&source, "if err := runner.GeneratedValueMergeObject(value, spread%d); err != nil { return nil, err }\n", index)
	}
	for index, entry := range value.Map {
		expression, err := generatedDynamicValueExpression(entry.Value, sourceName, state)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&source, "entry%d, err := %s\n", index, expression)
		source.WriteString("if err != nil { return nil, err }\n")
		fmt.Fprintf(&source, "value[%s] = entry%d\n", strconv.Quote(entry.Key), index)
	}
	source.WriteString("return value, nil\n}()")
	return source.String(), nil
}

func generatedDynamicSliceExpression(value *compiler.Value, sourceName string, state *generatedLoweringState) (string, error) {
	var source strings.Builder
	source.WriteString("func() (any, error) {\n")
	fmt.Fprintf(&source, "value := make([]any, 0, %d)\n", len(value.Slice))
	for index, item := range value.Slice {
		expression, err := generatedDynamicValueExpression(item, sourceName, state)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&source, "item%d, err := %s\n", index, expression)
		source.WriteString("if err != nil { return nil, err }\n")
		fmt.Fprintf(&source, "value = append(value, item%d)\n", index)
	}
	source.WriteString("return value, nil\n}()")
	return source.String(), nil
}

func generatedDynamicAtomActionExpression(atom *compiler.Atom, sourceName string, state *generatedLoweringState) (string, error) {
	factory, err := generatedDynamicArgumentsFactory(atom, sourceName, state)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("runner.NewGeneratedActionWithDynamicArguments(%s, %s, %s)",
		strconv.Quote(atom.Name), generatedPosition(atom.Pos, sourceName), factory), nil
}

func generatedRuntimeValueFactory(value *compiler.Value, sourceName string, state *generatedLoweringState) (string, error) {
	state.needsContext = true
	statements, err := generatedDynamicValueStatements(value, sourceName, state, "generatedValueResult")
	if err != nil {
		return "", err
	}
	var source strings.Builder
	source.WriteString("func(ctx context.Context, input any) (any, error) {\n")
	if generatedValueNeedsEnvironment(value) {
		source.WriteString("environment := runner.MergeGeneratedCLIEnvironment(ctx, compiler.MergeSymbolNamespaces(ctx, compiler.BuildEnv(input)))\n")
	}
	source.WriteString(statements)
	source.WriteString("\treturn generatedValueResult, nil\n}")
	return source.String(), nil
}

func generatedDynamicValueStatements(value *compiler.Value, sourceName string, state *generatedLoweringState, target string) (string, error) {
	if value == nil {
		return fmt.Sprintf("var %s any\n", target), nil
	}
	//nolint:exhaustive // Scalar and expression values fall through to the existing expression generator.
	switch value.Kind {
	case compiler.ValueMap:
		return generatedDynamicMapStatements(value, sourceName, state, target)
	case compiler.ValueSlice:
		return generatedDynamicSliceStatements(value, sourceName, state, target)
	default:
		expression, err := generatedDynamicValueExpression(value, sourceName, state)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("\tvar %s any\n\t{\n\t\tgeneratedAssigned, err := %s\n\t\tif err != nil { return nil, err }\n\t\t%s = generatedAssigned\n\t}\n", target, expression, target), nil
	}
}

func generatedDynamicMapStatements(value *compiler.Value, sourceName string, state *generatedLoweringState, target string) (string, error) {
	var source strings.Builder
	fmt.Fprintf(&source, "\tvar %s any\n\t{\n\t\tgeneratedObject := make(map[string]any, %d)\n", target, len(value.Map))
	for index, spread := range value.Spreads {
		child := fmt.Sprintf("generatedSpread%d", index)
		statements, err := generatedDynamicValueStatements(spread, sourceName, state, child)
		if err != nil {
			return "", err
		}
		source.WriteString(statements)
		fmt.Fprintf(&source, "\t\tif err := runner.GeneratedValueMergeObject(generatedObject, %s); err != nil { return nil, err }\n", child)
	}
	for index, entry := range value.Map {
		child := fmt.Sprintf("generatedEntry%d", index)
		statements, err := generatedDynamicValueStatements(entry.Value, sourceName, state, child)
		if err != nil {
			return "", err
		}
		source.WriteString(statements)
		fmt.Fprintf(&source, "\t\tgeneratedObject[%s] = %s\n", strconv.Quote(entry.Key), child)
	}
	fmt.Fprintf(&source, "\t\t%s = generatedObject\n\t}\n", target)
	return source.String(), nil
}

func generatedDynamicSliceStatements(value *compiler.Value, sourceName string, state *generatedLoweringState, target string) (string, error) {
	var source strings.Builder
	fmt.Fprintf(&source, "\tvar %s any\n\t{\n\t\tgeneratedSlice := make([]any, 0, %d)\n", target, len(value.Slice))
	for index, item := range value.Slice {
		child := fmt.Sprintf("generatedItem%d", index)
		statements, err := generatedDynamicValueStatements(item, sourceName, state, child)
		if err != nil {
			return "", err
		}
		source.WriteString(statements)
		fmt.Fprintf(&source, "\t\tgeneratedSlice = append(generatedSlice, %s)\n", child)
	}
	fmt.Fprintf(&source, "\t\t%s = generatedSlice\n\t}\n", target)
	return source.String(), nil
}

func generatedStreamParamsFactory(atom *compiler.Atom, sourceName string, state *generatedLoweringState) (string, error) {
	state.needsContext = true
	var source strings.Builder
	source.WriteString("func(ctx context.Context, input any) (map[string]any, error) {\n")
	source.WriteString("\tparams := make(map[string]any)\n")
	modifiers := compiler.ModifiersToMap(atom.Modifiers)
	modifierKeys := make([]string, 0, len(modifiers))
	for key := range modifiers {
		modifierKeys = append(modifierKeys, key)
	}
	sort.Strings(modifierKeys)
	for _, key := range modifierKeys {
		expression, usesMath, usesTime, err := generatedNativeValueExpression(modifiers[key])
		if err != nil {
			return "", compiler.SourceError(atom.Pos, "precompiled build cannot lower stream option %q on %q: %v; use nflow build --embedded", key, atom.Name, err)
		}
		state.needsMath = state.needsMath || usesMath
		state.needsTime = state.needsTime || usesTime
		fmt.Fprintf(&source, "\tparams[%s] = %s\n", strconv.Quote(key), expression)
	}
	paramKeys := make([]string, 0, len(atom.Params))
	for key := range atom.Params {
		paramKeys = append(paramKeys, key)
	}
	sort.Strings(paramKeys)
	for _, key := range paramKeys {
		if _, exists := modifiers[key]; exists {
			continue
		}
		fmt.Fprintf(&source, "\tparams[%s] = %s\n", strconv.Quote(key), strconv.Quote(atom.Params[key]))
	}
	paramValueKeys := make([]string, 0, len(atom.ParamValues))
	for key := range atom.ParamValues {
		paramValueKeys = append(paramValueKeys, key)
	}
	sort.Strings(paramValueKeys)
	for _, key := range paramValueKeys {
		expression, usesMath, usesTime, err := generatedNativeValueExpression(atom.ParamValues[key])
		if err != nil {
			return "", compiler.SourceError(atom.Pos, "precompiled build cannot lower stream parameter %q on %q: %v; use nflow build --embedded", key, atom.Name, err)
		}
		state.needsMath = state.needsMath || usesMath
		state.needsTime = state.needsTime || usesTime
		fmt.Fprintf(&source, "\tparams[%s] = %s\n", strconv.Quote(key), expression)
	}
	if generatedAtomArgumentsNeedEnvironment(atom) {
		source.WriteString("\tenvironment := runner.MergeGeneratedCLIEnvironment(ctx, compiler.MergeSymbolNamespaces(ctx, compiler.BuildEnv(input)))\n")
	}
	argKeys := make([]string, 0, len(atom.Args))
	for key := range atom.Args {
		argKeys = append(argKeys, key)
	}
	sort.Strings(argKeys)
	for index, key := range argKeys {
		expression, err := generatedDynamicValueExpression(atom.Args[key], sourceName, state)
		if err != nil {
			return "", compiler.SourceError(atom.Pos, "precompiled build cannot lower stream argument %q on %q: %v; use nflow build --embedded", key, atom.Name, err)
		}
		fmt.Fprintf(&source, "\tif _, exists := params[%s]; !exists {\n", strconv.Quote(key))
		fmt.Fprintf(&source, "\t\targument%d, err := %s\n", index, expression)
		source.WriteString("\t\tif err != nil { return nil, err }\n")
		fmt.Fprintf(&source, "\t\tparams[%s] = argument%d\n\t}\n", strconv.Quote(key), index)
	}
	for index, spread := range atom.ArgSpreads {
		expression, err := generatedDynamicValueExpression(spread, sourceName, state)
		if err != nil {
			return "", compiler.SourceError(atom.Pos, "precompiled build cannot lower stream spread %d on %q: %v; use nflow build --embedded", index+1, atom.Name, err)
		}
		fmt.Fprintf(&source, "\tspread%d, err := %s\n", index, expression)
		source.WriteString("\tif err != nil { return nil, err }\n")
		fmt.Fprintf(&source, "\tif err := runner.GeneratedValueMergeMissingArguments(params, spread%d); err != nil { return nil, err }\n", index)
	}
	source.WriteString("\treturn params, nil\n}")
	return source.String(), nil
}
