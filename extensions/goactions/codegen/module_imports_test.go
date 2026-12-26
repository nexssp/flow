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

func TestValidateModuleImportSchemaCollisionHasSourcePosition(t *testing.T) {
	position := compiler.Position{File: "root.nflow", Line: 3, Col: 3}
	schemas := []schema.Schema{
		{Name: "memory", Fields: []schema.Field{{Name: "Label", Kind: schema.KindString, Position: position}}},
		{Name: "Request", Fields: []schema.Field{{Name: "Remote", Type: "memory.ScoreInput", Kind: schema.KindStruct, Position: compiler.Position{File: "root.nflow", Line: 7, Col: 3}}}},
	}
	err := validateModuleImportSchemaCollisions(
		schemas,
		map[string]struct{}{"memory": {}, "Request": {}},
		map[string]string{"memory": "nflow-harness/modules/include_memory"},
	)
	if err == nil {
		t.Fatal("validateModuleImportSchemaCollisions succeeded; want include/schema alias diagnostic")
	}
	if !strings.Contains(err.Error(), `include import alias "memory" conflicts with local @schema type "memory"`) {
		t.Fatalf("collision error = %v, want actionable alias diagnostic", err)
	}
	if got, ok := compiler.PositionOf(err); !ok || got != position {
		t.Fatalf("collision position = %#v (found %t), want %#v", got, ok, position)
	}
}
