package cli

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
)

const lspActionCompletionBundleID = "nflow_lsp_action_completion_test_bundle"

var lspActionCompletionBundleOnce sync.Once

func registerLSPActionCompletionBundle() {
	lspActionCompletionBundleOnce.Do(func() {
		compiler.RegisterBundleOrVerify(lspActionCompletionBundleID, lspActionCompletionBundle)
	})
}

func lspActionCompletionBundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{
		ID: lspActionCompletionBundleID,
		Libraries: []action.Library{{
			Name: "lsp-action-completion",
			Actions: []action.AnyAction{
				action.New[any, any]("tasks.process", func(_ context.Context, input any) (any, error) {
					return input, nil
				}).Build(),
				action.New[any, any]("time.inspect", func(_ context.Context, input any) (any, error) {
					return input, nil
				}).Build(),
				action.New[any, any]("loopback.check", func(_ context.Context, input any) (any, error) {
					return input, nil
				}).Build(),
			},
		}},
	}
}

type lspActionCompletionItem struct {
	Label      string `json:"label"`
	Kind       int    `json:"kind"`
	InsertText string `json:"insertText"`
	TextEdit   struct {
		NewText string   `json:"newText"`
		Range   lspRange `json:"range"`
	} `json:"textEdit"`
}

func TestLanguageServerCompletesActiveBuiltinActionNames(t *testing.T) {
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := "no"
	items := lspActionCompletionItems(t, inv, "file:///tmp/action-completion.nflow", source, len(source))
	item, found := findLSPActionCompletion(items, "noop")
	if !found {
		t.Fatal("active native registry completion did not include the noop keyword")
	}
	if item.Kind != 3 || item.InsertText != "noop" || item.TextEdit.NewText != "noop" {
		t.Fatalf("native action completion = %#v, want an action item inserting noop", item)
	}
	if got, want := item.TextEdit.Range, lspRangeForByteOffsets(source, 0, len(source)); got != want {
		t.Fatalf("native action completion range = %#v, want %#v", got, want)
	}
	if _, found := findLSPActionCompletion(items, "runtime.noop"); found {
		t.Fatal("native action completion exposed the internal runtime.noop name")
	}
	for _, candidate := range items {
		if candidate.Kind == 3 && strings.HasPrefix(candidate.Label, "runtime.") {
			t.Fatalf("native action completion exposed a runtime namespace name: %q", candidate.Label)
		}
	}

	sleepSource := "sl"
	inv, err = newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	sleepItems := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-sleep.nflow", sleepSource, len(sleepSource))
	if _, found := findLSPActionCompletion(sleepItems, "sleep"); !found {
		t.Fatal("active native registry completion did not include the sleep keyword")
	}
	if _, found := findLSPActionCompletion(sleepItems, "runtime.sleep"); found {
		t.Fatal("native action completion exposed the internal runtime.sleep name")
	}
	inv, err = newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	runtimeSource := "runtime.no"
	runtimeItems := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-runtime-namespace.nflow", runtimeSource, len(runtimeSource))
	for _, candidate := range runtimeItems {
		if candidate.Kind == 3 && strings.HasPrefix(candidate.Label, "runtime.") {
			t.Fatalf("native action completion exposed an internal runtime namespace name for an explicit prefix: %q", candidate.Label)
		}
	}
}

func TestLanguageServerCompletesAliasedRequiredActions(t *testing.T) {
	registerLSPActionCompletionBundle()
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := "@require " + lspActionCompletionBundleID + " as tools\ntools.pr"
	cursor := len(source)
	items := lspActionCompletionItems(t, inv, "file:///tmp/required-action-completion.nflow", source, cursor)
	item, found := findLSPActionCompletion(items, "tools.process")
	if !found {
		t.Fatal("active @require registry completion did not include the aliased tools.process action")
	}
	if item.TextEdit.NewText != "tools.process" {
		t.Fatalf("required action completion text = %q, want tools.process", item.TextEdit.NewText)
	}
	start := strings.LastIndex(source, "tools.pr")
	if got, want := item.TextEdit.Range, lspRangeForByteOffsets(source, start, cursor); got != want {
		t.Fatalf("required action completion range = %#v, want %#v", got, want)
	}
}

func TestLanguageServerCompletesActionNamesAtPipelineBodyStart(t *testing.T) {
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := "@pipeline work\n  \n@end\n"
	cursor := strings.Index(source, "  \n") + 2
	items := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-body.nflow", source, cursor)
	if _, found := findLSPActionCompletion(items, "noop"); !found {
		t.Fatal("pipeline body start did not offer active action names")
	}
}

