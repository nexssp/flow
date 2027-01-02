package flowruntime

import (
	"reflect"
	"strings"
	"testing"
)

type selectionTestCharge struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	SecretExtra string `json:"secret_extra"`
	CustomerID  string `json:"customer_id"`
	AmountCents int    `json:"amount_cents"`
}

func TestSelectionPlanApplyStructIndexes(t *testing.T) {
	t.Parallel()
	plan := &SelectionPlan{
		StructType: reflect.TypeFor[selectionTestCharge](),
		Fields: []SelectionFieldPlan{
			{New: "payment_id", Old: "id", Index: []int{0}},
			{New: "status", Old: "status", Index: []int{1}},
		},
	}
	got, err := plan.Apply(selectionTestCharge{ID: "p1", Status: "ok", SecretExtra: "x"})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	want := map[string]any{"payment_id": "p1", "status": "ok"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Apply = %#v, want %#v", got, want)
	}
}

func TestSelectionPlanApplyMapMissingFieldNamesField(t *testing.T) {
	t.Parallel()
	plan := &SelectionPlan{Fields: []SelectionFieldPlan{{New: "customer_id", Old: "customer_id"}}}
	_, err := plan.Apply(map[string]any{"id": "p1", "status": "ok"})
	if err == nil || !strings.Contains(err.Error(), `"customer_id"`) {
		t.Fatalf("Apply error = %v, want it to name customer_id", err)
	}
}

func TestSelectionPlanApplyDynamicStructByJSONName(t *testing.T) {
	t.Parallel()
	plan := &SelectionPlan{Fields: []SelectionFieldPlan{{New: "payment_id", Old: "id"}}}
	got, err := plan.Apply(selectionTestCharge{ID: "p9", Status: "ok"})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if want := map[string]any{"payment_id": "p9"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Apply = %#v, want %#v", got, want)
	}
}

func TestSelectionPlanApplyIndexMismatchIsErrorNotPanic(t *testing.T) {
	t.Parallel()
	plan := &SelectionPlan{Fields: []SelectionFieldPlan{{New: "x", Old: "id", Index: []int{99}}}}
	if _, err := plan.Apply(selectionTestCharge{ID: "p1"}); err == nil {
		t.Fatal("Apply with out-of-range index succeeded; want error")
	}
}

type selectionTestOtherCharge struct {
	SecretExtra string `json:"secret_extra"`
	Status      string `json:"status"`
	ID          string `json:"id"`
}

type selectionTestEmbeddedBase struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type selectionTestEmbeddedCharge struct {
	selectionTestEmbeddedBase
	SecretExtra string `json:"secret_extra"`
}

// TestSelectionPlanApplyMismatchedStructNeverReadsWrongField pins review
// item #1: an index-only (generated) plan must not silently read a
// differently-named field of an unrelated struct at the same index.
func TestSelectionPlanApplyMismatchedStructNeverReadsWrongField(t *testing.T) {
	t.Parallel()
	plan := &SelectionPlan{Fields: []SelectionFieldPlan{
		{New: "payment_id", Old: "id", Index: []int{0}},
	}}
	_, err := plan.Apply(selectionTestOtherCharge{SecretExtra: "LEAK", Status: "ok", ID: "p1"})
	if err == nil {
		t.Fatal("Apply on mismatched struct succeeded; want leaf-name verification error")
	}
	// Layout drift gets its own diagnostic: it must never claim the field
	// "does not exist" while the field is present under another index.
	if !strings.Contains(err.Error(), "struct layout mismatch") || !strings.Contains(err.Error(), `"id"`) || !strings.Contains(err.Error(), `"secret_extra"`) {
		t.Fatalf("error = %v, want layout-mismatch naming expected id and landed secret_extra", err)
	}
}

