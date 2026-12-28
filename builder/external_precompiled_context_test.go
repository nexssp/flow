package builder

import (
	"os"
	"testing"
)

func TestExternalPrecompiledBuildMarkerIsRequestScoped(t *testing.T) {
	t.Setenv(ExternalPrecompiledEnv, "")
	ctx := WithExternalPrecompiledBuild(t.Context())
	if !externalPrecompiledBuild(ctx) {
		t.Fatal("request-scoped precompiled build marker was not detected")
	}
	if got := os.Getenv(ExternalPrecompiledEnv); got != "" {
		t.Fatalf("process environment marker = %q, want unchanged", got)
	}
	if externalPrecompiledBuild(t.Context()) {
		t.Fatal("precompiled build marker leaked into an unrelated context")
	}
}

func TestResolveDriverInfoUsesInjectedHarnessRoot(t *testing.T) {
	previous := harnessDriverRoot
	harnessDriverRoot = t.TempDir()
	t.Cleanup(func() { harnessDriverRoot = previous })

	root, version := resolveDriverInfo()
	if root != harnessDriverRoot || version != "" {
		t.Fatalf("resolveDriverInfo = %q, %q; want injected root %q and empty version", root, version, harnessDriverRoot)
	}
}
