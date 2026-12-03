package runner_test

import (
	"context"
	"testing"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/runner"
)

func TestExecutePreparedSourceDoesNotPreprocessAgain(t *testing.T) {
	calls := 0
	directive := compiler.Directive{
		Name: "count",
		Handler: func(_ context.Context, req compiler.DirectiveReq) (compiler.DirectiveRes, error) {
			calls++
			return compiler.DirectiveRes{Next: req.I + 1}, nil
		},
	}
	cfg := observerTestConfig(t)
	cfg.Directives = compiler.NewDirectiveTable(directive)

	const source = "@count\n\"ok\""
	prepared, err := runner.Preflight(t.Context(), cfg, source, "prepared-source.nflow")
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if calls != 1 {
		t.Fatalf("preprocess directive calls = %d, want 1 after Preflight", calls)
	}

	execution, err := runner.ExecutePreparedSource(t.Context(), cfg, prepared, nil)
	if err != nil {
		t.Fatalf("ExecutePreparedSource: %v", err)
	}
	if calls != 1 {
		t.Fatalf("preprocess directive calls = %d after execution, want no second pass", calls)
	}
	if execution.Output != "ok" {
		t.Fatalf("execution output = %#v, want %q", execution.Output, "ok")
	}
}
