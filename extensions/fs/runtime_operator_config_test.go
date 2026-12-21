package fs

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/pipeline"
	"github.com/nexssp/flow/extensions/runtime"
	flowschema "github.com/nexssp/flow/extensions/schema"
	"github.com/nexssp/flow/extensions/syntax"
	"github.com/nexssp/flow/runner"
)

func TestRuntimeOperatorConfigFromTypedRequest(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)

	const source = `
@schema PickInput struct {
  exclude string ` + "`json:\"exclude\" default:\"\"`" + `
}

@pipeline names(req: !PickInput)
  fs.walk
  -> fs.filter (exclude: req.exclude)
  -> out.stdout
@end

pipeline.names
`
	cfg, err := runner.BuildConfig([]compiler.Bundle{
		syntax.Bundle(nil), runtime.Bundle(nil), pipeline.Bundle(nil), flowschema.Bundle(nil), Bundle(nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	run := func(exclude string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := runner.RunSource(t.Context(), cfg, source, "runtime_operator_config.nflow",
			map[string]any{"exclude": exclude}, runner.Opts{Stdout: &stdout, Stderr: &stderr})
		if code != 0 {
			t.Fatalf("RunSource(%q) returned %d: %s", exclude, code, stderr.String())
		}
		return stdout.String()
	}
	if got := run(""); !strings.Contains(got, "a.txt") || !strings.Contains(got, "b.txt") {
		t.Fatalf("unfiltered output = %q", got)
	}
	if got := run("*.txt"); strings.Contains(got, ".txt") {
		t.Fatalf("runtime exclusion leaked files: %q", got)
	}

	const directSource = `fs.walk -> fs.filter (exclude: .exclude) -> out.stdout`
	runDirect := func(exclude string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := runner.RunSource(t.Context(), cfg, directSource, "direct_operator_config.nflow",
			map[string]any{"exclude": exclude}, runner.Opts{Stdout: &stdout, Stderr: &stderr})
		if code != 0 {
			t.Fatalf("RunSource direct(%q) returned %d: %s", exclude, code, stderr.String())
		}
		return stdout.String()
	}
	if got := runDirect("*.txt"); strings.Contains(got, ".txt") {
		t.Fatalf("direct runtime exclusion leaked files: %q", got)
	}
}
