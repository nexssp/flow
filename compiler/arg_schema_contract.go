package compiler

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/nexssp/kernel/action"
)

// validateBundleArgumentSchemas rejects typos and scalar-kind drift between a
// bundle's published argument contracts and the typed request struct of the
// action that owns them. Dynamic actions (request type any) remain compatible.
func validateBundleArgumentSchemas(bundle *Bundle) error {
	return validateArgumentSchemas(bundle.ID, bundle.Libraries, bundle.ArgSchemas)
}

// ValidateRuntimeBundleArgumentSchemas applies the same contract validation to
// parser-free runtime bundles used by generated builds.
func ValidateRuntimeBundleArgumentSchemas(bundle RuntimeBundle) error {
	return validateArgumentSchemas(bundle.ID, bundle.Libraries, bundle.ArgSchemas)
}

func validateArgumentSchemas(bundleID string, libraries []action.Library, argSchemas map[string][]ArgFieldSpec) error {
	if len(argSchemas) == 0 {
		return nil
	}
	if err := validateArgumentSchemaMetadata(bundleID, argSchemas); err != nil {
		return err
	}
	if len(libraries) == 0 {
		return nil
	}
	capabilities := make(map[string]typedDescribable)
	for index := range libraries {
		library := &libraries[index]
		for _, candidate := range library.Actions {
			addTypedDescribable(capabilities, candidate)
		}
		for _, candidate := range library.Sources {
			addTypedDescribable(capabilities, candidate)
		}
	}
	for name, fields := range argSchemas {
		typed, ok := capabilities[name]
		if !ok {
			continue
		}
		requestType := reflect.TypeOf(typed.ReqPayload())
		for requestType != nil && requestType.Kind() == reflect.Pointer {
			requestType = requestType.Elem()
		}
		if requestType == nil || requestType.Kind() != reflect.Struct {
			continue
		}
		for _, field := range fields {
			requestField, exists := requestStructField(requestType, field.Name)
			if !exists {
				return fmt.Errorf("bundle %q: argument %s.%s is not a field of request %s",
					bundleID, name, field.Name, requestType)
			}
			if err := validateArgumentKindMatchesField(bundleID, name, field, requestField.Type); err != nil {
				return err
			}
		}
	}
	return nil
}

func addTypedDescribable(capabilities map[string]typedDescribable, candidate action.Describable) {
	if candidate == nil {
		return
	}
	typed, ok := candidate.(typedDescribable)
	if !ok {
		return
	}
	if meta := typed.Describe(); meta != nil {
		capabilities[meta.Name] = typed
	}
}

func validateArgumentSchemaMetadata(bundleID string, argSchemas map[string][]ArgFieldSpec) error {
	for name, fields := range argSchemas {
		seen := make(map[string]struct{}, len(fields))
		for _, field := range fields {
			if field.Name == "" || strings.TrimSpace(field.Name) != field.Name {
				return fmt.Errorf("bundle %q: argument %s has invalid field name %q", bundleID, name, field.Name)
			}
			if _, duplicate := seen[field.Name]; duplicate {
				return fmt.Errorf("bundle %q: argument %s declares field %q more than once", bundleID, name, field.Name)
			}
			seen[field.Name] = struct{}{}
			if field.Kind > ArgSecret {
				return fmt.Errorf("bundle %q: argument %s.%s has invalid kind %d", bundleID, name, field.Name, field.Kind)
			}
		}
	}
	return nil
}

func requestStructField(requestType reflect.Type, name string) (reflect.StructField, bool) {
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
		if name == jsonName || name == field.Name {
			return field, true
		}
	}
	return reflect.StructField{}, false
}

func validateArgumentKindMatchesField(bundleID, capability string, spec ArgFieldSpec, fieldType reflect.Type) error {
	for fieldType.Kind() == reflect.Pointer {
		fieldType = fieldType.Elem()
	}
	if fieldType.Kind() == reflect.Interface {
		return nil
	}
	matches := true
	switch spec.Kind {
	case ArgAny, ArgSecret:
		return nil
	case ArgString, ArgCapabilityRef:
		matches = fieldType.Kind() == reflect.String
	case ArgCapabilityRefList:
		matches = fieldType.Kind() == reflect.Slice && fieldType.Elem().Kind() == reflect.String
	case ArgInt:
		//nolint:exhaustive // only integer kinds are accepted
		switch fieldType.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			matches = true
		default:
			matches = false
		}
	case ArgFloat:
		//nolint:exhaustive // only numeric kinds are accepted
		switch fieldType.Kind() {
		case reflect.Float32, reflect.Float64,
			reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			matches = true
		default:
			matches = false
		}
	case ArgBool:
		matches = fieldType.Kind() == reflect.Bool
	}
	if matches {
		return nil
	}
	return fmt.Errorf("bundle %q: argument %s.%s has kind %s, but request field %s has type %s",
		bundleID, capability, spec.Name, expectedArgKind(spec.Kind), spec.Name, fieldType)
}
