package compiler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

// mapLoader resolves targets against in-memory maps. resolved maps a
// target to the path reported for cycle detection; when absent, the
// target itself is used.
type mapLoader struct {
	content  map[string]string
	resolved map[string]string
	errs     map[string]error
}

func (l *mapLoader) Load(_, target string) (data []byte, resolvedPath string, err error) {
	if loaderErr, ok := l.errs[target]; ok {
		return nil, "", loaderErr
	}
	content, ok := l.content[target]
	if !ok {
		return nil, "", fmt.Errorf("not found: %s", target)
	}
	resolvedPath = target
	if p, ok := l.resolved[target]; ok {
		resolvedPath = p
	}
	return []byte(content), resolvedPath, nil
}

// testInclude is a minimal directive that delegates to Recurse, so
// tests exercise the loader path without depending on the include
// extension (which would create an import cycle).
func testIncludeDirective() Directive {
	return Directive{
		Name: "test_include",
		Handler: func(_ context.Context, req DirectiveReq) (DirectiveRes, error) {
			line := strings.TrimSpace(req.Lines[req.I])
			target := strings.TrimSpace(strings.TrimPrefix(line, "@test_include"))
			clean, _, err := req.Recurse(target)
			if err != nil {
				return DirectiveRes{}, err
			}
			req.Body[req.I] = clean
			return DirectiveRes{Next: req.I + 1}, nil
		},
	}
}

func TestSourceLoader_HappyPath(t *testing.T) {
	t.Parallel()

	loader := &mapLoader{
		content: map[string]string{"a": "included content"},
	}
	ctx := WithSourceLoader(context.Background(), loader)
	dt := NewDirectiveTable(testIncludeDirective())

	clean, _, err := Preprocess(ctx, dt, "before\n@test_include a\nafter", "root.nflow")
	ktest.RequireNoError(t, err)
	ktest.RequireStringContains(t, clean, "included content")
	ktest.RequireStringContains(t, clean, "before")
	ktest.RequireStringContains(t, clean, "after")
}

func TestDefaultFilesystemLoaderKeepsNestedIncludesWithinOriginalRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "parts"), 0o700); err != nil {
		t.Fatalf("create parts directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "parts", "child.nflow"), []byte("@test_include ../shared.nflow\nchild"), 0o600); err != nil {
		t.Fatalf("write child source: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "shared.nflow"), []byte("shared content"), 0o600); err != nil {
		t.Fatalf("write shared source: %v", err)
	}

	clean, _, err := Preprocess(t.Context(), NewDirectiveTable(testIncludeDirective()), "@test_include parts/child.nflow", filepath.Join(root, "main.nflow"))
	if err != nil {
		t.Fatalf("Preprocess in-root nested includes: %v", err)
	}
	ktest.RequireStringContains(t, clean, "child")
	ktest.RequireStringContains(t, clean, "shared content")
}

func TestDefaultFilesystemLoaderRejectsAbsoluteAndParentEscapes(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatalf("create source root: %v", err)
	}
	outside := filepath.Join(base, "outside.nflow")
	if err := os.WriteFile(outside, []byte("outside content"), 0o600); err != nil {
		t.Fatalf("write outside source: %v", err)
	}

	tests := []struct {
		name   string
		target string
	}{
		{name: "parent traversal", target: "../outside.nflow"},
		{name: "absolute path", target: outside},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := Preprocess(t.Context(), NewDirectiveTable(testIncludeDirective()), "@test_include "+test.target, filepath.Join(root, "main.nflow"))
			if err == nil {
				t.Fatalf("Preprocess unexpectedly loaded %q outside source root %q", test.target, root)
			}
		})
	}
}

