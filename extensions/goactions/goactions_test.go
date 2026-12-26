package goactions_test

import (
	"context"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	goactions "github.com/nexssp/flow/extensions/goactions"
	schemaext "github.com/nexssp/flow/extensions/schema"
)

func TestMaterializeMountsPlaceholderAndTypedSchemaContract(t *testing.T) {
	meta := make(map[string]any)
	_, err := schemaext.Directive.Handler(context.Background(), compiler.DirectiveReq{
		Lines: []string{
			"@schema User {",
			`Name string ` + "`json:\"name\"`",
			`Age int ` + "`json:\"age\" default:\"21\"`",
			"}",
		},
		Out: meta, File: "actions.nflow",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = goactions.Directive.Handler(context.Background(), compiler.DirectiveReq{
		Lines: []string{
			"@go action normalizeUser",
			`import "context"`,
			"func NormalizeUser(ctx context.Context, input User) (User, error) { return input, nil }",
			"@end",
		},
		Out: meta, File: "actions.nflow",
	})
	if err != nil {
		t.Fatal(err)
	}

	resolver, err := compiler.NewDynamicResolver()
	if err != nil {
		t.Fatal(err)
	}
	bundle := goactions.Bundle(nil)
	if bundle.Materialize == nil {
		t.Fatal("Go-action bundle has no materializer")
	}
	if err := bundle.Materialize(compiler.MaterializeReq{
		Ctx: t.Context(), Meta: meta, Resolver: resolver,
	}); err != nil {
		t.Fatalf("materialize Go action: %v", err)
	}

	placeholder, ok := resolver.Action("go.normalizeUser")
	if !ok {
		t.Fatal("materializer did not mount go.normalizeUser placeholder")
	}
	_, err = action.InvokeAny(t.Context(), placeholder, map[string]any{"name": "Ada"})
	if xerr.KindFrom(err) != xerr.KindUnavailable || !strings.Contains(err.Error(), "runs only in an executable built with nflow build") {
		t.Fatalf("placeholder error = %v, want unavailable build-only error", err)
	}
	contract, ok := resolver.Contract("go.normalizeUser")
	if !ok || contract.Input.Object == nil || contract.Output.Object == nil {
		t.Fatalf("typed action contract = %#v, found %t", contract, ok)
	}
	if contract.Input.Object.SchemaName != "User" || contract.Output.Object.SchemaName != "User" {
		t.Fatalf("action contract schemas = input %q / output %q, want User / User", contract.Input.Object.SchemaName, contract.Output.Object.SchemaName)
	}
	if !contract.Input.Object.Fields["age"].HasDefault {
		t.Fatalf("input contract does not carry the schema default: %#v", contract.Input.Object.Fields["age"])
	}
}

func TestMaterializeRegistersIncludedGeneratedActionContractByQualifiedName(t *testing.T) {
	meta := make(map[string]any)
	_, err := schemaext.Directive.Handler(context.Background(), compiler.DirectiveReq{
		Lines: []string{
			"@schema User {",
			`Name string ` + "`json:\"name\"`",
			"}",
		},
		Out: meta, File: "included-actions.nflow",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = goactions.Directive.Handler(context.Background(), compiler.DirectiveReq{
		Lines: []string{
			"@go action normalizeUser",
			`import "context"`,
			"func NormalizeUser(ctx context.Context, input User) (User, error) { return input, nil }",
			"@end",
		},
		Out: meta, File: "included-actions.nflow",
	})
	if err != nil {
		t.Fatal(err)
	}

	resolver, err := compiler.NewDynamicResolver()
	if err != nil {
		t.Fatal(err)
	}
	generatedAction := action.New("memory.go.normalizeUser", func(context.Context, any) (any, error) {
		return nil, nil
	}).Build()
	if err := resolver.Mount(action.Library{Name: "memory.go", Actions: []action.AnyAction{generatedAction}}); err != nil {
		t.Fatalf("mount generated included action: %v", err)
	}
	if err := goactions.Bundle(nil).Materialize(compiler.MaterializeReq{
		Ctx: compiler.WithSourceNamespace(t.Context(), "memory"), Meta: meta, Resolver: resolver,
	}); err != nil {
		t.Fatalf("materialize included Go action: %v", err)
	}

	contract, ok := resolver.Contract("memory.go.normalizeUser")
	if !ok || contract.Input.Object == nil || contract.Output.Object == nil {
		t.Fatalf("namespaced typed action contract = %#v, found %t", contract, ok)
	}
	if contract.Input.Object.SchemaName != "User" || contract.Output.Object.SchemaName != "User" {
		t.Fatalf("namespaced contract schemas = input %q / output %q, want User / User", contract.Input.Object.SchemaName, contract.Output.Object.SchemaName)
	}
	if _, ok := resolver.Contract("go.normalizeUser"); ok {
		t.Fatal("included contract was also registered under the root action name")
	}
}

func TestLargeGoActionEmitsExtractionWarning(t *testing.T) {
	lines := []string{
		"@go action largeHandler",
		`import "context"`,
		"func LargeHandler(ctx context.Context, input Input) (Output, error) {",
	}
	for range 100 {
		lines = append(lines, "\t// implementation detail")
	}
	lines = append(lines, "}", "@end")

	var warnings []compiler.CompileWarning
	ctx := compiler.WithCompileWarningObserver(t.Context(), func(warning compiler.CompileWarning) {
		warnings = append(warnings, warning)
	})
	_, err := goactions.Directive.Handler(ctx, compiler.DirectiveReq{
		Lines: lines, Out: make(map[string]any), File: "large.nflow",
	})
	if err != nil {
		t.Fatalf("capture large Go action: %v", err)
	}
	if len(warnings) != 1 {
		t.Fatalf("large Go-action warnings = %#v, want one advisory", warnings)
	}
	warning := warnings[0]
	if warning.Kind != "go-action-size" || warning.Position.File != "large.nflow" || warning.Position.Line != 1 {
		t.Fatalf("large Go-action warning = %#v, want a source-positioned size warning", warning)
	}
	for _, expected := range []string{"103 body lines", "consider extracting", "orchestration"} {
		if !strings.Contains(warning.Message, expected) {
			t.Errorf("large Go-action warning %q does not contain %q", warning.Message, expected)
		}
	}
}
