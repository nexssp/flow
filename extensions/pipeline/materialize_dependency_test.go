package pipeline

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xtest/ktest"

	compiler "github.com/nexssp/flow/compiler"
	schemaext "github.com/nexssp/flow/extensions/schema"
)

func TestMaterializePipelinesResolvesForwardLocalReferences(t *testing.T) {
	resolver, err := compiler.NewDynamicResolver()
	ktest.RequireNoError(t, err)

	var compileOrder []string
	req := compiler.MaterializeReq{
		Meta:     map[string]any{},
		Resolver: resolver,
		Compile: func(name, _ string, _ ...string) (action.AnyAction, error) {
			compileOrder = append(compileOrder, name)
			if name == "pipeline.local_chain" {
				if _, ok := resolver.Action("pipeline.local_support"); !ok {
					return nil, compiler.NewUnresolvedCapabilityError(
						"pipeline.local_support",
						xerr.Validation(`distribute.map.action: unresolved action`),
					)
				}
			}
			return action.New("pipeline.test_body", func(_ context.Context, input any) (any, error) {
				return input, nil
			}).Build(), nil
		},
	}

	// This order intentionally puts the caller before its local dependency,
	// matching a valid map iteration order that previously failed to compile.
	err = materializePipelines(req, []pipelineDefinition{
		{name: "local_chain", source: "pipeline.local_support"},
		{name: "local_support", source: "runtime.noop"},
	})
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, compileOrder, []string{
		"pipeline.local_chain",
		"pipeline.local_support",
		"pipeline.local_chain",
	})
	for _, name := range []string{"pipeline.local_chain", "pipeline.local_support"} {
		if _, ok := resolver.Action(name); !ok {
			t.Errorf("materialized action %q is not registered", name)
		}
	}
}

func TestIsPendingPipelineDependencyUsesStructuredCapabilityName(t *testing.T) {
	pending := map[string]struct{}{"pipeline.local_support": {}}
	err := fmt.Errorf("compile pipeline: %w", compiler.NewUnresolvedCapabilityError(
		"pipeline.local_support",
		xerr.Validation("diagnostic wording is independent of the dependency name"),
	))
	if !isPendingPipelineDependency(err, pending) {
		t.Fatal("structured unresolved capability was not recognized as pending")
	}
	if isPendingPipelineDependency(compiler.NewUnresolvedCapabilityError(
		"pipeline.other",
		xerr.Validation(`unknown capability "pipeline.local_support"`),
	), pending) {
		t.Fatal("pending dependency was inferred from diagnostic text instead of its structured name")
	}
	if isPendingPipelineDependency(xerr.Validation(`unknown capability "pipeline.local_support"`), pending) {
		t.Fatal("unstructured validation text was treated as a pending dependency")
	}
}

func TestMaterializeAcceptsBindingsOnlyCompiler(t *testing.T) {
	resolver, err := compiler.NewDynamicResolver()
	ktest.RequireNoError(t, err)
	called := false
	err = materialize(compiler.MaterializeReq{
		Meta:     map[string]any{"pipelines": map[string]string{"only_bindings": `"ok"`}},
		Resolver: resolver,
		CompileWithAnalysisBindings: func(name, _ string, _ []compiler.ModifierValue, _ compiler.TypeDescriptor, _ map[string]compiler.TypeDescriptor) (action.AnyAction, error) {
			called = true
			return action.New(name, func(_ context.Context, input any) (any, error) { return input, nil }).Build(), nil
		},
	})
	ktest.RequireNoError(t, err)
	if !called {
		t.Fatal("bindings-only compiler callback was not invoked")
	}
}

func TestResponseSchemaRejectsNestedDefaultsAndSecrets(t *testing.T) {
	selection := schemaSelection{name: "Response", modifierName: "response-schema"}
	nested := schemaext.Schema{Name: "Nested", Fields: []schemaext.Field{{JSONName: "role", Tags: map[string]string{"default": "guest"}}}}
	outer := schemaext.Schema{Name: "Response", Fields: []schemaext.Field{{JSONName: "items", Slice: true, NestedSchema: &nested}}}
	if err := rejectResponseSchemaDefaults("test", outer, selection); err == nil || !strings.Contains(err.Error(), "response schemas must not declare defaults") {
		t.Fatalf("nested default error = %v, want response-default rejection", err)
	}
	nested = schemaext.Schema{Name: "Nested", Fields: []schemaext.Field{{JSONName: "token", Kind: schemaext.KindSecret, Type: "secret"}}}
	outer.Fields[0].NestedSchema = &nested
	if err := rejectResponseSchemaDefaults("test", outer, selection); err == nil || !strings.Contains(err.Error(), "must not declare secret fields") {
		t.Fatalf("nested secret error = %v, want compile-time response-secret rejection", err)
	}
}

func TestMaterializeMarksDottedPipelineDeclaration(t *testing.T) {
	resolver, err := compiler.NewDynamicResolver()
	ktest.RequireNoError(t, err)
	err = materialize(compiler.MaterializeReq{
		Meta:     map[string]any{"pipelines": map[string]string{"jobs.process": `"ok"`}},
		Resolver: resolver,
		Compile: func(name, _ string, _ ...string) (action.AnyAction, error) {
			return action.New(name, func(_ context.Context, input any) (any, error) { return input, nil }).Build(), nil
		},
	})
	ktest.RequireNoError(t, err)

	materialized, ok := resolver.Action("jobs.process")
	if !ok {
		t.Fatal("dotted pipeline declaration was not mounted")
	}
	if slices.Contains(materialized.Describe().Tags, namedPipelineDeclarationTag) {
		return
	}
	t.Fatal("dotted pipeline declaration lost its metadata tag")
}
