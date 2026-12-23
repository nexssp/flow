package cli

import (
	"github.com/nexssp/flow/builder"
	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/require"
)

var (
	defaultNativeFactory   func() []compiler.Bundle
	defaultSelftestFactory func([]compiler.Bundle) []compiler.Bundle
)

// SetNativeFactories installs the shipped native bundle factories used by the
// CLI entry points. The full CLI wires native.Bundles and
// native.SelftestBundlesFrom before calling cli.Run. A generated harness passes
// its selected native bundles explicitly to RunWithBundleFactoriesAndNative, so
// it never links the complete native package.
func SetNativeFactories(nativeFactory func() []compiler.Bundle, selftestFactory func([]compiler.Bundle) []compiler.Bundle) {
	defaultNativeFactory = nativeFactory
	defaultSelftestFactory = selftestFactory
}

// configureBuilderIntegration backs builder preprocessing and nested build
// planning with the native bundles actually linked into this binary.
func configureBuilderIntegration(bundles []compiler.Bundle) {
	if len(bundles) == 0 {
		return
	}
	var directives []compiler.Directive
	for i := range bundles {
		directives = append(directives, bundles[i].Directives...)
	}
	table := compiler.NewDirectiveTable(directives...)
	copied := append([]compiler.Bundle(nil), bundles...)
	builder.SetNativeIntegration(builder.NativeIntegration{
		Directives: func() *compiler.DirectiveTable { return table },
		PlanBuild: func(sources []compiler.BuildSource, requirements []require.Requirement, all bool) ([]builder.NativeBundle, error) {
			return builder.PlanNativeBundles(copied, copied, sources, requirements, all)
		},
	})
}

func newNativeInvocation(bundles []compiler.Bundle, targets []string) (*invocation, error) {
	inv, err := newInvocation(bundles, targets)
	if err != nil {
		return nil, err
	}
	withNativeDefaults(inv)
	return inv, nil
}

func withNativeDefaults(inv *invocation) {
	if inv == nil {
		return
	}
	if defaultNativeFactory != nil {
		inv.nativeFactory = defaultNativeFactory
	}
	if defaultSelftestFactory != nil {
		inv.selftestFactory = defaultSelftestFactory
	}
}
