package builder

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	flowschema "github.com/nexssp/flow/extensions/schema"
	schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"
)

func TestGenerateKernelProgramEmitsStaticSchemaValidator(t *testing.T) {
	source := "@require schema\n@schema Inputs {\n" +
		"  Name! string `json:\"name\" default:\"guest\" validate:\"min=2\"`\n" +
		"  Count uint8 `json:\"count\" default:\"5\" validate:\"gte=0\"`\n" +
		"  Timeout duration `json:\"timeout\" default:\"1500ms\"`\n" +
		"  Ratio float32 `json:\"ratio\" default:\"1.5\"`\n" +
		"  Enabled bool `json:\"enabled\" default:\"true\"`\n" +
		"  Data any `json:\"data\" default:\"{\\\"enabled\\\":true}\"`\n" +
		"}\nInputs.validate"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "schema-codegen.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if !program.needsSchemaRuntime {
		t.Fatal("generated program does not request the parser-free schema runtime")
	}
	generated := generatedProgramSource(program, strings.Repeat("a", 64))
	for _, want := range []string{
		"runner.NewGeneratedBoundAction(\"Inputs.validate\"",
		`schemaruntime.NewValidateAction(generatedSchemaRegistry()["Inputs"])`,
		"var generatedSchemaRegistryData = map[string]schemaruntime.Schema{",
		"Name:\"Name\",JSONName:\"name\",Kind:schemaruntime.KindString,Slice:false,Nested:nil,Required:true",
		"Name:\"Timeout\",JSONName:\"timeout\",Kind:schemaruntime.KindDuration",
		"Default:time.Duration(1500000000)",
		"Default:uint8(5)",
		"Default:float32(1.5)",
		"Default:true",
		`Default:map[string]any{"enabled":true,}`,
	} {
		if !strings.Contains(generated, want) {
			t.Errorf("generated schema graph lacks %q:\n%s", want, program.graphSource)
		}
	}
	if !program.needsTime {
		t.Fatal("generated duration schema default does not request the time import")
	}

	if _, err := parser.ParseFile(token.NewFileSet(), "program_generated.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("generated schema Go is not syntactically valid: %v\n%s", err, generated)
	}
	if !strings.Contains(generated, `schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"`) {
		t.Fatalf("generated Go omits the parser-free schema runtime import:\n%s", generated)
	}
	if !strings.Contains(generated, `"time"`) {
		t.Fatalf("generated duration schema default omits its time import:\n%s", generated)
	}
	if strings.Contains(generated, "extensions/schema.Bundle") || strings.Contains(generated, "compiler.Bundle") {
		t.Fatalf("generated Go retained compile-time schema bundle registration:\n%s", generated)
	}
	if strings.Contains(generated, "math.") && !strings.Contains(generated, "\"math\"") {
		t.Fatalf("generated non-finite default expression is missing its math import:\n%s", generated)
	}
}

func TestGenerateKernelProgramEmitsNestedSliceSchemaDescriptors(t *testing.T) {
	const source = "@schema Product {\n" +
		"  Name! string `json:\"name\" default:\"standard\" validate:\"required\"`\n" +
		"}\n" +
		"@schema InvoiceLine {\n" +
		"  SKU! string `json:\"sku\" validate:\"required\"`\n" +
		"  Product! Product `json:\"product\"`\n" +
		"}\n" +
		"@schema Invoice {\n" +
		"  Lines! []InvoiceLine `json:\"lines\" validate:\"min=1,dive,required\"`\n" +
		"}\nInvoice.validate"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "invoice-codegen.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	generated := generatedProgramSource(program, strings.Repeat("b", 64))
	for _, want := range []string{
		"Name:\"Lines\",JSONName:\"lines\",Kind:schemaruntime.KindObject,Slice:true,Nested:&schemaruntime.Schema{Name:\"InvoiceLine\"",
		"Name:\"Product\",JSONName:\"product\",Kind:schemaruntime.KindObject,Slice:false,Nested:&schemaruntime.Schema{Name:\"Product\"",
		"Name:\"Name\",JSONName:\"name\",Kind:schemaruntime.KindString,Slice:false,Nested:nil",
	} {
		if !strings.Contains(generated, want) {
			t.Errorf("generated schema graph lacks %q:\n%s", want, program.graphSource)
		}
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "invoice_generated.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("generated nested schema Go is not syntactically valid: %v\n%s", err, generated)
	}
}

func TestGenerateKernelProgramLowersKnownSchemaActionWithoutRequirement(t *testing.T) {
	const source = "@schema Inputs {\n  Count int `json:\"count\" default:\"5\"`\n}\nInputs.validate"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "schema-codegen.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if !program.needsSchemaRuntime || !strings.Contains(program.graphSource, `runner.NewGeneratedBoundAction("Inputs.validate"`) {
		t.Fatalf("known schema validation action was not lowered without @require schema:\n%s", program.graphSource)
	}
}

