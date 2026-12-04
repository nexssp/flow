package runner

import (
	"slices"
	"testing"
)

func TestAppendObserverHistoryHandlesNonPositiveCapacity(t *testing.T) {
	for _, capacity := range []int{0, -1} {
		history := observerHistory[string]{values: []string{"existing"}}
		got, dropped := appendObserverHistory(history, "next", capacity)
		if !dropped {
			t.Errorf("capacity %d: dropped = false, want true", capacity)
		}
		if len(got.values) != 1 || got.values[0] != "existing" {
			t.Errorf("capacity %d: history = %#v, want the original entry", capacity, got.values)
		}
	}
}

func TestAppendObserverHistorySnapshotBeforeWrap(t *testing.T) {
	var history observerHistory[int]
	history, _ = appendObserverHistory(history, 10, 5)
	history, _ = appendObserverHistory(history, 20, 5)

	got := history.snapshot()
	want := []int{10, 20}
	if !slices.Equal(got, want) {
		t.Fatalf("snapshot = %#v, want %#v", got, want)
	}
}

func TestAppendObserverHistoryPreservesOldestToNewestOrderAfterWrap(t *testing.T) {
	var history observerHistory[int]
	for value := 1; value <= 8; value++ {
		var dropped bool
		history, dropped = appendObserverHistory(history, value, 3)
		if wantDropped := value > 3; dropped != wantDropped {
			t.Errorf("append %d: dropped = %t, want %t", value, dropped, wantDropped)
		}
	}

	got := history.snapshot()
	want := []int{6, 7, 8}
	if len(got) != len(want) {
		t.Fatalf("snapshot = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("snapshot[%d] = %d, want %d", i, got[i], want[i])
		}
	}

	got[0] = 0
	if snapshot := history.snapshot(); snapshot[0] != 6 {
		t.Errorf("mutating snapshot changed retained history: %#v", snapshot)
	}
}
