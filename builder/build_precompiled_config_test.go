package builder

import (
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestPrecompiledCompileAcceptsConfig(t *testing.T) {
	const source = "@config:strict=true\n@config {\n  limit: 4711\n}\n{ n: 1 } -> runtime.noop -> { total: @config.limit }\n"
	cfg, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	prepared, err := runner.Preflight(t.Context(), cfg, source, "config.nflow")
	if err != nil {
		t.Fatalf("preflight config workflow: %v", err)
	}
	compiled, err := runner.CompilePreparedForPrecompiledBuild(t.Context(), cfg, prepared)
	if err != nil {
		t.Fatalf("compile config workflow for precompiled build: %v", err)
	}
	if !compiled.PrecompiledKernelEligible() {
		t.Fatal("config workflow was not marked eligible for precompiled compilation")
	}
	if compiled.Program == nil {
		t.Fatal("precompiled config compilation returned a nil program")
	}
}
