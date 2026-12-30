package runtime

import (
	"reflect"
	"strings"
	"time"

	"github.com/nexssp/flow/compiler/secret"
)

const (
	scalarTypeString   = "string"
	scalarTypeDuration = "duration"
	scalarTypeSecret   = "secret"
)

// ScalarType maps a schema scalar type name to its Go representation.
func ScalarType(name string) (reflect.Type, bool) {
	switch strings.TrimSpace(name) {
	case scalarTypeString:
		return reflect.TypeFor[string](), true
	case "bool":
		return reflect.TypeFor[bool](), true
	case "int":
		return reflect.TypeFor[int](), true
	case "int8":
		return reflect.TypeFor[int8](), true
	case "int16":
		return reflect.TypeFor[int16](), true
	case "int32":
		return reflect.TypeFor[int32](), true
	case "int64":
		return reflect.TypeFor[int64](), true
	case "uint":
		return reflect.TypeFor[uint](), true
	case "uint8":
		return reflect.TypeFor[uint8](), true
	case "uint16":
		return reflect.TypeFor[uint16](), true
	case "uint32":
		return reflect.TypeFor[uint32](), true
	case "uint64":
		return reflect.TypeFor[uint64](), true
	case "float32":
		return reflect.TypeFor[float32](), true
	case "float64":
		return reflect.TypeFor[float64](), true
	case scalarTypeDuration, "time.Duration":
		return reflect.TypeFor[time.Duration](), true
	case scalarTypeSecret:
		return reflect.TypeFor[secret.Value](), true
	case "any", "interface{}":
		return reflect.TypeFor[any](), true
	default:
		return nil, false
	}
}
