package pipeline

import (
	"reflect"
	"strings"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/secret"
	schemaext "github.com/nexssp/flow/extensions/schema"
	schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"
)

func pipelineAnalysisInput(contract *schemaBoundaryContract) compiler.TypeDescriptor {
	if contract == nil {
		return compiler.TypeDescriptor{}
	}
	if contract.array {
		var itemType reflect.Type
		if contract.schema != nil {
			itemType = schemaext.AnalysisType(*contract.schema, make(map[string]bool))
		} else {
			itemType = schemaext.NamedAnalysisType(contract.itemType)
		}
		return compiler.TypeDescriptor{Type: reflect.SliceOf(itemType)}
	}
	if contract.schema == nil {
		return pipelineSecretDescriptor(contract)
	}
	return compiler.TypeDescriptor{Type: schemaext.AnalysisType(*contract.schema, make(map[string]bool))}
}

func pipelineSecretDescriptor(contract *schemaBoundaryContract) compiler.TypeDescriptor {
	if contract == nil {
		return compiler.TypeDescriptor{}
	}
	var payloadType reflect.Type
	switch {
	case contract.array:
		var itemType reflect.Type
		if contract.schema != nil {
			itemType = schemaext.AnalysisType(*contract.schema, make(map[string]bool))
		} else {
			itemType = schemaext.NamedAnalysisType(contract.itemType)
		}
		payloadType = reflect.SliceOf(itemType)
	case contract.schema != nil:
		payloadType = schemaext.AnalysisType(*contract.schema, make(map[string]bool))
	case contract.itemType != "":
		payloadType = schemaext.NamedAnalysisType(contract.itemType)
	}
	if !secret.TypeContains(payloadType) {
		return compiler.TypeDescriptor{}
	}
	return compiler.TypeDescriptor{Type: payloadType, ContainsSecret: true}
}

func pipelineContractDescriptor(boundary *schemaBoundaryContract, strict, isRequest bool) compiler.TypeDescriptor {
	if boundary == nil {
		return compiler.TypeDescriptor{}
	}
	descriptor := pipelineAnalysisInput(boundary)
	descriptor.ContainsSecret = secret.TypeContains(descriptor.Type)
	descriptor.Object = objectContractFromBoundary(boundary, strict, isRequest, make(map[string]bool))
	return descriptor
}

// InputDescriptor computes the canonical static-analysis input
// descriptor for a pipeline's declared request schema selection. It uses the
// same schema resolution, reflected analysis type, secret tracking, and object
// contract construction as source pipeline materialization.
//
// namespace is the enclosing @include prefix (with its trailing dot) of an
// imported pipeline. When the selection names a schema local to that module,
// the qualified name is resolved from the top-level visible schema registry.
func InputDescriptor(
	schemaMap map[string]schemaext.Schema,
	pipelineName, namespace string,
	selection compiler.PipelineSchemaSelection,
) (compiler.TypeDescriptor, error) {
	return pipelineSelectionDescriptor(schemaMap, pipelineName, namespace, selection, true)
}

// OutputDescriptor computes the canonical static-analysis output descriptor
// for a pipeline's declared response schema selection.
func OutputDescriptor(
	schemaMap map[string]schemaext.Schema,
	pipelineName, namespace string,
	selection compiler.PipelineSchemaSelection,
) (compiler.TypeDescriptor, error) {
	return pipelineSelectionDescriptor(schemaMap, pipelineName, namespace, selection, false)
}

