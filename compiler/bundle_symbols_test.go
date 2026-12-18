package compiler

import (
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func TestBundle_SymbolsAreScopedToCompileOptions(t *testing.T) {
	const namespace = "bstest_build_scoped"
	ReplaceNamespace(SymbolNamespace{Name: namespace, Symbols: map[string]any{"answer": "global"}})

	bundle := Bundle{
		ID: "bstest_bundle",
		Symbols: []SymbolNamespace{{
			Name:    namespace,
			Symbols: map[string]any{"answer": 42},
		}},
	}
	options, err := BundleConfigChecked(bundle)
	ktest.RequireNoError(t, err)
	bundle.Symbols[0].Symbols["answer"] = 99

	ctx := applyConfigToCtx(t.Context(), applyCompileOptions(options))
	value, ok := lookupSymbolValue(ctx, namespace+".answer")
	ktest.RequireCondition(t, ok, "bundle symbol was not available in its build context")
	ktest.RequireEqual(t, value, 42)

	globalValue, ok := LookupSymbol(namespace, "answer")
	ktest.RequireCondition(t, ok, "existing global namespace disappeared")
	ktest.RequireEqual(t, globalValue, "global")
}

func TestBundleConfigCheckedRejectsSameConfigNamespaceCollisionAtomically(t *testing.T) {
	t.Parallel()
	_, err := BundleConfigChecked(
		Bundle{
			ID: "a08_same_first",
			Symbols: []SymbolNamespace{
				{Name: "a08_same_shared", Symbols: map[string]any{"value": "first"}},
				{Name: "a08_same_first_only", Symbols: map[string]any{"value": "first"}},
			},
		},
		Bundle{
			ID:      "a08_same_second",
			Symbols: []SymbolNamespace{{Name: "a08_same_shared", Symbols: map[string]any{"value": "second"}}},
		},
	)
	ktest.RequireErrorContains(t, err, `duplicate symbol namespace "a08_same_shared"`)
	for _, namespace := range []string{"a08_same_shared", "a08_same_first_only"} {
		if _, ok := LookupSymbol(namespace, "value"); ok {
			t.Fatalf("namespace %q was registered despite config collision", namespace)
		}
	}
}

func TestBundleConfigCheckedAllowsSameNamespaceAcrossSeparateConfigs(t *testing.T) {
	const namespace = "a08_separate_shared"
	firstOptions, err := BundleConfigChecked(Bundle{
		ID:      "a08_separate_first",
		Symbols: []SymbolNamespace{{Name: namespace, Symbols: map[string]any{"value": "first"}}},
	})
	ktest.RequireNoError(t, err)
	secondOptions, err := BundleConfigChecked(Bundle{
		ID:      "a08_separate_second",
		Symbols: []SymbolNamespace{{Name: namespace, Symbols: map[string]any{"value": "second"}}},
	})
	ktest.RequireNoError(t, err)

	firstCtx := applyConfigToCtx(t.Context(), applyCompileOptions(firstOptions))
	secondCtx := applyConfigToCtx(t.Context(), applyCompileOptions(secondOptions))
	firstValue, ok := lookupSymbolValue(firstCtx, namespace+".value")
	ktest.RequireCondition(t, ok, "first build symbol was not available")
	ktest.RequireEqual(t, firstValue, "first")
	secondValue, ok := lookupSymbolValue(secondCtx, namespace+".value")
	ktest.RequireCondition(t, ok, "second build symbol was not available")
	ktest.RequireEqual(t, secondValue, "second")
	if _, ok := LookupSymbol(namespace, "value"); ok {
		t.Fatal("bundle symbols mutated the process-global registry")
	}
}

func TestValidateBundle_RejectsEmptyNamespaceName(t *testing.T) {
	err := ValidateBundle(Bundle{
		ID:      "x",
		Symbols: []SymbolNamespace{{Name: "", Symbols: map[string]any{"a": 1}}},
	})
	ktest.RequireErrorContains(t, err, "empty name")
}

func TestValidateBundle_RejectsEmptyNamespaceSymbols(t *testing.T) {
	err := ValidateBundle(Bundle{
		ID:      "x",
		Symbols: []SymbolNamespace{{Name: "ns"}},
	})
	ktest.RequireErrorContains(t, err, "has no symbols")
}

func TestValidateBundle_RejectsDuplicateNamespace(t *testing.T) {
	err := ValidateBundle(Bundle{
		ID: "x",
		Symbols: []SymbolNamespace{
			{Name: "ns", Symbols: map[string]any{"a": 1}},
			{Name: "ns", Symbols: map[string]any{"b": 2}},
		},
	})
	ktest.RequireErrorContains(t, err, "duplicate symbol namespace")
}
