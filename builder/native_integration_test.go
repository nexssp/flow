package builder_test

import (
	"context"
	"testing"

	"github.com/nexssp/flow/builder"
	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/native"
)

func init() {
	builder.SetNativeIntegration(builder.NativeIntegration{
		Directives: native.Directives,
		PlanBuild:  native.PlanBuild,
	})
}

func TestPlanNativeBundlesMatchesNativePlanBuild(t *testing.T) {
	const source = "{} -> runtime.noop\n"
	clean, meta, err := compiler.Preprocess(context.Background(), native.Directives(), source, "test.nflow")
	if err != nil {
		t.Fatalf("preprocess: %v", err)
	}
	sources := []compiler.BuildSource{{File: "test.nflow", Raw: source, Clean: clean, Metadata: meta}}

	got := native.Bundles()
	descriptors := native.SelftestBundlesFrom(got)
	plan, err := native.PlanBuild(sources, nil, false)
	if err != nil {
		t.Fatalf("native.PlanBuild: %v", err)
	}
	localPlan, err := builder.PlanNativeBundles(got, descriptors, sources, nil, false)
	if err != nil {
		t.Fatalf("builder.PlanNativeBundles: %v", err)
	}
	if len(plan) != len(localPlan) {
		t.Fatalf("plan length mismatch: native=%d builder=%d", len(plan), len(localPlan))
	}
	for i := range plan {
		if plan[i].ID != localPlan[i].ID || plan[i].ImportPath != localPlan[i].ImportPath {
			t.Fatalf("plan[%d] mismatch: native=%+v builder=%+v", i, plan[i], localPlan[i])
		}
	}
}