func pipelineSelectionDescriptor(
	schemaMap map[string]schemaext.Schema,
	pipelineName, namespace string,
	selection compiler.PipelineSchemaSelection,
	request bool,
) (compiler.TypeDescriptor, error) {
	if selection.Name == "" {
		return compiler.TypeDescriptor{}, nil
	}
	modifierName := "response-schema"
	if request {
		modifierName = "request-schema"
	}
	selected := schemaSelection{
		name:         selection.Name,
		strict:       selection.Strict,
		array:        selection.Array,
		modifierName: modifierName,
	}
	if namespace != "" && !schemaext.IsScalarTypeName(selected.name) {
		qualified := namespace + selected.name
		if _, exists := schemaMap[qualified]; exists {
			selected.name = qualified
		}
	}
	signature := pipelineSignature{output: &selected}
	if request {
		signature = pipelineSignature{input: &selected}
	}
	resolved, err := resolvePipelineSchemasWithMap(schemaMap, pipelineName, signature)
	if err != nil {
		return compiler.TypeDescriptor{}, err
	}
	if request {
		return pipelineContractDescriptor(resolved.requestSchema, resolved.requestSelection.strict, true), nil
	}
	return pipelineContractDescriptor(resolved.responseSchema, resolved.responseSelection.strict, false), nil
}

func objectContractFromBoundary(boundary *schemaBoundaryContract, strict, isRequest bool, visiting map[string]bool) *compiler.ObjectContract {
	if boundary == nil {
		return nil
	}
	if boundary.array {
		itemLabel := boundary.itemType
		var itemObject *compiler.ObjectContract
		var itemType reflect.Type
		if boundary.schema != nil {
			itemLabel = boundary.schema.Name
			itemType = schemaext.AnalysisType(*boundary.schema, make(map[string]bool))
			itemObject = objectContractFromSchema(*boundary.schema, strict, isRequest, visiting)
		} else {
			itemType = schemaext.NamedAnalysisType(boundary.itemType)
		}
		return &compiler.ObjectContract{
			SchemaName: "[]" + itemLabel,
			Strict:     strict,
			Array:      true,
			ItemType:   itemType,
			ItemLabel:  itemLabel,
			ItemObject: itemObject,
		}
	}
	if boundary.schema == nil {
		return nil
	}
	return objectContractFromSchema(*boundary.schema, strict, isRequest, visiting)
}

func objectContractFromSchema(schema schemaext.Schema, strict, isRequest bool, visiting map[string]bool) *compiler.ObjectContract {
	if visiting[schema.Name] {
		return nil
	}
	visiting[schema.Name] = true
	defer delete(visiting, schema.Name)

	contract := &compiler.ObjectContract{
		SchemaName:    schema.Name,
		Strict:        strict,
		Fields:        make(map[string]compiler.FieldContract, len(schema.Fields)),
		OrderedFields: make([]string, 0, len(schema.Fields)),
	}
	for i := range schema.Fields {
		field := &schema.Fields[i]
		if field.JSONName == "-" {
			continue
		}
		jsonName := field.JSONName
		if jsonName == "" && field.Name != "" {
			jsonName = strings.ToLower(field.Name[:1]) + field.Name[1:]
		}
		if jsonName == "" {
			continue
		}
		_, hasDefault := field.Tags["default"]
		hasDefault = hasDefault || field.HasTypedDefault
		required := field.Required || schemaruntime.HasTopLevelValidationTag(field.Tags["validate"], "required")
		if isRequest && hasDefault {
			required = false
		}
		fieldType := schemaext.FieldAnalysisType(*field, make(map[string]bool))
		typeLabel := field.Type
		if field.EnumType != "" {
			typeLabel = field.EnumType
		}
		explicitDynamic := field.Kind == schemaext.KindAny && !field.Slice && !field.Map
		if explicitDynamic {
			typeLabel = "dynamic JSON"
		}
		var nested *compiler.ObjectContract
		if field.NestedSchema != nil && !field.Map {
			nested = objectContractFromSchema(*field.NestedSchema, strict, isRequest, visiting)
		}
		contract.Fields[jsonName] = compiler.FieldContract{
			Name:            jsonName,
			Type:            fieldType,
			TypeLabel:       typeLabel,
			Required:        required,
			HasDefault:      hasDefault,
			ExplicitDynamic: explicitDynamic,
			Nested:          nested,
		}
		contract.OrderedFields = append(contract.OrderedFields, jsonName)
	}
	return contract
}