func TestLanguageServerCompletesActionsInsideGroupedAndLoopExpressions(t *testing.T) {
	cases := []struct {
		name   string
		source string
		cursor int
	}{
		{
			name:   "grouped expression",
			source: "@pipeline work\n  (  )\n@end\n",
			cursor: strings.Index("@pipeline work\n  (  )\n@end\n", "(  )") + 2,
		},
		{
			name:   "loop body",
			source: "@pipeline work\n  loop(  ) until(.done)\n@end\n",
			cursor: strings.Index("@pipeline work\n  loop(  ) until(.done)\n@end\n", "(  )") + 2,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			inv, err := newNativeInvocation(nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			items := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-grouped.nflow", testCase.source, testCase.cursor)
			if _, found := findLSPActionCompletion(items, "noop"); !found {
				t.Fatal("action completion was suppressed inside a grouped Flow expression")
			}
		})
	}
}

func TestLanguageServerDoesNotCompleteActionsInsideIfCondition(t *testing.T) {
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := "@pipeline work\n  if ( ) { noop }\n@end\n"
	cursor := strings.Index(source, "if (") + len("if (")
	items := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-if-condition.nflow", source, cursor)
	if _, found := findLSPActionCompletion(items, "noop"); found {
		t.Fatal("action completions appeared inside an if condition")
	}
}

func TestLanguageServerDoesNotPrefixMatchLoopContext(t *testing.T) {
	registerLSPActionCompletionBundle()
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := "@require " + lspActionCompletionBundleID + "\n@pipeline work\n  loop(  ) until(.done)\n@end\n"
	cursor := strings.Index(source, "(  )") + 2
	items := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-loop-prefix.nflow", source, cursor)
	if _, found := findLSPActionCompletion(items, "noop"); !found {
		t.Fatal("an action whose name starts with loop incorrectly blocked completions inside the loop body")
	}
}

func TestLanguageServerCompletesActionAfterParallelBranchLabel(t *testing.T) {
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := "@pipeline work\n  parallel {\n    first: \n  }\n@end\n"
	cursor := strings.Index(source, "first: ") + len("first: ")
	items := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-parallel.nflow", source, cursor)
	if _, found := findLSPActionCompletion(items, "noop"); !found {
		t.Fatal("parallel branch action position did not offer active action names")
	}
}

func TestLanguageServerCompletesActionImmediatelyAfterParallelBranchColon(t *testing.T) {
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := "@pipeline work\n  parallel {\n    first:\n  }\n@end\n"
	cursor := strings.Index(source, "first:") + len("first:")
	items := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-parallel-no-space.nflow", source, cursor)
	if _, found := findLSPActionCompletion(items, "noop"); !found {
		t.Fatal("parallel branch action completion required whitespace after the colon")
	}
}

func TestLanguageServerDoesNotOfferActionsInsideProjection(t *testing.T) {
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := "{ noop }"
	cursor := strings.Index(source, "noop") + len("noop")
	items := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-projection.nflow", source, cursor)
	if _, found := findLSPActionCompletion(items, "noop"); found {
		t.Fatal("action completions appeared inside a projection")
	}
}

func TestLanguageServerCompletesActionImmediatelyAfterArrow(t *testing.T) {
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := "noop ->"
	items := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-arrow.nflow", source, len(source))
	if _, found := findLSPActionCompletion(items, "noop"); !found {
		t.Fatal("action completion after an arrow required an intervening space")
	}
}

func TestLanguageServerCompletesActionAfterSpacedTernaryColon(t *testing.T) {
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := "@pipeline work\n  .ok ? 1 : no\n@end\n"
	cursor := len(source) - len("\n@end\n")
	items := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-ternary.nflow", source, cursor)
	if _, found := findLSPActionCompletion(items, "noop"); !found {
		t.Fatal("action completion after a whitespace-separated ternary colon was suppressed as a modifier")
	}
}

func TestLanguageServerCompletesRequiredActionsWhilePipelineIsIncomplete(t *testing.T) {
	registerLSPActionCompletionBundle()
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := "@require " + lspActionCompletionBundleID + " as tools\n@pipeline work\n  tools.pr"
	items := lspActionCompletionItems(t, inv, "file:///tmp/incomplete-required-action.nflow", source, len(source))
	if _, found := findLSPActionCompletion(items, "tools.process"); !found {
		t.Fatal("incomplete pipeline source discarded the active required-action resolver")
	}
}

func TestLanguageServerKeepsBuiltinActionsWhenRequiredBundleCannotLoad(t *testing.T) {
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := "@require nflow_lsp_missing_action_completion_bundle\n@pipeline work\n  no\n@end\n"
	items := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-missing-require.nflow", source, strings.Index(source, "  no")+len("  no"))
	if _, found := findLSPActionCompletion(items, "noop"); !found {
		t.Fatal("unavailable required bundle prevented fallback to active built-in actions")
	}
}

