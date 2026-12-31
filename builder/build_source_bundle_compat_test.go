package builder

import (
	"io/fs"
	"testing"

	"github.com/nexssp/flow/extensions/approval"
	"github.com/nexssp/flow/extensions/console"
	"github.com/nexssp/flow/extensions/events"
	flowexternal "github.com/nexssp/flow/extensions/external"
	flowfs "github.com/nexssp/flow/extensions/fs"
	flowio "github.com/nexssp/flow/extensions/io"
	"github.com/nexssp/flow/extensions/on_error"
	"github.com/nexssp/flow/extensions/progress"
	"github.com/nexssp/flow/extensions/require"
	flowruntime "github.com/nexssp/flow/extensions/runtime"
	"github.com/nexssp/flow/extensions/schema"
	"github.com/nexssp/flow/extensions/stream_ops"
	"github.com/nexssp/flow/extensions/symbols"
)

func TestSourceRequirementResolutionRetainsFullBundleMetadata(t *testing.T) {
	bundles, err := require.ResolveBundles([]require.Requirement{
		{Import: events.ID},
		{Import: approval.ID},
		{Import: console.ID},
		{Import: progress.ID},
		{Import: flowfs.ID},
		{Import: flowexternal.ID},
		{Import: flowio.ID},
		{Import: stream_ops.ID},
		{Import: flowruntime.ID},
		{Import: schema.ID},
		{Import: on_error.ID},
		{Import: symbols.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundles) != 12 {
		t.Fatalf("resolved bundle count = %d, want 12", len(bundles))
	}

	for _, bundle := range bundles {
		fixtures, err := fs.ReadDir(bundle.Fixtures, "nflows")
		if err != nil || len(fixtures) == 0 {
			t.Errorf("%s source fixture FS: entries=%v err=%v", bundle.ID, fixtures, err)
		}
		switch bundle.ID {
		case events.ID, approval.ID:
			if len(bundle.Directives) == 0 || bundle.Materialize == nil {
				t.Errorf("%s source bundle lost directive or materializer", bundle.ID)
			}
		case console.ID:
			if len(bundle.Libraries) == 0 {
				t.Error("console source bundle lost its action library")
			}
		case progress.ID:
			if !bundle.Build.Always || !bundle.PrecompiledBareActionSafe || len(bundle.Libraries) == 0 {
				t.Error("progress source bundle lost Build.Always, precompiled safety, or action library metadata")
			}
		case flowfs.ID:
			if len(bundle.Libraries) != 1 || len(bundle.Libraries[0].Actions) != 3 || len(bundle.Libraries[0].Sources) != 1 || len(bundle.Libraries[0].Operators) != 9 {
				t.Errorf("fs source bundle lost runtime capabilities: libraries=%#v", bundle.Libraries)
			}
		case flowexternal.ID:
			if len(bundle.Libraries) != 1 || len(bundle.Libraries[0].Actions) != 2 {
				t.Errorf("external source bundle lost actions: libraries=%#v", bundle.Libraries)
			}
			if fields := bundle.ArgSchemas["http.request"]; len(fields) != 4 ||
				fields[0].Name != "url" || fields[1].Name != "method" ||
				fields[2].Name != "bearer" || fields[3].Name != "authorization" {
				t.Errorf("external source bundle lost HTTP argument schemas: %#v", fields)
			}
		case flowio.ID:
			if len(bundle.Libraries) != 1 || len(bundle.Libraries[0].Actions) != 3 || len(bundle.Libraries[0].Sources) != 1 || len(bundle.Libraries[0].Operators) != 2 {
				t.Errorf("io source bundle lost actions/source/operators: libraries=%#v", bundle.Libraries)
			}
		case stream_ops.ID:
			if len(bundle.Libraries) != 1 || len(bundle.Libraries[0].Operators) != 9 {
				t.Errorf("stream_ops source bundle lost its operator set: libraries=%#v", bundle.Libraries)
			}
		case flowruntime.ID:
			if len(bundle.Libraries) != 1 || len(bundle.Libraries[0].Actions) != 16 {
				t.Errorf("runtime source bundle lost its action library: libraries=%#v", bundle.Libraries)
			}
			if fields := bundle.ArgSchemas["runtime.call"]; len(fields) != 1 || fields[0].Name != "name" || !fields[0].Optional {
				t.Errorf("runtime source bundle lost runtime.call argument metadata: %#v", fields)
			}
		case schema.ID:
			if len(bundle.Libraries) != 1 || len(bundle.Directives) != 2 || len(bundle.Modifiers) != 0 ||
				bundle.InheritScope == nil || bundle.Materialize == nil ||
				bundle.DeclarationResolvers[schema.DeclarationKind] == nil || bundle.WrapPipeline == nil {
				t.Error("schema source bundle lost its directives, declaration/materialization, scope, or pipeline wrapper contributions")
			}
		case on_error.ID:
			if len(bundle.Libraries) != 1 || len(bundle.Directives) != 1 || bundle.Directives[0].Name != "on_error" ||
				len(bundle.Primaries) != 1 || bundle.WrapPipeline == nil {
				t.Error("on_error source bundle lost its directive, parser guard, or error-routing wrapper")
			}
		case symbols.ID:
			if len(bundle.Libraries) != 1 || len(bundle.Directives) != 1 || bundle.Directives[0].Name != "symbols" ||
				bundle.InheritScope == nil || bundle.WrapPipeline == nil {
				t.Error("symbols source bundle lost its directive, scope inheritance, or symbol-context wrapper")
			}
		}
	}
}
