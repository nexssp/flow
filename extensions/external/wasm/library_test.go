package wasm

import (
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestBundleIsOptInAndMountsAlongsideNative(t *testing.T) {
	bundle := Bundle(nil)
	if bundle.ID != ID {
		t.Fatalf("bundle ID = %q, want %q", bundle.ID, ID)
	}
	if len(bundle.Libraries) != 1 {
		t.Fatalf("bundle library count = %d, want 1", len(bundle.Libraries))
	}
	if len(bundle.Libraries[0].Actions) != 1 {
		t.Fatalf("bundle action count = %d, want 1", len(bundle.Libraries[0].Actions))
	}
	if got := bundle.Libraries[0].Actions[0].Describe().Name; got != "external.wasm" {
		t.Fatalf("bundle action = %q, want external.wasm", got)
	}
	if len(bundle.ArgSchemas["external.wasm"]) != 1 || bundle.ArgSchemas["external.wasm"][0].Name != "path" {
		t.Fatalf("external.wasm arg schemas = %#v", bundle.ArgSchemas["external.wasm"])
	}

	bundles := append(native.Bundles(), bundle)
	if _, err := runner.BuildConfig(bundles); err != nil {
		t.Fatalf("BuildConfig(native bundles + WASM bundle): %v", err)
	}
}
