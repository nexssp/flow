package pipeline

import (
	"context"
	"fmt"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xtest/ktest"

	compiler "github.com/nexssp/flow/compiler"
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