func TestExplicitFilesystemSourceRootAllowsProjectIncludesAndRejectsEscapes(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	root := filepath.Join(base, "repo")
	nested := filepath.Join(root, "tests", "fixtures", "nflows")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatalf("create nested source directory: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "nflows"), 0o700); err != nil {
		t.Fatalf("create project module directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "nflows", "render.nflow"), []byte("render module"), 0o600); err != nil {
		t.Fatalf("write project module: %v", err)
	}
	if err := os.WriteFile(filepath.Join(base, "outside.nflow"), []byte("outside module"), 0o600); err != nil {
		t.Fatalf("write outside module: %v", err)
	}

	ctx, err := WithFilesystemSourceRoot(t.Context(), root)
	if err != nil {
		t.Fatalf("WithFilesystemSourceRoot: %v", err)
	}
	dt := NewDirectiveTable(testIncludeDirective())
	main := filepath.Join(nested, "runtime.nflow")
	clean, _, err := Preprocess(ctx, dt, "@test_include ../../../nflows/render.nflow", main)
	if err != nil {
		t.Fatalf("Preprocess project-root include: %v", err)
	}
	ktest.RequireStringContains(t, clean, "render module")

	_, _, err = Preprocess(ctx, dt, "@test_include ../../../../outside.nflow", main)
	if err == nil {
		t.Fatal("Preprocess unexpectedly loaded a source outside the explicit root")
	}
}

func TestWithFilesystemSourceRootAcceptsNilContext(t *testing.T) {
	t.Parallel()

	var nilContext context.Context
	ctx, err := WithFilesystemSourceRoot(nilContext, t.TempDir())
	if err != nil {
		t.Fatalf("WithFilesystemSourceRoot with nil context: %v", err)
	}
	if ctx == nil {
		t.Fatal("WithFilesystemSourceRoot returned a nil context")
	}
}

func TestExplicitFilesystemSourceRootResolvesSymlinkedPaths(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	root := filepath.Join(base, "repo")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatalf("create source root: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "module.nflow"), []byte("resolved module"), 0o600); err != nil {
		t.Fatalf("write module source: %v", err)
	}
	main := filepath.Join(root, "main.nflow")
	if err := os.WriteFile(main, []byte("@test_include module.nflow\n"), 0o600); err != nil {
		t.Fatalf("write entry source: %v", err)
	}
	rootAlias := filepath.Join(base, "repo-alias")
	if err := os.Symlink(root, rootAlias); err != nil {
		t.Skipf("create source-root symlink: %v", err)
	}

	ctx, err := WithFilesystemSourceRoot(t.Context(), rootAlias)
	if err != nil {
		t.Fatalf("WithFilesystemSourceRoot: %v", err)
	}
	clean, _, err := Preprocess(ctx, NewDirectiveTable(testIncludeDirective()), "@test_include module.nflow", main)
	if err != nil {
		t.Fatalf("Preprocess with equivalent symlinked paths: %v", err)
	}
	ktest.RequireStringContains(t, clean, "resolved module")
}

func TestTrustedFilesystemIncludesAllowParentTraversal(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatalf("create source root: %v", err)
	}
	if err := os.WriteFile(filepath.Join(base, "shared.nflow"), []byte("trusted shared content"), 0o600); err != nil {
		t.Fatalf("write trusted source: %v", err)
	}
	ctx := WithTrustedFilesystemIncludes(t.Context())
	clean, _, err := Preprocess(ctx, NewDirectiveTable(testIncludeDirective()), "@test_include ../shared.nflow", filepath.Join(root, "main.nflow"))
	if err != nil {
		t.Fatalf("Preprocess with trusted filesystem includes: %v", err)
	}
	ktest.RequireStringContains(t, clean, "trusted shared content")
}

func TestSourceLoader_ErrorPropagates(t *testing.T) {
	t.Parallel()

	loader := &mapLoader{
		errs: map[string]error{"a": errors.New("boom")},
	}
	ctx := WithSourceLoader(context.Background(), loader)
	dt := NewDirectiveTable(testIncludeDirective())

	_, _, err := Preprocess(ctx, dt, "@test_include a", "root.nflow")
	ktest.RequireErrorContains(t, err, "boom")
}

func TestSourceLoader_CycleDetected(t *testing.T) {
	t.Parallel()

	loader := &mapLoader{
		content:  map[string]string{"a": "@test_include a\n"},
		resolved: map[string]string{"a": "a"},
	}
	ctx := WithSourceLoader(context.Background(), loader)
	dt := NewDirectiveTable(testIncludeDirective())

	_, _, err := Preprocess(ctx, dt, "@test_include a", "root.nflow")
	ktest.RequireErrorContains(t, err, "cycle detected")
}

func TestSourceLoader_DiamondDependencyAllowed(t *testing.T) {
	t.Parallel()

	//   root
	//   ├── a
	//   └── b
	//       └── a
	// file a is included twice but from different branches, not nested.
	loader := &mapLoader{
		content: map[string]string{
			"a": "content-a",
			"b": "@test_include a\ncontent-b",
		},
	}
	ctx := WithSourceLoader(context.Background(), loader)
	dt := NewDirectiveTable(testIncludeDirective())

	source := "@test_include a\n@test_include b"
	clean, _, err := Preprocess(ctx, dt, source, "root.nflow")
	ktest.RequireNoError(t, err)
	ktest.RequireStringContains(t, clean, "content-a")
	ktest.RequireStringContains(t, clean, "content-b")
}
