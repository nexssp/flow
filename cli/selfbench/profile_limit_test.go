package selfbench

import (
	"testing"

	"github.com/nexssp/kernel/action"
)

func TestActionProfilerAggregatesRepeatedCallsWithoutRetainingSpans(t *testing.T) {
	profiler := NewActionProfiler()
	hook := profiler.Hook()
	profiler.Start()
	defer profiler.Stop()
	meta := &action.Meta{Name: "test.action"}
	for range 10_000 {
		ctx, err := hook.Before(t.Context(), nil, meta)
		if err != nil {
			t.Fatal(err)
		}
		hook.After(ctx, nil, nil, nil, meta)
	}
	if got := len(profiler.aggregates); got != 1 {
		t.Fatalf("retained aggregates = %d, want 1", got)
	}
	profiles := profiler.Snapshot()
	if len(profiles) != 1 || profiles[0].Calls != 10_000 {
		t.Fatalf("snapshot = %+v, want one action with 10000 calls", profiles)
	}
	if got := profiler.DroppedSpans(); got != 0 {
		t.Fatalf("dropped spans = %d, want 0", got)
	}
}
