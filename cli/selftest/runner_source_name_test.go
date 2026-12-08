package selftest

import (
	"testing"

	"github.com/nexssp/flow/compiler"
	includeext "github.com/nexssp/flow/extensions/include"
	runtimeext "github.com/nexssp/flow/extensions/runtime"
	flowrunner "github.com/nexssp/flow/runner"
)

func TestRunFeatureWithCompanionFilesUsesPortableSourcePath(t *testing.T) {
	cfg, err := flowrunner.BuildConfig([]compiler.Bundle{
		includeext.Bundle(nil),
		runtimeext.Bundle(nil),
	})
	if err != nil {
		t.Fatalf("build config: %v", err)
	}

	feature := compiler.SelfTestFeature{
		Name:   "spec: source descriptions are not filesystem paths",
		Source: "pipeline/nflows/source_name.nflow",
		DSL:    "@include ./module.nflow AS imported\nruntime.noop",
		Files:  map[string]string{"module.nflow": "# self-test companion source\n"},
	}
	result := runFeature(t.Context(), cfg, feature)
	if result.Status != StatusPass {
		t.Fatalf("feature status = %v, want pass: %v", result.Status, result.Err)
	}
}
