package funcs

import (
	"testing"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/projection"
	schemaext "github.com/nexssp/flow/extensions/schema"
)

func BenchmarkFuncSchemaParam(b *testing.B) {
	plan := schemaext.Schema{Name: "Plan", Fields: []schemaext.Field{
		{Name: "Query", JSONName: "query", Type: "string", Kind: schemaext.KindString, Required: true},
		{Name: "Year", JSONName: "year", Type: "int", Kind: schemaext.KindInt, Pointer: true},
	}}
	baseDefinition := projection.FunctionDefinition{
		Name: "ir.repeated",
		Body: "any(history, #.query == p.query && #.year == p.year)",
	}
	for _, tc := range []struct {
		name      string
		parameter string
		history   string
	}{
		{name: "map", parameter: "map[string]any", history: "[]any"},
		{name: "schema", parameter: "Plan", history: "[]Plan"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			definition := baseDefinition
			definition.Parameters = []projection.FunctionParameter{
				{Name: "p", Type: tc.parameter},
				{Name: "history", Type: tc.history},
			}
			set := functionSetFromMeta(map[string]any{
				"schemas":           []schemaext.Schema{plan},
				functionMetadataKey: []FunctionDeclaration{{Name: definition.Name, Parameters: definition.Parameters, Result: "bool", Body: definition.Body}},
			})
			program, err := set.Compile(
				`ir.repeated({ query: "x", year: 2024 }, [{ query: "x", year: 2024 }])`,
				compiler.Position{File: "benchmark.nflow", Line: 1},
			)
			if err != nil {
				b.Fatalf("compile: %v", err)
			}
			if _, err := program.Evaluate(b.Context(), map[string]any{}); err != nil {
				b.Fatalf("warmup: %v", err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, err := program.Evaluate(b.Context(), map[string]any{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
