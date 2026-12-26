package projection

import (
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"

	"github.com/nexssp/flow/compiler"
)

func (p *composedProjection) StaticObjectValues() map[string]*compiler.Value {
	if p == nil {
		return nil
	}
	return staticProjectionObjectValuesWithSource(p.raw, p.pos, p.sourceRaw, p.sourceMap)
}

func staticProjectionObjectValues(raw string, pos compiler.Position) map[string]*compiler.Value {
	return staticProjectionObjectValuesWithSource(raw, pos, "", nil)
}

func staticProjectionObjectValuesWithSource(raw string, pos compiler.Position, sourceRaw string, sourceMap []int) map[string]*compiler.Value {
	source := "{" + raw + "}"
	tree, err := parser.Parse(source)
	if err != nil {
		return nil
	}
	object, ok := tree.Node.(*ast.MapNode)
	if !ok {
		return nil
	}
	values := make(map[string]*compiler.Value, len(object.Pairs))
	for _, node := range object.Pairs {
		pair, ok := node.(*ast.PairNode)
		if !ok {
			return nil
		}
		key, ok := projectionStaticKey(pair.Key)
		if !ok {
			return nil
		}
		value, ok := staticProjectionValue(pair.Value, source, pos, sourceRaw, sourceMap)
		if !ok {
			delete(values, key)
			continue
		}
		values[key] = value
	}
	if len(values) == 0 {
		return nil
	}
	return values
}

// StaticLiteralProjectionValue returns a projection as a recursive Flow value
// only when every key and nested value is a literal. It is used by build-time
// codegen; dynamic projection expressions remain the runtime evaluator's job.
func StaticLiteralProjectionValue(raw string, pos compiler.Position) (*compiler.Value, bool) {
	source := "{" + raw + "}"
	tree, err := parser.Parse(source)
	if err != nil {
		return nil, false
	}
	object, ok := tree.Node.(*ast.MapNode)
	if !ok {
		return nil, false
	}
	return staticLiteralProjectionValue(object, source, pos)
}

func staticLiteralProjectionValue(node ast.Node, source string, base compiler.Position) (*compiler.Value, bool) {
	value := &compiler.Value{Pos: projectionPositionAtOffset(base, source, node.Location().From)}
	switch current := node.(type) {
	case *ast.StringNode:
		value.Kind = compiler.ValueString
		value.Str = current.Value
	case *ast.IntegerNode:
		value.Kind = compiler.ValueTyped
		value.Typed = current.Value
	case *ast.FloatNode:
		value.Kind = compiler.ValueNumber
		value.Num = current.Value
	case *ast.BoolNode:
		value.Kind = compiler.ValueBool
		value.Bool = current.Value
	case *ast.IdentifierNode:
		if current.Value != "null" && current.Value != "nil" {
			return nil, false
		}
		value.Kind = compiler.ValueNull
	case *ast.NilNode:
		value.Kind = compiler.ValueNull
	case *ast.MapNode:
		value.Kind = compiler.ValueMap
		value.Map = make([]compiler.MapEntry, 0, len(current.Pairs))
		for _, node := range current.Pairs {
			pair, ok := node.(*ast.PairNode)
			if !ok {
				return nil, false
			}
			key, ok := projectionStaticKey(pair.Key)
			if !ok {
				return nil, false
			}
			item, ok := staticLiteralProjectionValue(pair.Value, source, base)
			if !ok {
				return nil, false
			}
			value.Map = append(value.Map, compiler.MapEntry{Key: key, Value: item})
		}
	case *ast.ArrayNode:
		value.Kind = compiler.ValueSlice
		value.Slice = make([]*compiler.Value, 0, len(current.Nodes))
		for _, node := range current.Nodes {
			item, ok := staticLiteralProjectionValue(node, source, base)
			if !ok {
				return nil, false
			}
			value.Slice = append(value.Slice, item)
		}
	default:
		return nil, false
	}
	return value, true
}

func staticProjectionValue(node ast.Node, source string, base compiler.Position, sourceRaw string, sourceMap []int) (*compiler.Value, bool) {
	value := &compiler.Value{Pos: staticProjectionSourcePosition(base, source, node.Location().From, sourceRaw, sourceMap)}
	switch current := node.(type) {
	case *ast.StringNode:
		value.Kind = compiler.ValueString
		value.Str = current.Value
	case *ast.IntegerNode:
		value.Kind = compiler.ValueNumber
		value.Num = float64(current.Value)
	case *ast.FloatNode:
		value.Kind = compiler.ValueNumber
		value.Num = current.Value
	case *ast.BoolNode:
		value.Kind = compiler.ValueBool
		value.Bool = current.Value
	case *ast.IdentifierNode:
		if current.Value != "null" && current.Value != "nil" {
			return nil, false
		}
		value.Kind = compiler.ValueNull
	case *ast.NilNode:
		value.Kind = compiler.ValueNull
	case *ast.MapNode:
		value.Kind = compiler.ValueMap
	case *ast.ArrayNode:
		value.Kind = compiler.ValueSlice
	case *ast.BytesNode:
		value.Kind = compiler.ValueTyped
		value.Typed = current.Value
	default:
		return nil, false
	}
	return value, true
}

func staticProjectionSourcePosition(base compiler.Position, source string, offset int, sourceRaw string, sourceMap []int) compiler.Position {
	if len(sourceMap) > 0 && offset > 0 && offset-1 < len(sourceMap) {
		originalOffset := sourceMap[offset-1] + 1
		return projectionPositionAtOffset(base, "{"+sourceRaw+"}", originalOffset)
	}
	return projectionPositionAtOffset(base, source, offset)
}

func projectionPositionAtOffset(base compiler.Position, source string, offset int) compiler.Position {
	for index := 0; index < offset && index < len(source); index++ {
		if source[index] == '\n' {
			base.Line++
			base.Col = 1
		} else {
			base.Col++
		}
	}
	return base
}
