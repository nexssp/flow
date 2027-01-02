package modifiers_core

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xtest/ktest"

	compiler "github.com/nexssp/flow/compiler"
)

func asMergeBuilt(t *testing.T, handler action.Fn[any, any]) action.AnyAction {
	t.Helper()
	modifier, ok := compiler.NewModifierTable(Modifiers()...).ByName("as")
	ktest.RequireCondition(t, ok, "as modifier is not registered")
	builder := action.New[any, any]("probe", handler)
	ktest.RequireNoError(t, modifier.Apply(builder, "decision"))
	return builder.Build()
}

func TestAsMergeMergesIntoPayloadCopy(t *testing.T) {
	t.Parallel()
	built := asMergeBuilt(t, func(_ context.Context, _ any) (any, error) {
		return "approved", nil
	})
	input := map[string]any{"id": 1, "text": "hi"}
	got, err := built.DoAny(t.Context(), input)
	ktest.RequireNoError(t, err)
	want := map[string]any{"id": 1, "text": "hi", "decision": "approved"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("merged = %#v, want %#v", got, want)
	}
	if _, mutated := input["decision"]; mutated {
		t.Fatalf("input payload mutated: %#v", input)
	}
}

func TestAsMergeOverwritesExistingKey(t *testing.T) {
	t.Parallel()
	built := asMergeBuilt(t, func(_ context.Context, _ any) (any, error) {
		return "fresh", nil
	})
	got, err := built.DoAny(t.Context(), map[string]any{"decision": "stale", "keep": true})
	ktest.RequireNoError(t, err)
	want := map[string]any{"decision": "fresh", "keep": true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("merged = %#v, want %#v", got, want)
	}
}

func TestAsMergeAnyResultType(t *testing.T) {
	t.Parallel()
	for name, result := range map[string]any{
		"scalar": "s",
		"slice":  []any{1, 2},
		"map":    map[string]any{"k": "v"},
		"nil":    nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			built := asMergeBuilt(t, func(_ context.Context, _ any) (any, error) {
				return result, nil
			})
			got, err := built.DoAny(t.Context(), map[string]any{"base": true})
			ktest.RequireNoError(t, err)
			merged, ok := got.(map[string]any)
			ktest.RequireCondition(t, ok, "merged payload is %T, want map", got)
			if !reflect.DeepEqual(merged["decision"], result) {
				t.Fatalf("decision = %#v, want %#v", merged["decision"], result)
			}
			if merged["base"] != true {
				t.Fatalf("base key lost: %#v", merged)
			}
		})
	}
}

func TestAsMergeErrorPropagatesWithoutMerge(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("boom")
	built := asMergeBuilt(t, func(_ context.Context, _ any) (any, error) {
		return nil, sentinel
	})
	got, err := built.DoAny(t.Context(), map[string]any{"id": 1})
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want sentinel propagated untouched", err)
	}
	if got != nil {
		t.Fatalf("result = %#v, want nil (no partial merge)", got)
	}
}

func TestAsMergeNonMapPayloadRejected(t *testing.T) {
	t.Parallel()
	built := asMergeBuilt(t, func(_ context.Context, _ any) (any, error) {
		return "typed-string", nil
	})
	_, err := built.DoAny(t.Context(), "typed-string")
	if err == nil || !strings.Contains(err.Error(), ":as=decision requires a map[string]any payload") {
		t.Fatalf("error = %v, want defensive :as= map-payload rejection", err)
	}
}

// TestAsMergeNonAnyMapPayloadRejected pins the no-conversion rule at
// runtime: a map[string]string payload is rejected by name, never
// converted into map[string]any.
func TestAsMergeNonAnyMapPayloadRejected(t *testing.T) {
	t.Parallel()
	built := asMergeBuilt(t, func(_ context.Context, _ any) (any, error) {
		return "ok", nil
	})
	_, err := built.DoAny(t.Context(), map[string]string{"id": "7"})
	if err == nil || !strings.Contains(err.Error(), ":as=decision requires a map[string]any payload, got map[string]string") {
		t.Fatalf("error = %v, want map[string]any requirement naming the got type", err)
	}
}

func TestAsMergeEmptyNameRejected(t *testing.T) {
	t.Parallel()
	modifier, ok := compiler.NewModifierTable(Modifiers()...).ByName("as")
	ktest.RequireCondition(t, ok, "as modifier is not registered")
	builder := action.New[any, any]("probe", func(_ context.Context, in any) (any, error) {
		return in, nil
	})
	if err := modifier.Apply(builder, ""); err == nil {
		t.Fatal("Apply with empty :as= name succeeded; want rejection")
	}
}

