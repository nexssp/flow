//go:build !flow_precompiled && !flow_external_precompiled

package symbols

import (
	"testing"

	"github.com/nexssp/flow/compiler"
)

func TestSourceBuildTagRegistersFullSymbolsBundle(t *testing.T) {
	factory, ok := compiler.Lookup(ID)
	if !ok {
		t.Fatalf("source symbols bundle %q was not registered", ID)
	}
	bundle := factory(nil)
	if bundle.ID != ID || len(bundle.Directives) != 1 || bundle.Directives[0].Name != "symbols" {
		t.Fatalf("source symbols registration = %#v, want @symbols directive bundle", bundle)
	}
	if bundle.InheritScope == nil || bundle.WrapPipeline == nil || bundle.Fixtures == nil {
		t.Fatalf("source symbols bundle lost scope, runtime wrapper, or fixtures: %#v", bundle)
	}
	if !bundle.PrecompiledBareActionSafe {
		t.Fatal("source symbols bundle lost its precompiled bare-action safety declaration")
	}
}