func TestRuntimeSchemaForGeneratedReportsInvalidDefaultAtFieldPosition(t *testing.T) {
	wantPosition := compiler.Position{File: "schema-default.nflow", Line: 3, Col: 3}
	_, err := flowschema.RuntimeSchemaForGenerated(flowschema.Schema{
		Name: "Inputs",
		Fields: []flowschema.Field{{
			Name: "Count", JSONName: "count", Type: "int", Kind: flowschema.KindInt,
			Tags: map[string]string{"default": "not-an-int"}, Position: wantPosition,
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "cannot lower @schema default for field") {
		t.Fatalf("RuntimeSchemaForGenerated error = %v, want invalid-default diagnostic", err)
	}
	position, ok := compiler.PositionOf(err)
	if !ok || position != wantPosition {
		t.Fatalf("invalid default position = %#v, found=%t; want %#v", position, ok, wantPosition)
	}
}

func TestGenerateKernelProgramEmitsStringSliceSchemaAtFieldPosition(t *testing.T) {
	source := "@require schema\n@schema Inputs {\n  Labels []string `json:\"labels\" validate:\"dive,required\"`\n}\nInputs.validate"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "schema-codegen.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	generated := generatedProgramSource(program, strings.Repeat("c", 64))
	if !strings.Contains(generated, "Name:\"Labels\",JSONName:\"labels\",Kind:schemaruntime.KindString,Slice:true,Nested:nil") {
		t.Fatalf("generated schema descriptor omitted typed []string metadata:\n%s", program.graphSource)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "string_slice_generated.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("generated string-slice schema Go is not syntactically valid: %v\n%s", err, generated)
	}
}

func TestRuntimeSchemaForGeneratedSupportsExtendedSchemaShapes(t *testing.T) {
	descriptor, err := flowschema.RuntimeSchemaForGenerated(flowschema.Schema{
		Name: "Invoice",
		Fields: []flowschema.Field{
			{
				Name: "Attributes", JSONName: "attributes", Type: "map[string]any", Kind: flowschema.KindAny,
				Map: true, Tags: map[string]string{"default": `{"mode":"fast"}`},
			},
			{
				Name: "Lines", JSONName: "lines", Type: "[]*InvoiceLine", ElemType: "*InvoiceLine", Kind: flowschema.KindStruct,
				Slice: true, NestedSchema: &flowschema.Schema{Name: "InvoiceLine"},
			},
			{
				Name: "Optional", JSONName: "optional", Type: "*string", Kind: flowschema.KindString, Pointer: true,
			},
			{
				Name: "Status", JSONName: "status", Type: "Status", Kind: flowschema.KindString,
				EnumType: "Status", EnumValues: []string{"ready", "done"},
			},
			{
				Name: "Token", JSONName: "token", Type: "secret", Kind: flowschema.KindSecret,
			},
			{
				Name: "Line", JSONName: "line", Type: "billing.InvoiceLine", Kind: flowschema.KindStruct,
				NestedSchema: &flowschema.Schema{Name: "billing.InvoiceLine"},
			},
		},
	})
	if err != nil {
		t.Fatalf("RuntimeSchemaForGenerated: %v", err)
	}
	fields := descriptor.Fields
	if !fields[0].Map || fields[0].Default == nil {
		t.Fatalf("map field descriptor = %#v, want Map with parsed default", fields[0])
	}
	if !fields[1].Slice || fields[1].Nested == nil || fields[1].Nested.Name != "InvoiceLine" {
		t.Fatalf("nested slice field descriptor = %#v", fields[1])
	}
	if !fields[2].Pointer {
		t.Fatalf("pointer field descriptor = %#v, want Pointer", fields[2])
	}
	if len(fields[3].EnumValues) != 2 || fields[3].EnumValues[1] != "done" {
		t.Fatalf("enum field descriptor = %#v", fields[3])
	}
	if fields[4].Kind != schemaruntime.KindSecret {
		t.Fatalf("secret field descriptor = %#v, want KindSecret", fields[4])
	}
	if fields[5].Nested == nil || fields[5].Nested.Name != "billing.InvoiceLine" {
		t.Fatalf("cross-module nested field descriptor = %#v", fields[5])
	}
}

func TestGenerateKernelProgramRejectsSchemaValidationArgumentsAtActionPosition(t *testing.T) {
	const source = "@require schema\n@schema Inputs {\n  Count int `json:\"count\"`\n}\nInputs.validate"
	for _, test := range []struct {
		name   string
		mutate func(*compiler.Atom)
	}{
		{
			name: "native typed parameter",
			mutate: func(atom *compiler.Atom) {
				atom.ParamValues = map[string]any{"count": int(7)}
			},
		},
		{
			name: "direct input override",
			mutate: func(atom *compiler.Atom) {
				atom.DirectInput = &compiler.Value{Kind: compiler.ValueNull}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			compiled := compileCodegenSource(t, source)
			atom, ok := compiled.AST.(*compiler.Atom)
			if !ok {
				t.Fatalf("compiled schema action AST = %T, want *compiler.Atom", compiled.AST)
			}
			test.mutate(atom)
			_, err := generateKernelProgram(source, compiled, "schema-codegen.nflow")
			if err == nil || !strings.Contains(err.Error(), "does not support direct input or arguments") {
				t.Fatalf("generateKernelProgram error = %v, want schema argument rejection", err)
			}
			position, ok := compiler.PositionOf(err)
			want := compiler.Position{File: "codegen.nflow", Line: 5, Col: 1}
			if !ok || position != want {
				t.Fatalf("schema action diagnostic position = %#v, found=%t; want %#v", position, ok, want)
			}
		})
	}
}
