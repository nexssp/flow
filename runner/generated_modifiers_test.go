package runner

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

func TestNewGeneratedModifierActionAppliesKernelMetadataAndPolicies(t *testing.T) {
	t.Parallel()
	target := action.New("test.original", func(context.Context, any) (any, error) {
		return "ok", nil
	}).Build()
	modified := NewGeneratedModifierAction(target, []GeneratedModifier{
		{Name: "name", StringValue: "test.renamed"},
		{Name: "description", StringValue: "renamed action"},
		{Name: "tag", StringValues: []string{"alpha", "beta"}},
		{Name: "scope", StringValue: "public"},
		{Name: "status", IntValue: 201},
		{Name: "read_only"},
		{Name: "audit"},
		{Name: "debug"},
		{Name: "deprecated"},
		{Name: "timeout", DurationNanos: int64(time.Second)},
		{Name: "retry", IntValue: 2},
		{Name: "concurrency", Int32Value: 3},
		{Name: "cache", DurationNanos: int64(2 * time.Second)},
		{Name: "coalesce"},
		{Name: "dedup"},
		{Name: "idempotent"},
		{Name: "rate_limit", IntValue: 10},
		{Name: "auth"},
		{Name: "role", StringValues: []string{"admin"}},
		{Name: "perm", StringValues: []string{"write"}},
		{Name: "feature", StringValues: []string{"flag"}},
	})
	meta := modified.Describe()
	if meta == nil {
		t.Fatal("modified action has no metadata")
	}
	if meta.Name != "test.renamed" || meta.Description != "renamed action" || meta.Scope != action.ScopePublic || meta.SuccessStatus != 201 {
		t.Fatalf("metadata = %#v, want renamed action with description, public scope, and status 201", meta)
	}
	for _, wantTag := range []string{"alpha", "beta", "read_only", "audit", "debug", "deprecated"} {
		if !slices.Contains(meta.Tags, wantTag) {
			t.Fatalf("tags = %#v, missing %q", meta.Tags, wantTag)
		}
	}
	if meta.Timeout != time.Second || meta.RetryMax != 2 || meta.ConcurrencyLimit != 3 || meta.CacheTTL != 2*time.Second {
		t.Fatalf("policy metadata = timeout %s retry %d concurrency %d cache %s", meta.Timeout, meta.RetryMax, meta.ConcurrencyLimit, meta.CacheTTL)
	}
	if !meta.Coalesced || !meta.Deduplicated || !meta.Idempotency.Enabled || meta.RateLimit == "" {
		t.Fatalf("policy metadata = %#v, want coalesce, dedup, idempotency, and rate limit", meta)
	}
	if !meta.RequiresAuth || !slices.Equal(meta.RequiredRoles, []string{"admin"}) || !slices.Equal(meta.RequiredPermissions, []string{"write"}) || !slices.Equal(meta.RequiredFeatures, []string{"flag"}) {
		t.Fatalf("authorization metadata = %#v", meta)
	}
}

func TestGeneratedCircuitBreakerModifierRunsWithGraphRegistry(t *testing.T) {
	t.Parallel()
	called := false
	target := action.New("test.breaker", func(context.Context, any) (any, error) {
		called = true
		return "ok", nil
	}).Build()
	registry := action.NewCircuitBreakerRegistry()
	modified := NewGeneratedModifierActionWithRegistry(target, []GeneratedModifier{{
		Name: "circuit_breaker", StringValue: "test-shared",
	}}, registry)
	got, err := modified.DoAny(t.Context(), nil)
	if err != nil || got != "ok" || !called {
		t.Fatalf("generated breaker run = (%v, %v), target called=%t", got, err, called)
	}
}

func TestGeneratedRetryModifierUsesConfiguredPolicy(t *testing.T) {
	t.Parallel()
	attempts := 0
	target := action.New("test.retry_configured", func(context.Context, any) (any, error) {
		attempts++
		if attempts == 1 {
			return nil, xerr.Validation("not a transient failure")
		}
		return "ok", nil
	}).Build()
	modified := NewGeneratedModifierAction(target, []GeneratedModifier{{
		Name:                 "retry",
		IntValue:             1,
		RetryBackoff:         "constant",
		RetryMinBackoffNanos: int64(time.Nanosecond),
		RetryMaxBackoffNanos: int64(time.Nanosecond),
		RetryAll:             true,
	}})
	got, err := modified.DoAny(t.Context(), nil)
	if err != nil || got != "ok" || attempts != 2 {
		t.Fatalf("generated configured retry run = (%v, %v), attempts=%d; want two attempts", got, err, attempts)
	}
}

func TestGeneratedCircuitBreakerModifierUsesConfiguredThreshold(t *testing.T) {
	t.Parallel()
	calls := 0
	target := action.New("test.breaker_threshold", func(context.Context, any) (any, error) {
		calls++
		return nil, xerr.Unavailable("temporary failure")
	}).Build()
	registry := action.NewCircuitBreakerRegistry()
	modified := NewGeneratedModifierActionWithRegistry(target, []GeneratedModifier{{
		Name:                     "circuit_breaker",
		StringValue:              "configured-threshold",
		CircuitFailureThreshold:  1,
		CircuitResetTimeoutNanos: int64(time.Minute),
	}}, registry)
	if _, err := modified.DoAny(t.Context(), nil); err == nil {
		t.Fatal("first circuit breaker run unexpectedly succeeded")
	}
	if _, err := modified.DoAny(t.Context(), nil); err == nil {
		t.Fatal("open circuit breaker run unexpectedly succeeded")
	}
	if calls != 1 {
		t.Fatalf("target calls = %d, want 1: configured breaker threshold should open after the first failure", calls)
	}
}
