package cli

import (
	"github.com/nexssp/flow/builder"
	"github.com/nexssp/flow/native"
)

func init() {
	SetNativeFactories(native.Bundles, native.SelftestBundlesFrom)
	builder.SetNativeIntegration(builder.NativeIntegration{
		Directives: native.Directives,
		PlanBuild:  native.PlanBuild,
	})
}
