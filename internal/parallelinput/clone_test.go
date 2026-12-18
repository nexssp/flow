package parallelinput

import (
	"reflect"
	"testing"
)

func requireCloneType[T any](t *testing.T, value any) T {
	t.Helper()
	typed, ok := reflect.TypeAssert[T](reflect.ValueOf(value))
	if !ok {
		t.Fatalf("value type = %T, want requested type", value)
	}
	return typed
}

func TestCloneRecursivelyCopiesTypedContainersAndCycles(t *testing.T) {
	type payload struct {
		Values []map[string]int
	}

	original := map[string]any{
		"payload": payload{Values: []map[string]int{{"count": 1}}},
		"nested":  []any{map[string]any{"status": "original"}},
	}
	original["self"] = original

	cloned := requireCloneType[map[string]any](t, Clone(original))
	clonedPayload := requireCloneType[payload](t, cloned["payload"])
	clonedPayload.Values[0]["count"] = 2
	clonedNested := requireCloneType[[]any](t, cloned["nested"])
	clonedItem := requireCloneType[map[string]any](t, clonedNested[0])
	clonedItem["status"] = "changed"
	clonedSelf := requireCloneType[map[string]any](t, cloned["self"])
	clonedSelf["cycle"] = "preserved"

	originalPayload := requireCloneType[payload](t, original["payload"])
	if got := originalPayload.Values[0]["count"]; got != 1 {
		t.Fatalf("original typed map value = %d, want 1", got)
	}
	originalNested := requireCloneType[[]any](t, original["nested"])
	originalItem := requireCloneType[map[string]any](t, originalNested[0])
	if got := originalItem["status"]; got != "original" {
		t.Fatalf("original nested slice value = %v, want original", got)
	}
	if _, exists := original["cycle"]; exists {
		t.Fatal("mutation through cloned cycle changed the original map")
	}
}
