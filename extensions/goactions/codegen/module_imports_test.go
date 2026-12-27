package codegen

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/goactions/internal/model"
	"github.com/nexssp/flow/extensions/schema"
)

func TestModuleImportsForActionRespectsIdentifierBindings(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want int
	}{
		{
			name: "parameter shadows include namespace",
			body: "func Echo(memory struct{ Value string }) { _ = memory.Value }",
		},
		{
			name: "local shadows include namespace",
			body: "func Echo() { memory := struct{ Value string }{}; _ = memory.Value }",
		},
		{
			name: "package qualifier remains an import",
			body: "func Echo(input memory.Request) {}",
			want: 1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "action.go", "package goactions\n"+test.body, parser.AllErrors)
			if err != nil {
				t.Fatal(err)
			}
			function, ok := file.Decls[0].(*ast.FuncDecl)
			if !ok {
				t.Fatalf("declaration = %T, want function", file.Decls[0])
			}
			action := ActionPlan{
				Source:   model.ActionSource{Name: "echo", Function: "Echo", Position: compiler.Position{File: "root.nflow", Line: 1}},
				function: function,
			}
			imports, err := moduleImportsForAction(action, map[string]string{"memory": "nflow-harness/modules/include_memory"})
			if err != nil {
				t.Fatal(err)
			}
			if len(imports) != test.want {
				t.Fatalf("module imports = %#v, want %d imports", imports, test.want)
			}
		})
	}
}

func TestValidateModuleImportSchemaCollisionIsDisambiguated(t *testing.T) {
	schemas := []schema.Schema{
		{Name: "memory", Fields: []schema.Field{{Name: "Label", Kind: schema.KindString}}},
		{Name: "memory.ScoreInput", Fields: []schema.Field{{Name: "Text", Kind: schema.KindString}}},
		{Name: "Request", Fields: []schema.Field{
			{Name: "Remote", Type: "memory.ScoreInput", Kind: schema.KindStruct},
			{Name: "Local", Type: "memory", Kind: schema.KindStruct},
		}},
	}
	localSchemas := map[string]struct{}{"memory": {}, "Request": {}}
	modulePackages := map[string]string{"memory": "nflow-harness/modules/include_memory"}
	if err := validateModuleImportSchemaCollisions(
		schemas,
		localSchemas,
		modulePackages,
	); err != nil {
		t.Fatalf("validateModuleImportSchemaCollisions: %v", err)
	}
	source, err := generateSchemasForModuleWithImports(schemas, map[string]schema.Schema{"memory": schemas[0], "memory.ScoreInput": schemas[1], "Request": schemas[2]}, localSchemas, modulePackages)
	if err != nil {
		t.Fatalf("generateSchemasForModuleWithImports: %v", err)
	}
	for _, want := range []string{
		"type memory__flow struct",
		`memory "nflow-harness/modules/include_memory"`,
		"Remote memory.ScoreInput",
		"Local  memory__flow",
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("generated schema source lacks %q:\n%s", want, source)
		}
	}
}
