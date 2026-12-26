package runner_test

import (
	"testing"

	"github.com/nexssp/flow/runner"
)

func TestGeneratedIfConditionEqualComparesNumbersByValue(t *testing.T) {
	if !runner.GeneratedIfConditionEqual(int64(5), float64(5)) {
		t.Fatal("int64(5) and float64(5) must be equal")
	}
	if runner.GeneratedIfConditionEqual(int64(5), float64(5.5)) {
		t.Fatal("int64(5) and float64(5.5) must differ")
	}
	if runner.GeneratedIfConditionEqual("5", 5) {
		t.Fatal("a string must not equal a number")
	}
}

func TestGeneratedIfConditionPathAcceptsStructAliases(t *testing.T) {
	type order struct {
		Active  bool
		OrderID string `json:"id"`
	}
	environment := map[string]any{"order": order{Active: true, OrderID: "A1"}}
	for member, want := range map[string]any{
		"Active": true, "active": true, "order_id": "A1", "id": "A1",
	} {
		got, err := runner.GeneratedIfConditionPath(environment, "order", member)
		if err != nil {
			t.Fatalf("%s: %v", member, err)
		}
		if got != want {
			t.Fatalf("%s = %v, want %v", member, got, want)
		}
	}
}
