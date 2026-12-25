package compiler_test

import (
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
)

// uniqueID returns a name unlikely to collide with another test's
// registration. The bundle registry is process-global, so tests that
// call Register must not use generic names — t.Name() is unique per
// test and survives -run filters.
func uniqueID(t *testing.T) string {
	t.Helper()
	return "test_" + t.Name()
}

func TestRegister_Lookup(t *testing.T) {
	id := uniqueID(t)

	called := false
	compiler.Register(id, func(_ map[string]string) compiler.Bundle {
		called = true
		return compiler.Bundle{ID: id}
	})

	factory, ok := compiler.Lookup(id)
	ktest.RequireTrue(t, ok)
	ktest.RequireNotNil(t, factory)

	b := factory(nil)
	ktest.RequireTrue(t, called)
	ktest.RequireEqual(t, b.ID, id)
}

func TestRegisterRuntime_LookupProjectsRuntimeFields(t *testing.T) {
	id := uniqueID(t)
	compiler.RegisterRuntime(id, func(map[string]string) compiler.RuntimeBundle {
		return compiler.RuntimeBundle{
			ID:        id,
			Libraries: []action.Library{{Name: id}},
			ArgSchemas: map[string][]compiler.ArgFieldSpec{
				id + ".run": {{Name: "value", Kind: compiler.ArgString}},
			},
			PipelineWrappers: []compiler.PipelineWrapFunc{func(_ map[string]any, inner action.AnyAction) (action.AnyAction, error) {
				return inner, nil
			}},
		}
	})

	factory, ok := compiler.Lookup(id)
	ktest.RequireTrue(t, ok)
	bundle := factory(nil)
	ktest.RequireEqual(t, bundle.ID, id)
	ktest.RequireLen(t, bundle.Libraries, 1)
	ktest.RequireLen(t, bundle.ArgSchemas[id+".run"], 1)
	ktest.RequireNotNil(t, bundle.WrapPipeline)
}

func TestRegisterRuntime_RegisteredBundles(t *testing.T) {
	id := uniqueID(t)
	compiler.RegisterRuntime(id, func(map[string]string) compiler.RuntimeBundle {
		return compiler.RuntimeBundle{ID: id}
	})

	for _, bundle := range compiler.RegisteredBundles() {
		if bundle.ID == id {
			return
		}
	}
	t.Fatalf("RegisteredBundles() omitted runtime-only factory %q", id)
}

func TestRegister_NilFactory_Panics(t *testing.T) {
	ktest.RequirePanics(t, func() {
		compiler.Register(uniqueID(t), nil)
	})
}

func TestRegister_EmptyID_Panics(t *testing.T) {
	ktest.RequirePanics(t, func() {
		compiler.Register("", func(_ map[string]string) compiler.Bundle {
			return compiler.Bundle{ID: "x"}
		})
	})
}

func TestRegister_WhitespaceID_Panics(t *testing.T) {
	ktest.RequirePanics(t, func() {
		compiler.Register("   ", func(_ map[string]string) compiler.Bundle {
			return compiler.Bundle{ID: "x"}
		})
	})
}

func TestRegister_DuplicateID_Panics(t *testing.T) {
	id := uniqueID(t)
	compiler.Register(id, func(_ map[string]string) compiler.Bundle {
		return compiler.Bundle{ID: id}
	})

	ktest.RequirePanics(t, func() {
		compiler.Register(id, func(_ map[string]string) compiler.Bundle {
			return compiler.Bundle{ID: id}
		})
	})
}

func TestLookup_Missing(t *testing.T) {
	_, ok := compiler.Lookup("this_id_is_never_registered_by_any_test")
	ktest.RequireFalse(t, ok)
}

func TestLookupBundleForModule_TrailingNexssflowSegment(t *testing.T) {
	id := uniqueID(t)
	compiler.Register(id, func(_ map[string]string) compiler.Bundle {
		return compiler.Bundle{ID: id}
	})

	// Convention: github.com/org/repo/nexssflow resolves to the bundle
	// registered under the parent directory's base name.
	_, ok := compiler.LookupBundleForModule("github.com/example/" + id + "/nexssflow")
	ktest.RequireTrue(t, ok)
}

func TestLookupBundleForModule_DirectMatch(t *testing.T) {
	id := uniqueID(t)
	compiler.Register(id, func(_ map[string]string) compiler.Bundle {
		return compiler.Bundle{ID: id}
	})

	_, ok := compiler.LookupBundleForModule("github.com/example/" + id)
	ktest.RequireTrue(t, ok)
}

func TestLookupBundleForModule_BackslashSeparators(t *testing.T) {
	id := uniqueID(t)
	compiler.Register(id, func(_ map[string]string) compiler.Bundle {
		return compiler.Bundle{ID: id}
	})

	// Windows-style paths are normalized before lookup.
	_, ok := compiler.LookupBundleForModule(`github.com\example\` + id + `\nexssflow`)
	ktest.RequireTrue(t, ok)
}

func TestLookupBundleForModule_Missing(t *testing.T) {
	_, ok := compiler.LookupBundleForModule("github.com/nobody/never-registered")
	ktest.RequireFalse(t, ok)
}

func TestValidateBundle_EmptyID_Fails(t *testing.T) {
	err := compiler.ValidateBundle(compiler.Bundle{})
	ktest.RequireErrorContains(t, err, "ID is required")
}

func TestValidateBundle_InvalidAlias_Fails(t *testing.T) {
	err := compiler.ValidateBundle(compiler.Bundle{ID: "x", Alias: "1invalid"})
	ktest.RequireErrorContains(t, err, "invalid @require namespace")
}

func TestValidateBundle_DuplicateLibraryName_Fails(t *testing.T) {
	err := compiler.ValidateBundle(compiler.Bundle{
		ID: "x",
		Libraries: []action.Library{
			{Name: "a"},
			{Name: "a"},
		},
	})
	ktest.RequireErrorContains(t, err, "duplicate library")
}

func TestValidateBundle_MinimalValid_Passes(t *testing.T) {
	err := compiler.ValidateBundle(compiler.Bundle{ID: "x"})
	ktest.RequireNoError(t, err)
}
