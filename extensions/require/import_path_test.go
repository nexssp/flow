package require

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBundleImportPath(t *testing.T) {
	t.Parallel()

	rootPackage := t.TempDir()
	writeGoFile(t, rootPackage, "bundle.go")
	adapterPackage := t.TempDir()
	writeGoFile(t, filepath.Join(adapterPackage, adapterDirectory), "bundle.go")

	cases := []struct {
		name string
		req  Requirement
		want string
	}{
		{
			name: "remote target gets conventional adapter suffix",
			req:  Requirement{Import: "github.com/acme/retry"},
			want: "github.com/acme/retry/nexssflow",
		},
		{
			name: "explicit adapter path stays unchanged",
			req:  Requirement{Import: "github.com/acme/retry/nexssflow"},
			want: "github.com/acme/retry/nexssflow",
		},
		{
			name: "flow in-tree extension keeps its root package",
			req:  Requirement{Import: "github.com/nexssp/flow/extensions/nodes_supervisor", Version: "v0.139.15"},
			want: "github.com/nexssp/flow/extensions/nodes_supervisor",
		},
		{
			name: "resolved package path takes precedence",
			req:  Requirement{Import: "github.com/acme/retry", PackagePath: "example.com/nested/retry"},
			want: "example.com/nested/retry",
		},
		{
			name: "local package at target is imported directly",
			req:  Requirement{Import: "example.com/local", LocalPath: rootPackage},
			want: "example.com/local",
		},
		{
			name: "local adapter package gets conventional suffix",
			req:  Requirement{Import: "example.com/local", LocalPath: adapterPackage},
			want: "example.com/local/nexssflow",
		},
		{
			name: "loose package remains identifiable for caller rejection",
			req:  Requirement{Import: "nflow-harness/loose/helpers_abcd", IsLoose: true},
			want: "nflow-harness/loose/helpers_abcd",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := BundleImportPath(tt.req); got != tt.want {
				t.Fatalf("BundleImportPath(%+v) = %q, want %q", tt.req, got, tt.want)
			}
		})
	}
}

func writeGoFile(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create package directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("package bundle\n"), 0o600); err != nil {
		t.Fatalf("write package file: %v", err)
	}
}
