package runtime

import (
	"context"
	"fmt"
	"reflect"
	"sort"

	"github.com/nexssp/kernel/xerr"
)

// BoundaryOptions describes one pipeline request or response schema boundary.
type BoundaryOptions struct {
	Schema   *Schema
	Array    bool
	Strict   bool
	ItemType string
}

// ValidateRequestBoundary normalizes a request, applies defaults, validates it
// against the schema, and rejects unknown fields when strict. It is shared by
// source-materialized and precompiled pipelines.
func ValidateRequestBoundary(ctx context.Context, options BoundaryOptions, payload any) (any, error) {
	if options.Array {
		items, err := NormalizeArray(payload)
		if err != nil {
			return nil, err
		}
		if options.Schema == nil {
			for index, item := range items {
				if err := ValidateScalarValue(options.ItemType, item); err != nil {
					return nil, fmt.Errorf("request array item [%d]: %w", index, err)
				}
			}
			return payload, nil
		}
		effective := make([]any, len(items))
		for index, item := range items {
			values, err := ApplyDefaultsAndValidate(ctx, *options.Schema, item)
			if err != nil {
				return nil, fmt.Errorf("request array item [%d]: %w", index, err)
			}
			if options.Strict {
				if err := RejectUnknownFields(*options.Schema, values); err != nil {
					return nil, fmt.Errorf("request array item [%d]: %w", index, err)
				}
			}
			effective[index] = values
		}
		return effective, nil
	}
	if options.Schema == nil {
		return payload, nil
	}
	effective := payload
	if generatedPipelineIsStruct(payload) {
		normalized, err := NormalizeObject(payload)
		if err != nil {
			return nil, err
		}
		effective = normalized
	}
	effective, err := ApplyDefaultsAndValidate(ctx, *options.Schema, effective)
	if err != nil {
		return nil, err
	}
	if options.Strict {
		if err := RejectUnknownFields(*options.Schema, effective); err != nil {
			return nil, err
		}
	}
	return effective, nil
}

// ValidateResponseBoundary normalizes a response and validates it without
// applying defaults. Strict mode rejects unknown fields.
func ValidateResponseBoundary(ctx context.Context, options BoundaryOptions, result any) error {
	if options.Array {
		items, err := NormalizeArray(result)
		if err != nil {
			return err
		}
		for index, item := range items {
			var itemErr error
			if options.Schema != nil {
				itemErr = ValidateWithoutDefaults(ctx, *options.Schema, item)
				if itemErr == nil && options.Strict {
					itemErr = RejectUnknownFields(*options.Schema, item)
				}
			} else {
				itemErr = ValidateScalarValue(options.ItemType, item)
			}
			if itemErr != nil {
				return fmt.Errorf("response array item [%d]: %w", index, itemErr)
			}
		}
		return nil
	}
	if options.Schema == nil {
		return nil
	}
	normalized, err := NormalizeObject(result)
	if err != nil {
		return err
	}
	if err := ValidateWithoutDefaults(ctx, *options.Schema, normalized); err != nil {
		return err
	}
	if options.Strict {
		return RejectUnknownFields(*options.Schema, normalized)
	}
	return nil
}

func generatedPipelineIsStruct(value any) bool {
	reflected := reflect.ValueOf(value)
	for reflected.IsValid() && reflected.Kind() == reflect.Pointer && !reflected.IsNil() {
		reflected = reflected.Elem()
	}
	return reflected.IsValid() && reflected.Kind() == reflect.Struct
}

// RejectUnknownFields reports sorted unknown keys in an object payload.
func RejectUnknownFields(schema Schema, payload any) error {
	values, ok := payload.(map[string]any)
	if !ok {
		return nil
	}
	known := make(map[string]struct{}, len(schema.Fields))
	for index := range schema.Fields {
		known[schema.Fields[index].JSONName] = struct{}{}
	}
	var unknown []string
	for name := range values {
		if _, exists := known[name]; !exists {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	return xerr.Validation(fmt.Sprintf("schema %s failed: unknown fields %q", schema.Name, unknown))
}
