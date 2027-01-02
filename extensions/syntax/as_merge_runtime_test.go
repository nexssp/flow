package syntax_test

import (
	"strings"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

// TestAsMergeCompileErrors pins the F1a compile-time contract: never both
// :as= and postfix as on one step (plain and selection forms), duplicate
// :as= names in one pipeline, and empty :as= names are all loud,
// positioned compile errors.
func TestAsMergeCompileErrors(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{
			name:   "never both postfix",
			source: "@pipeline p {\n  { id: 1 } -> noop :as=decision as d\n}\npipeline.p\n",
			want:   "one result, one name",
		},
		{
			name:   "never both selection",
			source: "@pipeline p {\n  { id: 1 } -> noop :as=decision as d {id}\n}\npipeline.p\n",
			want:   "one result, one name",
		},
		{
			name:   "duplicate merge name",
			source: "@pipeline p {\n  { id: 1 } -> noop :as=decision -> noop :as=decision\n}\npipeline.p\n",
			want:   `duplicate :as= name "decision"`,
		},
		{
			// The parser rejects ":as=" before typed analysis ("expected
			// value" at the modifier position); a bare ":as" parses and
			// is rejected by validateAsMergeName. Both are loud,
			// positioned compile errors.
			name:   "empty merge name",
			source: "@pipeline p {\n  { id: 1 } -> noop :as=\n}\npipeline.p\n",
			want:   "expected value",
		},
		{
			name:   "bare merge modifier",
			source: "@pipeline p {\n  { id: 1 } -> noop :as\n}\npipeline.p\n",
			want:   ":as= requires a name",
		},
		{
			// Reserved binding words are rejected by the same SSOT
			// rule postfix `as` uses (input is the expression root).
			name:   "reserved merge name",
			source: "@pipeline p {\n  { id: 1 } -> noop :as=input\n}\npipeline.p\n",
			want:   "reserved",
		},
		{
			// Whitespace-padded names are rejected, never trimmed
			// into acceptance (quoted form reaches validation).
			name:   "whitespace merge name",
			source: "@pipeline p {\n  { id: 1 } -> noop :as=\" decision \"\n}\npipeline.p\n",
			want:   "invalid pipeline binding name",
		},
		{
			// :as= is atoms-only until F2: on a parallel block it
			// must be a loud compile error, never a silent drop.
			name:   "parallel merge rejected",
			source: "@pipeline p {\n  { id: 1 } -> parallel { a: noop, b: noop } :as=decision\n}\npipeline.p\n",
			want:   "not supported on parallel blocks yet",
		},
		{
			// Projection steps arrive as DecoratedExpr; the
			// pipeline-scoped checks must see their :as= too.
			name:   "duplicate merge name on projections",
			source: "@pipeline p {\n  { id: 1 } -> { a: 1 } :as=x -> { b: 2 } :as=x\n}\npipeline.p\n",
			want:   `duplicate :as= name "x" in pipeline`,
		},
		{
			name:   "never both on projection",
			source: "@pipeline p {\n  { id: 1 } -> { a: 1 } :as=x as y\n}\npipeline.p\n",
			want:   "one result, one name",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := runner.Compile(t.Context(), cfg, tc.source, "as_merge_compile_error.nflow")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("compile error = %v, want diagnostic containing %q", err, tc.want)
			}
		})
	}
}

// TestAsMergeTypedStructPayloadCompileError pins the map-payload rule: a
// statically typed struct payload under :as= is a compile error naming
// the remedy (postfix as), never a silent flatten.
func TestAsMergeTypedStructPayloadCompileError(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	source := "@schema MergePayload {\n  Id! int\n}\n@pipeline p(req: !MergePayload) {\n  noop :as=decision\n}\npipeline.p\n"
	_, err = runner.Compile(t.Context(), cfg, source, "as_merge_non_map.nflow")
	if err == nil || !strings.Contains(err.Error(), ":as=decision needs a map payload") {
		t.Fatalf("compile error = %v, want typed-payload :as= rejection naming the remedy", err)
	}
	// Two-step form: the first step's statically typed output becomes
	// the payload of the merging step.
	source = "@schema MergePayload {\n  Id! int\n}\n@pipeline p(req: !MergePayload) {\n  noop -> noop :as=decision\n}\npipeline.p\n"
	_, err = runner.Compile(t.Context(), cfg, source, "as_merge_non_map.nflow")
	if err == nil || !strings.Contains(err.Error(), ":as=decision needs a map payload") {
		t.Fatalf("compile error = %v, want typed-payload :as= rejection naming the remedy", err)
	}
}

