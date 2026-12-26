package builder

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	flowschema "github.com/nexssp/flow/extensions/schema"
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
	for _, want := range []string{
		"runner.NewGeneratedBoundAction(\"Inputs.validate\"",
		"schemaruntime.NewValidateAction(schemaruntime.Schema{",
		"Name:\"Name\",JSONName:\"name\",Kind:schemaruntime.KindString,Slice:false,Nested:nil,Required:true",
		"Name:\"Timeout\",JSONName:\"timeout\",Kind:schemaruntime.KindDuration",
		"Default:time.Duration(1500000000)",
		"Default:uint8(5)",
		"Default:float32(1.5)",
		"Default:true",
		`Default:map[string]any{"enabled":true,}`,
	} {
		if !strings.Contains(program.graphSource, want) {
			t.Errorf("generated schema graph lacks %q:\n%s", want, program.graphSource)
		}
	}
	if !program.needsTime {
		t.Fatal("generated duration schema default does not request the time import")
	}

	generated := generatedProgramSource(program, strings.Repeat("a", 64))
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
	for _, want := range []string{
		"Name:\"Lines\",JSONName:\"lines\",Kind:schemaruntime.KindObject,Slice:true,Nested:&schemaruntime.Schema{Name:\"InvoiceLine\"",
		"Name:\"Product\",JSONName:\"product\",Kind:schemaruntime.KindObject,Slice:false,Nested:&schemaruntime.Schema{Name:\"Product\"",
		"Name:\"Name\",JSONName:\"name\",Kind:schemaruntime.KindString,Slice:false,Nested:nil",
	} {
		if !strings.Contains(program.graphSource, want) {
			t.Errorf("generated schema graph lacks %q:\n%s", want, program.graphSource)
		}
	}
	generated := generatedProgramSource(program, strings.Repeat("b", 64))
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
	if !strings.Contains(program.graphSource, "Name:\"Labels\",JSONName:\"labels\",Kind:schemaruntime.KindString,Slice:true,Nested:nil") {
		t.Fatalf("generated schema descriptor omitted typed []string metadata:\n%s", program.graphSource)
	}
	generated := generatedProgramSource(program, strings.Repeat("c", 64))
	if _, err := parser.ParseFile(token.NewFileSet(), "string_slice_generated.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("generated string-slice schema Go is not syntactically valid: %v\n%s", err, generated)
	}
}

func TestRuntimeSchemaForGeneratedRejectsUnsupportedNestedSchemaShapes(t *testing.T) {
	position := compiler.Position{File: "unsupported.nflow", Line: 4, Col: 3}
	tests := []struct {
		name   string
		field  flowschema.Field
		needle string
	}{
		{
			name: "map",
			field: flowschema.Field{
				Name: "Attributes", JSONName: "attributes", Type: "map[string]string", Kind: flowschema.KindString,
				Map: true, Position: position,
			},
			needle: "maps",
		},
		{
			name: "pointer element slice",
			field: flowschema.Field{
				Name: "Lines", JSONName: "lines", Type: "[]*InvoiceLine", ElemType: "*InvoiceLine", Kind: flowschema.KindStruct,
				Slice: true, Position: position,
				NestedSchema: &flowschema.Schema{Name: "InvoiceLine"},
			},
			needle: "pointer-element slices",
		},
		{
			name: "enum",
			field: flowschema.Field{
				Name: "Status", JSONName: "status", Type: "Status", Kind: flowschema.KindStruct,
				EnumType: "Status", Position: position,
			},
			needle: "enums",
		},
		{
			name: "cross-module nested schema",
			field: flowschema.Field{
				Name: "Line", JSONName: "line", Type: "billing.InvoiceLine", Kind: flowschema.KindStruct,
				Position: position, NestedSchema: &flowschema.Schema{Name: "billing.InvoiceLine"},
			},
			needle: "cross-module nested schema references",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := flowschema.RuntimeSchemaForGenerated(flowschema.Schema{Name: "Invoice", Fields: []flowschema.Field{test.field}})
			if err == nil || !strings.Contains(err.Error(), test.needle) {
				t.Fatalf("RuntimeSchemaForGenerated error = %v, want diagnostic containing %q", err, test.needle)
			}
			got, ok := compiler.PositionOf(err)
			if !ok || got != position {
				t.Fatalf("unsupported shape position = %#v, found=%t; want %#v", got, ok, position)
			}
		})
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
