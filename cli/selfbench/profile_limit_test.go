package selfbench

import (
	"context"
	"testing"

	"github.com/nexssp/kernel/action"
)

func TestActionProfilerSpanLimitDropsWithoutOverwritingParent(t *testing.T) {
	profiler := NewActionProfiler()
	profiler.maxSpans = 1
	hook := profiler.Hook()
	profiler.Start()
	defer profiler.Stop()

	meta := &action.Meta{Name: "test.action"}
	parentCtx, err := hook.Before(t.Context(), nil, meta)
	if err != nil {
		t.Fatal(err)
	}
	childCtx, err := hook.Before(parentCtx, nil, meta)
	if err != nil {
		t.Fatal(err)
	}
	hook.After(childCtx, nil, nil, context.DeadlineExceeded, meta)
	hook.After(parentCtx, nil, nil, nil, meta)

	if got := len(profiler.spans); got != 1 {
		t.Fatalf("retained spans = %d, want 1", got)
	}
	if got := profiler.DroppedSpans(); got != 1 {
		t.Fatalf("dropped spans = %d, want 1", got)
	}
	if profiler.spans[0].err {
		t.Fatal("dropped child error was written to its parent span")
	}
}