// TestAsMergeNonAnyMapPayloadCompileError pins the exact
// map[string]any contract at compile time: a statically known
// map[string]string payload flowing directly into a merging step is
// rejected (never converted), exactly like a typed struct payload.
func TestAsMergeNonAnyMapPayloadCompileError(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	source := "@schema StringMap {\n  Labels map[string]string\n}\n@pipeline p(req: !StringMap) {\n  .labels -> noop :as=decision\n}\npipeline.p\n"
	_, err = runner.Compile(t.Context(), cfg, source, "as_merge_string_map.nflow")
	if err == nil || !strings.Contains(err.Error(), ":as=decision needs a map payload") {
		t.Fatalf("compile error = %v, want map[string]string :as= rejection", err)
	}
}

// TestAsMergeArrayProjectionCompileError pins that only object
// projections feed :as=: an array projection payload is not a map
// and must be rejected at compile time.
func TestAsMergeArrayProjectionCompileError(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	source := "@pipeline p {\n  { id: 1 } -> [.id] -> noop :as=decision\n}\npipeline.p\n"
	_, err = runner.Compile(t.Context(), cfg, source, "as_merge_array_projection.nflow")
	if err == nil || !strings.Contains(err.Error(), ":as=decision needs a map payload") {
		t.Fatalf("compile error = %v, want array-projection :as= rejection", err)
	}
}

// TestAsMergeEndToEnd executes the spec example through the source
// runner: the merged payload keeps original keys and gains .decision.
func TestAsMergeEndToEnd(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	source := "@pipeline p {\n  { id: 1, text: \"hi\" } -> noop :as=decision -> { id: .id, decision_text: .decision.text }\n}\npipeline.p\n"
	execution, err := runner.Execute(t.Context(), cfg, source, "as_merge_e2e.nflow", nil)
	if err != nil {
		t.Fatalf("execute :as= pipeline: %v", err)
	}
	output, ok := execution.Output.(map[string]any)
	if !ok || output["id"] != 1 || output["decision_text"] != "hi" {
		t.Fatalf("output = %#v, want id=1 decision_text=hi", execution.Output)
	}
}

// TestAsMergeDynamicSpreadPreserved executes a spread payload
// through :as= and a downstream projection: dynamic spread keys
// survive the merge contract, so `.extra` still resolves.
func TestAsMergeDynamicSpreadPreserved(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	source := "@pipeline p {\n  { ...input, id: 1 } -> noop :as=d -> { extra: .extra, d_id: .d.id }\n}\npipeline.p\n"
	execution, err := runner.Execute(t.Context(), cfg, source, "as_merge_spread.nflow", map[string]any{"extra": "kept"})
	if err != nil {
		t.Fatalf("execute spread :as= pipeline: %v", err)
	}
	output, ok := execution.Output.(map[string]any)
	if !ok || output["extra"] != "kept" || output["d_id"] != 1 {
		t.Fatalf("output = %#v, want extra=kept d_id=1", execution.Output)
	}
}

// TestAsMergeChainedNestedShape executes two chained :as= steps and
// reads nested fields through both merged names: the merged field
// contract preserves the producer's nested object shape.
func TestAsMergeChainedNestedShape(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	source := "@pipeline p {\n  { id: 1 } -> { a: 1 } :as=a -> { b: 2 } :as=b -> { a_val: .a.a, b_val: .b.b }\n}\npipeline.p\n"
	execution, err := runner.Execute(t.Context(), cfg, source, "as_merge_chained.nflow", nil)
	if err != nil {
		t.Fatalf("execute chained :as= pipeline: %v", err)
	}
	output, ok := execution.Output.(map[string]any)
	if !ok || output["a_val"] != 1 || output["b_val"] != 2 {
		t.Fatalf("output = %#v, want a_val=1 b_val=2", execution.Output)
	}
}

// TestAsMergeQuotedName executes the quoted :as="decision" form: the
// parser strips the quotes, so it behaves identically to :as=decision.
func TestAsMergeQuotedName(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	source := "@pipeline p {\n  { id: 1 } -> noop :as=\"decision\" -> { id: .id, decision_id: .decision.id }\n}\npipeline.p\n"
	execution, err := runner.Execute(t.Context(), cfg, source, "as_merge_quoted.nflow", nil)
	if err != nil {
		t.Fatalf("execute quoted :as= pipeline: %v", err)
	}
	output, ok := execution.Output.(map[string]any)
	if !ok || output["decision_id"] != 1 {
		t.Fatalf("output = %#v, want decision_id=1", execution.Output)
	}
}
