package compiler

import (
	"reflect"
	"strings"

	"github.com/nexssp/kernel/action"
)

// DeriveArgSchemas derives scalar argument contracts from the concrete request
// structs of typed unary actions. String fields become ArgString; callers that
// need capability-reference, secret, or other special semantics should keep an
// explicit contract for those fields.
func DeriveArgSchemas(actions ...action.AnyAction) map[string][]ArgFieldSpec {
	candidates := make([]typedDescribable, 0, len(actions))
	for _, candidate := range actions {
		if candidate == nil {
			continue
		}
		typed, ok := candidate.(typedDescribable)
		if !ok {
			continue
		}
		candidates = append(candidates, typed)
	}
	return deriveArgSchemas(candidates)
}

// DeriveStreamArgSchemas is the stream-source equivalent of DeriveArgSchemas.
func DeriveStreamArgSchemas(streams ...action.AnyStreamAction) map[string][]ArgFieldSpec {
	candidates := make([]typedDescribable, 0, len(streams))
	for _, candidate := range streams {
		if candidate == nil {
			continue
		}
		typed, ok := candidate.(typedDescribable)
		if !ok {
			continue
		}
		candidates = append(candidates, typed)
	}
	return deriveArgSchemas(candidates)
}

type typedDescribable interface {
	Describe() *action.Meta
	ReqPayload() any
}

func deriveArgSchemas(candidates []typedDescribable) map[string][]ArgFieldSpec {
	schemas := make(map[string][]ArgFieldSpec, len(candidates))
	for _, candidate := range candidates {
		meta := candidate.Describe()
		if meta == nil {
			continue
		}
		requestType := reflect.TypeOf(candidate.ReqPayload())
		for requestType != nil && requestType.Kind() == reflect.Pointer {
			requestType = requestType.Elem()
		}
		if requestType == nil || requestType.Kind() != reflect.Struct {
			continue
		}
		var fields []ArgFieldSpec
		for field := range requestType.Fields() {
			if !field.IsExported() {
				continue
			}
			jsonName, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if jsonName == "-" {
				continue
			}
			if jsonName == "" {
				jsonName = field.Name
			}
			kind, supported := derivedArgKind(field.Type)
			if !supported {
				continue
			}
			fields = append(fields, ArgFieldSpec{Name: jsonName, Kind: kind})
		}
		if len(fields) != 0 {
			schemas[meta.Name] = fields
		}
	}
	return schemas
}

func derivedArgKind(fieldType reflect.Type) (ArgKind, bool) {
	for fieldType.Kind() == reflect.Pointer {
		fieldType = fieldType.Elem()
	}
	//nolint:exhaustive // only scalar kinds produce contracts
	switch fieldType.Kind() {
	case reflect.String:
		return ArgString, true
	case reflect.Bool:
		return ArgBool, true
	case reflect.Float32, reflect.Float64:
		return ArgFloat, true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return ArgInt, true
	default:
		return ArgAny, false
	}
}