func TestSelectionPlanApplyEmbeddedStructDynamic(t *testing.T) {
	t.Parallel()
	plan := &SelectionPlan{Fields: []SelectionFieldPlan{{New: "payment_id", Old: "id"}}}
	got, err := plan.Apply(selectionTestEmbeddedCharge{
		selectionTestEmbeddedBase: selectionTestEmbeddedBase{ID: "p7", Status: "ok"}, //nolint:modernize // explicit type documents the embedded field
		SecretExtra:               "x",
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if want := map[string]any{"payment_id": "p7"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Apply = %#v, want %#v", got, want)
	}
}

func TestSelectionPlanApplyTypedMapAndOptional(t *testing.T) {
	t.Parallel()
	plan := &SelectionPlan{Fields: []SelectionFieldPlan{
		{New: "status", Old: "status"},
		{New: "note", Old: "note", Optional: true},
	}}
	got, err := plan.Apply(map[string]string{"status": "ok"})
	if err != nil {
		t.Fatalf("Apply typed map: %v", err)
	}
	if want := map[string]any{"status": "ok"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Apply = %#v, want %#v (optional key omitted)", got, want)
	}
	required := &SelectionPlan{Fields: []SelectionFieldPlan{{New: "note", Old: "note"}}}
	if _, err := required.Apply(map[string]string{"status": "ok"}); err == nil {
		t.Fatal("Apply with missing required field succeeded; want error")
	}
}

type selectionTestUnexportedBase struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type selectionTestUnexportedCharge struct {
	selectionTestUnexportedBase
	SecretExtra string `json:"secret_extra"`
}

// TestSelectionPlanApplyUnexportedEmbeddedIndexed pins round-2 bug 1: an
// index path through an unexported anonymous embedded struct ([0,0]) must
// be traversable on intermediate steps; only the leaf must be exported.
func TestSelectionPlanApplyUnexportedEmbeddedIndexed(t *testing.T) {
	t.Parallel()
	plan := &SelectionPlan{Fields: []SelectionFieldPlan{
		{New: "payment_id", Old: "id", Index: []int{0, 0}},
		{New: "status", Old: "status", Index: []int{0, 1}},
	}}
	got, err := plan.Apply(selectionTestUnexportedCharge{
		selectionTestUnexportedBase: selectionTestUnexportedBase{ID: "p7", Status: "ok"}, //nolint:modernize // explicit type documents the embedded field
		SecretExtra:                 "x",
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if want := map[string]any{"payment_id": "p7", "status": "ok"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Apply = %#v, want %#v", got, want)
	}
}

// Exported so the tagged embedded field is a visible named field
// (encoding/json skips unexported tagged anonymous structs entirely).
type SelectionTestTaggedInner struct {
	ID string `json:"id"`
}

type selectionTestTaggedOuter struct {
	SelectionTestTaggedInner `json:"inner"`
	Status                   string `json:"status"`
}

// TestSelectionPlanApplyTaggedEmbeddedIsNamedField pins round-2 bug 2:
// an embedded struct with an explicit JSON name is a named field, not
// promoted — its inner fields are not selectable at top level.
func TestSelectionPlanApplyTaggedEmbeddedIsNamedField(t *testing.T) {
	t.Parallel()
	outer := selectionTestTaggedOuter{SelectionTestTaggedInner: SelectionTestTaggedInner{ID: "p7"}, Status: "ok"} //nolint:modernize // explicit embedded type
	promoted := &SelectionPlan{Fields: []SelectionFieldPlan{{New: "payment_id", Old: "id"}}}
	if _, err := promoted.Apply(outer); err == nil {
		t.Fatal("Apply selecting promoted id from tagged embedded struct succeeded; want missing-field error")
	}
	named := &SelectionPlan{Fields: []SelectionFieldPlan{{New: "inner", Old: "inner"}}}
	got, err := named.Apply(outer)
	if err != nil {
		t.Fatalf("Apply named embedded field: %v", err)
	}
	want := map[string]any{"inner": SelectionTestTaggedInner{ID: "p7"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Apply = %#v, want %#v", got, want)
	}
}

type selectionTestEmptyNameOuter struct {
	SelectionTestTaggedInner `json:",omitempty"` //nolint:modernize // tag shape under test
}

// TestSelectionPlanApplyEmptyTagNameEmbeddedPromotes pins the bonus edge:
// json:",omitempty" (empty name) promotes like an untagged embedded
// struct and counts as untagged for conflict resolution.
func TestSelectionPlanApplyEmptyTagNameEmbeddedPromotes(t *testing.T) {
	t.Parallel()
	plan := &SelectionPlan{Fields: []SelectionFieldPlan{{New: "payment_id", Old: "id"}}}
	got, err := plan.Apply(selectionTestEmptyNameOuter{SelectionTestTaggedInner: SelectionTestTaggedInner{ID: "p7"}}) //nolint:modernize // explicit embedded type
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if want := map[string]any{"payment_id": "p7"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Apply = %#v, want %#v", got, want)
	}
}

type selectionTestEmbeddedInt int

type selectionTestWithEmbeddedInt struct {
	selectionTestEmbeddedInt
	ID     string `json:"id"`
	Status string `json:"status"`
}

// TestSelectionPlanApplyUnexportedAnonymousNonStructExcluded pins round-3
// bug: an unexported anonymous non-struct (embedded myInt) is not a
// JSON-visible candidate — it must not appear in available-field lists,
// and selection on sibling fields still works.
func TestSelectionPlanApplyUnexportedAnonymousNonStructExcluded(t *testing.T) {
	t.Parallel()
	value := selectionTestWithEmbeddedInt{selectionTestEmbeddedInt: 42, ID: "p7", Status: "ok"}
	plan := &SelectionPlan{Fields: []SelectionFieldPlan{{New: "payment_id", Old: "id"}}}
	got, err := plan.Apply(value)
	if err != nil {
		t.Fatalf("Apply selecting id: %v", err)
	}
	if want := map[string]any{"payment_id": "p7"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Apply = %#v, want %#v", got, want)
	}
	missing := &SelectionPlan{Fields: []SelectionFieldPlan{{New: "customer_id", Old: "customer_id"}}}
	_, err = missing.Apply(value)
	if err == nil {
		t.Fatal("Apply with missing field succeeded; want error")
	}
	if strings.Contains(err.Error(), "selectionTestEmbeddedInt") {
		t.Fatalf("available list leaks unexported embedded name: %v", err)
	}
	if !strings.Contains(err.Error(), `"id"`) {
		t.Fatalf("error = %v, want available list to include exported id", err)
	}
}