func TestLanguageServerDoesNotCompleteActionsInsideModifierPrefixes(t *testing.T) {
	registerLSPActionCompletionBundle()
	cases := []struct {
		name   string
		ending string
	}{
		{name: "unknown modifier", ending: "noop:time"},
		{name: "chained modifier", ending: "noop:auth:ti"},
		{name: "valued chained modifier", ending: "noop:timeout=5s:ti"},
		{name: "unknown chained modifier", ending: "noop:unknown:ti"},
		{name: "runtime-qualified action", ending: "runtime.noop:ti"},
		{name: "post-parenthetical modifier", ending: "noop():ti"},
		{name: "local pipeline modifier", ending: "pipeline.work:ti"},
		{name: "spaced assignment value", ending: "runtime.noop:timeout = ti"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			inv, err := newNativeInvocation(nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			source := "@require " + lspActionCompletionBundleID + "\n@pipeline work\n  " + testCase.ending
			items := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-modifier.nflow", source, len(source))
			if _, found := findLSPActionCompletion(items, "time.inspect"); found {
				t.Fatal("modifier prefix was treated as an action prefix")
			}
		})
	}
}

func TestLanguageServerSuppressesActionsOutsideActionPositions(t *testing.T) {
	registerLSPActionCompletionBundle()
	argumentSource := "@pipeline work\n  noop ( value: 1,  other: 2 )\n@end\n"
	arraySource := "@pipeline work\n  noop ( items: [1, 2,  3] )\n@end\n"
	parallelSource := "@pipeline work\n  parallel {\n    first: noop,\n    \n    second: noop,\n  }\n@end\n"
	projectionSource := "@pipeline work\n  -> {\n    \n  }\n@end\n"
	modifierSource := "@require " + lspActionCompletionBundleID + "\n@pipeline work\n  noop:ti\n@end\n"
	cases := []struct {
		name   string
		source string
		cursor int
	}{
		{
			name:   "line comment after arrow",
			source: "@pipeline work\n  noop -> # comment\n@end\n",
			cursor: len("@pipeline work\n  noop -> # comment"),
		},
		{
			name:   "empty action argument list",
			source: "@pipeline work\n  noop (  )\n@end\n",
			cursor: strings.Index("@pipeline work\n  noop (  )\n@end\n", "(  )") + 2,
		},
		{
			name:   "named action argument comma",
			source: argumentSource,
			cursor: strings.Index(argumentSource, ",  ") + 2,
		},
		{
			name:   "array comma",
			source: arraySource,
			cursor: strings.Index(arraySource, ",  ") + 2,
		},
		{
			name:   "parallel branch label",
			source: parallelSource,
			cursor: strings.Index(parallelSource, "    \n") + 4,
		},
		{
			name:   "blank projection line",
			source: projectionSource,
			cursor: strings.Index(projectionSource, "    \n") + 4,
		},
		{
			name:   "modifier prefix",
			source: modifierSource,
			cursor: len(modifierSource) - len("\n@end\n"),
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			inv, err := newNativeInvocation(nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			items := lspActionCompletionItems(t, inv, "file:///tmp/action-completion-context.nflow", testCase.source, testCase.cursor)
			if _, found := findLSPActionCompletion(items, "noop"); found {
				t.Fatal("action completions appeared outside an action position")
			}
			if _, found := findLSPActionCompletion(items, "tools.process"); found {
				t.Fatal("required action completion appeared outside an action position")
			}
			if testCase.name == "modifier prefix" {
				if _, found := findLSPActionCompletion(items, "time.inspect"); found {
					t.Fatal("modifier prefix was treated as an action prefix")
				}
			}
		})
	}
}

func lspActionCompletionItems(t *testing.T, inv *invocation, uri, source string, offset int) []lspActionCompletionItem {
	t.Helper()
	var items []lspActionCompletionItem
	err := inv.host.Run(t.Context(), func(ctx context.Context) error {
		server := newFlowLanguageServer(ctx, inv)
		server.documents[uri] = source
		server.documentVersion[uri] = 1
		response := server.completions(uri, source, lspPositionForByteOffset(source, offset), 1, "")
		encoded, err := json.Marshal(response)
		if err != nil {
			return err
		}
		var result struct {
			Items []lspActionCompletionItem `json:"items"`
		}
		if err := json.Unmarshal(encoded, &result); err != nil {
			return err
		}
		items = result.Items
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func findLSPActionCompletion(items []lspActionCompletionItem, label string) (lspActionCompletionItem, bool) {
	for _, item := range items {
		if item.Label == label && item.Kind == 3 {
			return item, true
		}
	}
	return lspActionCompletionItem{}, false
}