func TestAsMergeRetryMergesOnceOnFinalSuccess(t *testing.T) {
	t.Parallel()
	table := compiler.NewModifierTable(Modifiers()...)
	attempts := 0
	builder := action.New[any, any]("probe", func(_ context.Context, _ any) (any, error) {
		attempts++
		if attempts < 3 {
			return nil, xerr.Unavailable("transient")
		}
		return "ok", nil
	})
	retry, ok := table.ByName("retry")
	ktest.RequireCondition(t, ok, "retry modifier is not registered")
	ktest.RequireNoError(t, retry.Apply(builder, "5"))
	merge, ok := table.ByName("as")
	ktest.RequireCondition(t, ok, "as modifier is not registered")
	ktest.RequireNoError(t, merge.Apply(builder, "decision"))
	got, err := builder.Build().DoAny(t.Context(), map[string]any{"id": 7})
	ktest.RequireNoError(t, err)
	merged, ok := got.(map[string]any)
	ktest.RequireCondition(t, ok, "merged payload is %T, want map", got)
	if merged["decision"] != "ok" || merged["id"] != 7 {
		t.Fatalf("merged = %#v, want decision=ok id=7 (merged once on final success)", merged)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
}

// TestAsMergeDeclaredBeforeRetryStillOutermost pins the ordering
// invariant for the source path: even when :as= is applied BEFORE
// :retry, the merge wraps the retry (UseFirst prepends; Build
// composes backward), so it still runs once on the final success.
func TestAsMergeDeclaredBeforeRetryStillOutermost(t *testing.T) {
	t.Parallel()
	table := compiler.NewModifierTable(Modifiers()...)
	attempts := 0
	builder := action.New[any, any]("probe", func(_ context.Context, _ any) (any, error) {
		attempts++
		if attempts < 3 {
			return nil, xerr.Unavailable("transient")
		}
		return "ok", nil
	})
	merge, ok := table.ByName("as")
	ktest.RequireCondition(t, ok, "as modifier is not registered")
	ktest.RequireNoError(t, merge.Apply(builder, "decision"))
	retry, ok := table.ByName("retry")
	ktest.RequireCondition(t, ok, "retry modifier is not registered")
	ktest.RequireNoError(t, retry.Apply(builder, "5"))
	got, err := builder.Build().DoAny(t.Context(), map[string]any{"id": 7})
	ktest.RequireNoError(t, err)
	merged, ok := got.(map[string]any)
	ktest.RequireCondition(t, ok, "merged payload is %T, want map", got)
	if merged["decision"] != "ok" || merged["id"] != 7 {
		t.Fatalf("merged = %#v, want decision=ok id=7 (merge outermost despite declaration order)", merged)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
}

// TestAsMergeDeclaredBeforeCacheDoesNotLeakKeys pins the cache half
// of the ordering invariant: with :as= declared before :cache, the
// cache must hold the inner result only. The cache key hashes the
// whole request (requestkey.Default), so a hit needs the same
// payload; what must NOT happen is the cached value being the first
// call's MERGED map — on a hit the merge runs again against the
// current request, producing a fresh payload whose keys are the
// caller's, and mutating it must not corrupt the cached inner value.
func TestAsMergeDeclaredBeforeCacheDoesNotLeakKeys(t *testing.T) {
	t.Parallel()
	table := compiler.NewModifierTable(Modifiers()...)
	attempts := 0
	builder := action.New[any, any]("probe", func(_ context.Context, req any) (any, error) {
		attempts++
		payload, ok := req.(map[string]any)
		if !ok {
			return nil, xerr.Validation("cache probe requires a map payload")
		}
		return payload["id"], nil
	})
	merge, ok := table.ByName("as")
	ktest.RequireCondition(t, ok, "as modifier is not registered")
	ktest.RequireNoError(t, merge.Apply(builder, "decision"))
	cache, ok := table.ByName("cache")
	ktest.RequireCondition(t, ok, "cache modifier is not registered")
	ktest.RequireNoError(t, cache.Apply(builder, "60s"))
	built := builder.Build()

	request := map[string]any{"id": "one", "tag": "first"}
	first, err := built.DoAny(t.Context(), request)
	ktest.RequireNoError(t, err)
	second, err := built.DoAny(t.Context(), map[string]any{"id": "one", "tag": "first"})
	ktest.RequireNoError(t, err)
	firstMap, ok := first.(map[string]any)
	ktest.RequireCondition(t, ok, "first payload is %T, want map", first)
	secondMap, ok := second.(map[string]any)
	ktest.RequireCondition(t, ok, "second payload is %T, want map", second)
	if firstMap["decision"] != "one" || firstMap["tag"] != "first" {
		t.Fatalf("first = %#v, want decision=one with tag=first", firstMap)
	}
	if secondMap["decision"] != "one" || secondMap["tag"] != "first" {
		t.Fatalf("second = %#v, want decision=one with tag=first (cache hit re-merged)", secondMap)
	}
	// If the cache held the merged map, this mutation would poison
	// later hits; a fresh merge per call keeps hits independent.
	secondMap["decision"] = "poisoned"
	third, err := built.DoAny(t.Context(), map[string]any{"id": "one", "tag": "first"})
	ktest.RequireNoError(t, err)
	thirdMap, ok := third.(map[string]any)
	ktest.RequireCondition(t, ok, "third payload is %T, want map", third)
	if thirdMap["decision"] != "one" {
		t.Fatalf("third = %#v, want decision=one (hit result is re-merged, not the cached merged map)", thirdMap)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1 (repeat calls served from cache)", attempts)
	}
}
