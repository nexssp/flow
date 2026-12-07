package runner

import (
	"context"
	"fmt"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
)

func TestEnsureExecutionIdentityAddsDurableCountersOnlyWhenConfigured(t *testing.T) {
	for _, testCase := range []struct {
		name         string
		cfg          Config
		wantCounters bool
	}{
		{name: "no durable stores"},
		{name: "journal", cfg: Config{Journal: &FileJournal{}}, wantCounters: true},
		{name: "idempotency store", cfg: Config{IdempotencyStore: &FileJournal{}}, wantCounters: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			ctx, executionID, err := ensureExecutionIdentity(context.Background(), testCase.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if executionID == "" {
				t.Fatal("execution ID is empty")
			}
			_, hasCounters := durableCountersContextKey.From(ctx)
			if hasCounters != testCase.wantCounters {
				t.Fatalf("durable counters present = %v, want %v", hasCounters, testCase.wantCounters)
			}
		})
	}
}

func TestTopLevelDurableStepUsesSharedPolicyAndKey(t *testing.T) {
	journal := &FileJournal{}
	step, ok := topLevelDurableStep(journal, nil, "invoice.nflow", "main")
	if !ok || step != "flow|invoice.nflow|main" {
		t.Fatalf("top-level durable step = %q, %v", step, ok)
	}
	if _, ok := topLevelDurableStep(nil, nil, "invoice.nflow", "main"); ok {
		t.Fatal("durable step enabled without a journal")
	}
}

func TestRunnerStepMiddlewareHandlesManyDurableOrdinals(t *testing.T) {
	journal, err := NewFileJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	var calls int
	next := action.Fn[any, any](func(_ context.Context, req any) (any, error) {
		calls++
		return fmt.Sprintf("call-%v", req), nil
	})
	handler := runnerStepMiddleware(journal, "source:1:1|test.action")(next)
	ctx := xctx.WithExecutionID(t.Context(), "ordinal-cache-test")
	ctx, _, err = ensureExecutionIdentity(ctx, Config{Journal: journal})
	if err != nil {
		t.Fatal(err)
	}
	for ordinal := range 64 {
		got, err := handler(ctx, ordinal)
		if want := fmt.Sprintf("call-%d", ordinal); err != nil || got != want {
			t.Fatalf("invocation %d = %v, %v", ordinal, got, err)
		}
	}
	if calls != 64 {
		t.Fatalf("next invoked %d times, want 64", calls)
	}
	for ordinal := range 64 {
		key := fmt.Sprintf("source:1:1|test.action#%d", ordinal)
		if _, found, err := journal.GetStep(ctx, "ordinal-cache-test", key); err != nil || !found {
			t.Fatalf("durable record %q = found %v, err %v", key, found, err)
		}
	}
}
