package require

import (
	"os"
	"path/filepath"
	"testing"

	_ "github.com/nexssp/flow/extensions/retry"
)

// TestParseLocalRequirement verifies that relative file paths walk up to find
// the nearest go.mod, establishing the correct canonical import path.
func TestParseLocalRequirement(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	goModContent := []byte("module example.com/localapp\n\ngo 1.26\n")
	if err := os.WriteFile(filepath.Join(root, "go.mod"), goModContent, 0o600); err != nil {
		t.Fatal(err)
	}

	subDir := filepath.Join(root, "internal", "tool")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	r, err := Parse("./internal/tool", root, map[string]string{"timeout": "5s"}, "main.nflow", 1)
	if err != nil {
		t.Fatalf("Parse local requirement failed: %v", err)
	}

	if r.Import != "example.com/localapp/internal/tool" {
		t.Fatalf("import path resolution failed: got %q", r.Import)
	}
	if !r.IsLocal() {
		t.Fatal("expected requirement to be marked as local")
	}
	if r.Options["timeout"] != "5s" {
		t.Fatalf("options not preserved: got %v", r.Options)
	}
}

func TestParseLocalRequirementWithNamespaceQualifier(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/localapp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "transport"), 0o755); err != nil {
		t.Fatal(err)
	}

	req, err := Parse("./transport as nats", root, nil, "main.nflow", 1)
	if err != nil {
		t.Fatalf("Parse local requirement: %v", err)
	}
	if req.Alias != "nats" || req.Import != "example.com/localapp/transport" || !req.IsLocal() {
		t.Fatalf("unexpected qualified local requirement: %+v", req)
	}
}

// TestParseRemoteRequirement covers the three forms a remote requirement
// can take: same-module subpackage without a version, and a versioned
// module using either an unprefixed or v-prefixed selector.
//
// A missing version is allowed by design: same-module subpackages and
// modules wired through a replace directive resolve without one. Go module
// queries also accept selector forms beyond v-prefixed semantic versions.
func TestParseRemoteRequirement(t *testing.T) {
	t.Parallel()

	r, err := Parse("github.com/nexssp/cost", "", nil, "test.nflow", 1)
	if err != nil {
		t.Fatalf("remote import without version must be allowed: %v", err)
	}
	if r.Import != "github.com/nexssp/cost" || r.Version != "" {
		t.Fatalf("unexpected requirement fields: %+v", r)
	}
	if r.IsLocal() {
		t.Fatal("remote requirement was incorrectly flagged as local")
	}

	unprefixed, err := Parse("github.com/nexssp/cost 1.0.0", "", nil, "test.nflow", 1)
	if err != nil {
		t.Fatalf("Go-style unprefixed selector rejected: %v", err)
	}
	if unprefixed.Version != "1.0.0" {
		t.Fatalf("unexpected unprefixed selector: %+v", unprefixed)
	}

	versioned, err := Parse("github.com/nexssp/cost v1.0.0", "", map[string]string{"retries": "3"}, "test.nflow", 1)
	if err != nil {
		t.Fatalf("valid remote requirement rejected: %v", err)
	}
	if versioned.Import != "github.com/nexssp/cost" || versioned.Version != "v1.0.0" {
		t.Fatalf("unexpected requirement fields: %+v", versioned)
	}
	if versioned.Options["retries"] != "3" {
		t.Fatalf("options not preserved: %v", versioned.Options)
	}
}

func TestCheckRegisteredBundleIDConflictAllowsNativeExtensionPath(t *testing.T) {
	req := Requirement{Import: "github.com/nexssp/flow/extensions/retry"}
	if !IsRegisteredInProcessRequirement(req) {
		t.Fatal("registered Flow extension path was not recognized as in-process")
	}
	if err := CheckRegisteredBundleIDConflict(req); err != nil {
		t.Fatalf("native extension requirement was rejected: %v", err)
	}
}

func TestParseNexsspShorthandAlias(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		spec, wantImport, version, alias, canonical string
	}{
		{
			spec: "nexssp/transport/tcli@v0.28.0", wantImport: "github.com/nexssp/transport/tcli",
			version: "v0.28.0", canonical: "github.com/nexssp/transport/tcli@v0.28.0",
		},
		{
			spec: "nexssp/ai@v0.1.0 as ai", wantImport: "github.com/nexssp/ai",
			version: "v0.1.0", alias: "ai", canonical: "github.com/nexssp/ai@v0.1.0 as ai",
		},
		{
			spec: "nexssp/flow/extensions/summary@v0.128.12", wantImport: "github.com/nexssp/flow/extensions/summary",
			version: "v0.128.12", canonical: "github.com/nexssp/flow/extensions/summary@v0.128.12",
		},
		{
			spec: "nexssp/flow/extensions/render", wantImport: "github.com/nexssp/flow/extensions/render",
			canonical: "github.com/nexssp/flow/extensions/render",
		},
		{
			spec: "nexsspfoo/ai@v1.0.0", wantImport: "nexsspfoo/ai",
			version: "v1.0.0", canonical: "nexsspfoo/ai@v1.0.0",
		},
	} {
		t.Run(tc.spec, func(t *testing.T) {
			t.Parallel()
			got, err := Parse(tc.spec, "", nil, "test.nflow", 1)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tc.spec, err)
			}
			if got.Import != tc.wantImport || got.Version != tc.version || got.Alias != tc.alias {
				t.Fatalf("Parse(%q) = %+v; want import=%q version=%q alias=%q",
					tc.spec, got, tc.wantImport, tc.version, tc.alias)
			}
			canonical, err := CanonicalizeSpec(tc.spec)
			if err != nil {
				t.Fatalf("CanonicalizeSpec(%q): %v", tc.spec, err)
			}
			if canonical != tc.canonical {
				t.Fatalf("CanonicalizeSpec(%q) = %q; want %q", tc.spec, canonical, tc.canonical)
			}
		})
	}
}

func TestCheckRegisteredBundleIDConflictRejectsUnrelatedAndLocalPaths(t *testing.T) {
	for _, req := range []Requirement{
		{Import: "github.com/acme/retry"},
		{Import: "example.com/local/retry", LocalPath: t.TempDir()},
	} {
		if IsRegisteredInProcessRequirement(req) {
			t.Fatalf("unrelated requirement was recognized as in-process: %+v", req)
		}
		if err := CheckRegisteredBundleIDConflict(req); err == nil {
			t.Fatalf("requirement with registered normalized ID was accepted: %+v", req)
		}
	}
}

// TestResolveModulePaths verifies that local modules populate physical
// directory and go.mod locations, while remote modules remain unlinked
// pending build-time resolution.
func TestResolveModulePaths(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module testmod\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	localReq, err := Parse("./", root, nil, "flow.nflow", 1)
	if err != nil {
		t.Fatalf("parse local: %v", err)
	}
	remoteReq, err := Parse("example.com/pkg v0.1.0", "", nil, "flow.nflow", 2)
	if err != nil {
		t.Fatalf("parse remote: %v", err)
	}

	plan := Plan{Modules: []Requirement{localReq, remoteReq}}
	resolved, err := Resolve(plan, root)
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}

	if len(resolved) != 2 {
		t.Fatalf("expected 2 resolved modules, got %d", len(resolved))
	}

	if resolved[0].Dir != root || resolved[0].GoMod != filepath.Join(root, "go.mod") {
		t.Fatalf("local module disk metadata mismatch: %+v", resolved[0])
	}

	if resolved[1].Dir != "" || resolved[1].GoMod != "" {
		t.Fatalf("remote module should not contain local disk paths: %+v", resolved[1])
	}
}
