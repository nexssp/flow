package main

import (
	"os"

	"github.com/nexssp/flow/builder"
	"github.com/nexssp/flow/cli"
	"github.com/nexssp/flow/cli/selftest"
	"github.com/nexssp/flow/native"
)

// Bundle registration for the nflow binary itself lives in
// cmd/nflow/imports.go. This file only wires the entry point.
func main() {
	builder.SetNativeIntegration(builder.NativeIntegration{
		Directives: native.Directives,
		PlanBuild:  native.PlanBuild,
	})
	cli.SetNativeFactories(native.Bundles, native.SelftestBundlesFrom)
	selftest.SetDefaultBundlesFactory(native.SelftestBundles)
	os.Exit(cli.Run(os.Args[1:]))
}
