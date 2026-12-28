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

func TestCloneCopiesPointersAndIgnoresSpareSliceCapacity(t *testing.T) {
	type node struct {
		Value int
		Next  *node
	}
	originalNode := &node{Value: 1}
	originalNode.Next = originalNode

	originalSlice := make([]int, 2, 8)
	originalSlice[0], originalSlice[1] = 10, 20
	originalSlice = append(originalSlice[:2], 99)[:2]
	clonedSlice := requireCloneType[[]int](t, Clone(originalSlice))
	if len(clonedSlice) != len(originalSlice) || cap(clonedSlice) != len(originalSlice) {
		t.Fatalf("cloned slice len/cap = %d/%d, want %d/%d", len(clonedSlice), cap(clonedSlice), len(originalSlice), len(originalSlice))
	}
	clonedSlice[0] = 100
	if originalSlice[0] != 10 {
		t.Fatal("mutating cloned slice changed original backing array")
	}

	clonedNode := requireCloneType[*node](t, Clone(originalNode))
	if clonedNode == originalNode {
		t.Fatal("Clone returned the original pointer")
	}
	if clonedNode.Next != clonedNode {
		t.Fatal("Clone did not preserve pointer cycle within the copied graph")
	}
	clonedNode.Value = 2
	if originalNode.Value != 1 {
		t.Fatal("mutating cloned pointed-to value changed original")
	}
}
