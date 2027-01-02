package compiler

import (
	"testing"
)

func TestRegisterPairRegistersBothModes(t *testing.T) {
	const id = "test.register-pair"
	RegisterPair(id,
		func(map[string]string) Bundle { return Bundle{ID: id} },
		func(map[string]string) RuntimeBundle { return RuntimeBundle{ID: id} },
	)
	factory, ok := Lookup(id)
	if !ok {
		t.Fatal("Lookup after RegisterPair = not found")
	}
	if got := factory(nil).ID; got != id {
		t.Fatalf("full factory bundle ID = %q, want %q", got, id)
	}
	found := false
	for _, bundle := range RegisteredBundles() {
		if bundle.ID == id {
			found = true
		}
	}
	if !found {
		t.Fatal("RegisteredBundles does not contain the paired bundle")
	}
}

func TestRegisterPairPanicsOnNilAndDuplicate(t *testing.T) {
	mustPanic := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s did not panic", name)
			}
		}()
		fn()
	}
	mustPanic("nil factories", func() { RegisterPair("test.register-pair-nil", nil, nil) })
	mustPanic("empty ID", func() {
		RegisterPair("  ", func(map[string]string) Bundle { return Bundle{} }, nil)
	})
	mustPanic("duplicate ID", func() {
		RegisterPair("test.register-pair",
			func(map[string]string) Bundle { return Bundle{ID: "test.register-pair"} }, nil)
	})
}

// TestRegisterPairOneNilModes pins the single-mode registrations:
// a runtime-only pair must still resolve through source Lookup via
// the bundleFromRuntime fallback (matching RegisterRuntime's doc),
// and a full-only pair resolves from the full factory.
func TestRegisterPairOneNilModes(t *testing.T) {
	const runtimeOnlyID = "test.register-pair-runtime-only"
	RegisterPair(runtimeOnlyID, nil,
		func(map[string]string) RuntimeBundle { return RuntimeBundle{ID: runtimeOnlyID} })
	factory, ok := Lookup(runtimeOnlyID)
	if !ok {
		t.Fatal("Lookup(runtime-only) = not found, want bundleFromRuntime fallback")
	}
	if got := factory(nil).ID; got != runtimeOnlyID {
		t.Fatalf("runtime-only fallback bundle ID = %q, want %q", got, runtimeOnlyID)
	}

	const fullOnlyID = "test.register-pair-full-only"
	RegisterPair(fullOnlyID,
		func(map[string]string) Bundle { return Bundle{ID: fullOnlyID} }, nil)
	factory, ok = Lookup(fullOnlyID)
	if !ok {
		t.Fatal("Lookup(full-only) = not found")
	}
	if got := factory(nil).ID; got != fullOnlyID {
		t.Fatalf("full-only bundle ID = %q, want %q", got, fullOnlyID)
	}
}
