package compiler

import (
	"context"
	"iter"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"
)

type contractTestRequest struct {
	Action     string  `json:"action"`
	Iterations int     `json:"iterations"`
	Tolerance  float64 `json:"tolerance"`
	Enabled    bool    `json:"enabled"`
}

func contractTestBundle(fields []ArgFieldSpec) Bundle {
	return Bundle{
		ID: "contract_test",
		Libraries: []action.Library{{Name: "contract_test", Actions: []action.AnyAction{
			action.New("contract_test.run", func(_ context.Context, _ contractTestRequest) (string, error) {
				return "", nil
			}).Build(),
		}}},
		ArgSchemas: map[string][]ArgFieldSpec{"contract_test.run": fields},
	}
}

func TestBundleArgumentSchemasValidateRequestFields(t *testing.T) {
	t.Parallel()
	valid := contractTestBundle([]ArgFieldSpec{
		{Name: "action", Kind: ArgString},
		{Name: "iterations", Kind: ArgInt},
		{Name: "tolerance", Kind: ArgFloat},
		{Name: "enabled", Kind: ArgBool},
	})
	if _, err := BundleArgumentSchemas(valid); err != nil {
		t.Fatalf("valid argument schemas rejected: %v", err)
	}

	typo := contractTestBundle([]ArgFieldSpec{{Name: "iteration", Kind: ArgInt}})
	if _, err := BundleArgumentSchemas(typo); err == nil || !strings.Contains(err.Error(), "not a field") {
		t.Fatalf("typo error = %v, want missing field error", err)
	}

	wrongKind := contractTestBundle([]ArgFieldSpec{{Name: "tolerance", Kind: ArgInt}})
	if _, err := BundleArgumentSchemas(wrongKind); err == nil || !strings.Contains(err.Error(), "has kind integer") {
		t.Fatalf("wrong-kind error = %v, want kind mismatch", err)
	}

	duplicate := contractTestBundle([]ArgFieldSpec{{Name: "action", Kind: ArgString}, {Name: "action", Kind: ArgString}})
	if _, err := BundleArgumentSchemas(duplicate); err == nil || !strings.Contains(err.Error(), "declares field") {
		t.Fatalf("duplicate-field error = %v, want duplicate error", err)
	}

	invalidKind := contractTestBundle([]ArgFieldSpec{{Name: "action", Kind: ArgKind(255)}})
	if _, err := BundleArgumentSchemas(invalidKind); err == nil || !strings.Contains(err.Error(), "invalid kind") {
		t.Fatalf("invalid-kind error = %v, want kind range error", err)
	}
}

func TestRuntimeBundleArgumentSchemasValidateRequestFields(t *testing.T) {
	t.Parallel()
	bundle := contractTestBundle([]ArgFieldSpec{{Name: "iterations", Kind: ArgInt}})
	runtimeBundle := RuntimeBundle{ID: bundle.ID, Libraries: bundle.Libraries, ArgSchemas: bundle.ArgSchemas}
	if err := ValidateRuntimeBundleArgumentSchemas(runtimeBundle); err != nil {
		t.Fatalf("valid runtime argument schema rejected: %v", err)
	}
	runtimeBundle.ArgSchemas = map[string][]ArgFieldSpec{
		bundle.ID + ".run": {{Name: "iteration", Kind: ArgInt}},
	}
	if err := ValidateRuntimeBundleArgumentSchemas(runtimeBundle); err == nil || !strings.Contains(err.Error(), "not a field") {
		t.Fatalf("runtime typo error = %v, want missing field error", err)
	}
}

func TestDeriveArgSchemasFromTypedRequestStruct(t *testing.T) {
	t.Parallel()
	actionValue := action.New("contract_test.run", func(_ context.Context, _ contractTestRequest) (string, error) {
		return "", nil
	}).Build()
	derived := DeriveArgSchemas(actionValue)
	want := []ArgFieldSpec{
		{Name: "action", Kind: ArgString},
		{Name: "iterations", Kind: ArgInt},
		{Name: "tolerance", Kind: ArgFloat},
		{Name: "enabled", Kind: ArgBool},
	}
	if !reflect.DeepEqual(derived["contract_test.run"], want) {
		t.Fatalf("derived contracts = %#v, want %#v", derived["contract_test.run"], want)
	}
	dynamic := action.New("contract_test.dynamic", func(_ context.Context, _ map[string]any) (string, error) {
		return "", nil
	}).Build()
	if _, exists := DeriveArgSchemas(dynamic)["contract_test.dynamic"]; exists {
		t.Fatal("map request unexpectedly produced scalar contracts")
	}
}

func TestBundleArgumentSchemasValidateStreamRequestFields(t *testing.T) {
	t.Parallel()
	stream := action.NewStream("contract_test.ticks", func(_ context.Context, _ contractTestRequest) (iter.Seq2[int, error], error) {
		return nil, nil
	})
	bundle := Bundle{
		ID: "contract_test",
		Libraries: []action.Library{{
			Name:    "contract_test",
			Sources: []action.AnyStreamAction{stream},
		}},
		ArgSchemas: map[string][]ArgFieldSpec{
			"contract_test.ticks": {{Name: "iterations", Kind: ArgInt}},
		},
	}
	if _, err := BundleArgumentSchemas(bundle); err != nil {
		t.Fatalf("valid stream argument schema rejected: %v", err)
	}
	bundle.ArgSchemas["contract_test.ticks"] = []ArgFieldSpec{{Name: "missing", Kind: ArgInt}}
	if _, err := BundleArgumentSchemas(bundle); err == nil || !strings.Contains(err.Error(), "not a field") {
		t.Fatalf("stream typo error = %v, want missing field error", err)
	}
}
