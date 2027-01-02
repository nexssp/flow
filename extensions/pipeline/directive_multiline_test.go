package pipeline

import (
	"strings"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/scope"
)

func TestPipelineMultilineHeaderTriviaAndBodyBoundary(t *testing.T) {
	t.Parallel()
	source := `@profile base
  :retry=2

@pipeline process_order(request: OrderRequest) {

  # Header remains open across trivia.
  :route="POST /api/v1/orders"
  // Policy continuation.
  :profile=base
  :rate_limit=100 :idempotent
  :timeout=5s

  order.validate
    :timeout=1s
    :dedup
  -> order.charge
  -> order.ship
}
@pipeline next {
  runtime.noop
}
`
	clean, meta, err := compiler.Preprocess(t.Context(), compiler.NewDirectiveTable(scope.ProfileDirective, Directive, EndDirective), source, "orders.nflow")
	ktest.RequireNoError(t, err)
	mods, ok := meta["pipeline_modifiers"].(map[string][]string)
	ktest.RequireCondition(t, ok, "pipeline modifiers missing")
	ktest.RequireEqual(t, mods["process_order"], []string{"route=POST /api/v1/orders", "retry=2", "rate_limit=100", "idempotent", "timeout=5s"})
	bodies, ok := meta["pipelines"].(map[string]string)
	ktest.RequireCondition(t, ok, "pipeline bodies missing")
	ktest.RequireEqual(t, bodies["process_order"], "\n  order.validate\n    :timeout=1s\n    :dedup\n  -> order.charge\n  -> order.ship")
	ktest.RequireEqual(t, bodies["next"], "  runtime.noop")
	ktest.RequireEqual(t, strings.Count(clean, "\n"), strings.Count(source, "\n"))
}

func TestPipelineMultilineHeaderRejectsMalformedValue(t *testing.T) {
	t.Parallel()
	_, _, err := compiler.Preprocess(t.Context(), compiler.NewDirectiveTable(Directive), "@pipeline work {\n\n  :timeout= :dedup\n  runtime.noop\n}", "pipeline.nflow")
	ktest.RequireErrorContains(t, err, "pipeline.nflow:3")
}

func TestPipelineUnclosedBraceIsPositionedCompileError(t *testing.T) {
	t.Parallel()
	_, _, err := compiler.Preprocess(t.Context(), compiler.NewDirectiveTable(Directive), "@pipeline work {\n  runtime.noop", "missing-end.nflow")
	ktest.RequireErrorContains(t, err, "missing-end.nflow:1")
	ktest.RequireErrorContains(t, err, "unclosed '{' block opened at line 1")
}

func TestPipelineMissingBraceNamesMigration(t *testing.T) {
	t.Parallel()
	_, _, err := compiler.Preprocess(t.Context(), compiler.NewDirectiveTable(Directive, EndDirective), "@pipeline work\n  runtime.noop\n@end\n", "legacy.nflow")
	ktest.RequireErrorContains(t, err, "legacy.nflow:1")
	ktest.RequireErrorContains(t, err, "missing '{'")
	ktest.RequireErrorContains(t, err, "nflow fmt --migrate")
}

func TestPipelineStrayEndIsMigrationError(t *testing.T) {
	t.Parallel()
	_, _, err := compiler.Preprocess(t.Context(), compiler.NewDirectiveTable(Directive, EndDirective), "runtime.noop\n@end\n", "stray.nflow")
	ktest.RequireErrorContains(t, err, "stray.nflow:2")
	ktest.RequireErrorContains(t, err, "@end closes opaque foreign blocks")
	ktest.RequireErrorContains(t, err, "nflow fmt --migrate")
}

func TestPipelineUnclosedBracePositionedAtOpener(t *testing.T) {
	t.Parallel()
	_, _, err := compiler.Preprocess(t.Context(), compiler.NewDirectiveTable(Directive), "@pipeline work {\n  runtime.noop\n", "unclosed.nflow")
	ktest.RequireErrorContains(t, err, "unclosed.nflow:1")
	ktest.RequireErrorContains(t, err, "unclosed '{' block opened at line 1")
}

func TestPipelineBracesInStringsAndInterpolationDoNotCloseBlock(t *testing.T) {
	t.Parallel()
	source := "@pipeline work {\n  step :desc=\"}\"\n  echo \"${.name}\"\n  runtime.noop\n}\n"
	_, meta, err := compiler.Preprocess(t.Context(), compiler.NewDirectiveTable(Directive), source, "braces.nflow")
	ktest.RequireNoError(t, err)
	bodies, ok := meta["pipelines"].(map[string]string)
	ktest.RequireCondition(t, ok, "pipeline bodies missing")
	ktest.RequireEqual(t, bodies["work"], "  step :desc=\"}\"\n  echo \"${.name}\"\n  runtime.noop")
}

func TestPipelineNestedScopeAndSagaStayInBody(t *testing.T) {
	t.Parallel()
	source := "@pipeline work {\n  @scope {\n    runtime.noop\n  }\n  saga {\n    step :compensate undo\n  }\n}\n"
	_, meta, err := compiler.Preprocess(t.Context(), compiler.NewDirectiveTable(Directive), source, "nested.nflow")
	ktest.RequireNoError(t, err)
	bodies, ok := meta["pipelines"].(map[string]string)
	ktest.RequireCondition(t, ok, "pipeline bodies missing")
	ktest.RequireCondition(t, strings.Contains(bodies["work"], "@scope {"), "nested @scope missing from body: %q", bodies["work"])
	ktest.RequireCondition(t, strings.Contains(bodies["work"], "saga {"), "saga block missing from body: %q", bodies["work"])
}
