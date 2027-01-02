package runner

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

// TestGeneratedAsMergeOutermostRegardlessOfOrder pins the generated
// path's ordering invariant: :as= declared before :retry and :cache
// still wraps outermost (deferred wrap after the modifier loop), so
// retry merges once on final success and the cache holds the inner
// result only — a cache hit merges into the caller's own payload.
func TestGeneratedAsMergeOutermostRegardlessOfOrder(t *testing.T) {
	t.Parallel()
	attempts := 0
	target := action.New("test.as_merge_retry", func(context.Context, any) (any, error) {
		attempts++
		if attempts < 3 {
			return nil, xerr.Unavailable("transient")
		}
		return "ok", nil
	}).Build()
	modified := NewGeneratedModifierAction(target, []GeneratedModifier{
		{Name: "as", StringValue: "decision"},
		{Name: "retry", IntValue: 5, RetryBackoff: "constant", RetryMinBackoffNanos: 1, RetryMaxBackoffNanos: 1},
	})
	got, err := modified.DoAny(t.Context(), map[string]any{"id": 7})
	if err != nil {
		t.Fatalf("generated :as=+:retry run: %v", err)
	}
	merged, ok := got.(map[string]any)
	if !ok || merged["decision"] != "ok" || merged["id"] != 7 {
		t.Fatalf("merged = %#v, want decision=ok id=7 (merged once on final success)", got)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	if meta := modified.Describe(); meta == nil || meta.Name != "test.as_merge_retry" {
		t.Fatalf("metadata = %#v, want inner action identity preserved (test.as_merge_retry)", meta)
	}
}

func TestGeneratedAsMergeDeclaredBeforeCacheDoesNotLeakKeys(t *testing.T) {
	t.Parallel()
	attempts := 0
	target := action.New("test.as_merge_cache", func(_ context.Context, req any) (any, error) {
		attempts++
		payload, ok := req.(map[string]any)
		if !ok {
			return nil, xerr.Validation("cache probe requires a map payload")
		}
		return payload["id"], nil
	}).Build()
	modified := NewGeneratedModifierAction(target, []GeneratedModifier{
		{Name: "as", StringValue: "decision"},
		{Name: "cache", DurationNanos: int64(time.Minute)},
	})
	first, err := modified.DoAny(t.Context(), map[string]any{"id": "one", "tag": "first"})
	if err != nil {
		t.Fatalf("first generated :as=+:cache run: %v", err)
	}
	second, err := modified.DoAny(t.Context(), map[string]any{"id": "one", "tag": "first"})
	if err != nil {
		t.Fatalf("second generated :as=+:cache run: %v", err)
	}
	secondMap, ok := second.(map[string]any)
	if !ok {
		t.Fatalf("second = %#v, want map payload", second)
	}
	if secondMap["decision"] != "one" || secondMap["tag"] != "first" {
		t.Fatalf("second = %#v, want decision=one with tag=first (cache hit re-merged)", secondMap)
	}
	// If the cache held the merged map, mutating this hit's result
	// would poison later hits; a fresh merge per call keeps them
	// independent.
	secondMap["decision"] = "poisoned"
	third, err := modified.DoAny(t.Context(), map[string]any{"id": "one", "tag": "first"})
	if err != nil {
		t.Fatalf("third generated :as=+:cache run: %v", err)
	}
	thirdMap, ok := third.(map[string]any)
	if !ok || thirdMap["decision"] != "one" {
		t.Fatalf("third = %#v, want decision=one (hit result is re-merged, not the cached merged map)", third)
	}
	if _, ok := first.(map[string]any)["tag"]; !ok {
		t.Fatalf("first = %#v, want tag present", first)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1 (repeat calls served from cache)", attempts)
	}
}

// TestGeneratedAsMergeNameValidation pins the single name-validation
// SSOT on the generated path: reserved words and whitespace-padded
// names are rejected identically to the source path (no trimming).
func TestGeneratedAsMergeNameValidation(t *testing.T) {
	t.Parallel()
	target := action.New("test.as_merge_name", func(context.Context, any) (any, error) {
		return "ok", nil
	}).Build()
	for _, tc := range []struct {
		name  string
		value string
		want  string
	}{
		{name: "reserved input", value: "input", want: "reserved"},
		{name: "leading whitespace", value: " decision", want: "invalid pipeline binding name"},
		{name: "trailing whitespace", value: "decision ", want: "invalid pipeline binding name"},
		{name: "empty", value: "", want: "invalid pipeline binding name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			modified := NewGeneratedModifierAction(target, []GeneratedModifier{
				{Name: "as", StringValue: tc.value},
			})
			_, err := modified.DoAny(t.Context(), map[string]any{"id": 1})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want diagnostic containing %q", err, tc.want)
			}
		})
	}
}
