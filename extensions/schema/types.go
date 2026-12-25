package schema

import "strings"

const (
	goTypeInt16   = "int16"
	goTypeInt32   = "int32"
	goTypeInt64   = "int64"
	goTypeUint8   = "uint8"
	goTypeUint16  = "uint16"
	goTypeUint32  = "uint32"
	goTypeFloat64 = "float64"
)

// classifyFieldType fills Pointer, Slice, Map, ElemType, and Kind from
// the raw Type string.
func classifyFieldType(field *Field) {
	t := strings.TrimSpace(field.Type)
	if strings.HasPrefix(t, "*") {
		field.Pointer = true
		t = strings.TrimSpace(t[1:])
	}
	if strings.HasPrefix(t, "[]") {
		field.Slice = true
		field.ElemType = strings.TrimSpace(t[2:])
		field.ElemType = strings.TrimSpace(strings.TrimPrefix(field.ElemType, "*"))
		field.Kind = classifyScalar(field.ElemType)
		return
	}
	if strings.HasPrefix(t, "map[") {
		field.Map = true
		if end := strings.IndexByte(t, ']'); end > 0 && end < len(t)-1 {
			field.ElemType = strings.TrimSpace(t[end+1:])
			field.Kind = classifyScalar(field.ElemType)
		} else {
			field.Kind = KindAny
		}
		return
	}
	field.Kind = classifyScalar(t)
	if field.Kind == KindStruct {
		field.ElemType = t
	}
}

func classifyScalar(t string) Kind {
	switch t {
	case typeString:
		return KindString
	case "int", "int8", goTypeInt16, goTypeInt32, goTypeInt64,
		"uint", goTypeUint8, goTypeUint16, goTypeUint32, "uint64":
		return KindInt
	case "float32", goTypeFloat64:
		return KindFloat
	case "bool":
		return KindBool
	case "secret":
		return KindSecret
	case "duration", "time.Duration":
		return KindDuration
	case "any", "interface{}":
		return KindAny
	default:
		return KindStruct
	}
}

// IsScalarTypeName reports whether name is one of the scalar types supported by
// schema fields.
func IsScalarTypeName(name string) bool {
	switch classifyScalar(strings.TrimSpace(name)) {
	case KindString, KindInt, KindFloat, KindBool, KindDuration, KindAny, KindSecret:
		return true
	case KindStruct:
		return false
	default:
		return false
	}
}

// IsArrayItemType reports whether name is a declared schema or supported scalar
// type that can be selected as an element type for a schema-boundary array.
func IsArrayItemType(meta map[string]any, name string) bool {
	if _, ok := ByName(meta, name); ok {
		return true
	}
	return IsScalarTypeName(name)
}
