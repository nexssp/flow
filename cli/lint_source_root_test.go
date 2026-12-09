package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseLintOptionsSourceRoot(t *testing.T) {
	for _, args := range [][]string{
		{"--source-root", ".", "flow.nflow"},
		{"--source-root=.", "flow.nflow"},
	} {
		options, err := parseLintOptions(args)
		if err != nil || options.sourceRoot != "." || len(options.targets) != 1 || options.targets[0] != "flow.nflow" {
			t.Fatalf("parseLintOptions(%v) = %#v, %v", args, options, err)
		}
	}
	for _, args := range [][]string{{"--source-root"}, {"--source-root", "--", "flow.nflow"}, {"--source-root="}} {
		if _, err := parseLintOptions(args); err == nil || !strings.Contains(err.Error(), "--source-root requires a directory") {
			t.Fatalf("parseLintOptions(%v) error = %v, want missing-directory error", args, err)
		}
	}
}

func TestRunLintSourceRootAllowsRepositoryRelativeInclude(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "nflows", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(root, "nflows", "shared.nflow")
	main := filepath.Join(root, "nflows", "nested", "main.nflow")
	if err := os.WriteFile(shared, []byte("@pipeline shared\nruntime.noop\n@end\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(main, []byte("@include ../shared.nflow AS shared\nshared.pipeline.shared\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := captureLintOutput(t, func() int {
		return runLint([]string{"--source-root", root, main})
	})
	if code != 0 || strings.TrimSpace(stdout) != "ok" || stderr != "" {
		t.Fatalf("rooted lint returned code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestRunLintSourceRootRejectsIncludeOutsideRoot(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, "project")
	if err := os.MkdirAll(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(workspace, "outside.nflow")
	main := filepath.Join(root, "nested", "main.nflow")
	if err := os.WriteFile(outside, []byte("runtime.noop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(main, []byte("@include ../../outside.nflow\nruntime.noop\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := captureLintOutput(t, func() int {
		return runLint([]string{"--source-root=" + root, main})
	})
	if code == 0 || stderr == "" || !strings.Contains(stderr, "escapes source root") {
		t.Fatalf("escaping rooted lint returned code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}
