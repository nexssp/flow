package builder

import (
	"errors"
	"sync"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/require"
	"github.com/nexssp/flow/internal/buildplan"
)

// NativeBundle identifies a shipped native Go package needed by a build.
type NativeBundle = buildplan.Bundle

// NativeIntegration supplies Flow's shipped native bundle set to the builder.
// The native package imports every shipped extension, so programs that link
// only a selected subset (for example a generated harness) install an
// integration backed by the bundles they actually imported instead.
type NativeIntegration struct {
	Directives func() *compiler.DirectiveTable
	PlanBuild  func(sources []compiler.BuildSource, requirements []require.Requirement, all bool) ([]NativeBundle, error)
}

var (
	nativeIntegrationMu sync.RWMutex
	nativeIntegration   NativeIntegration
)

// SetNativeIntegration installs the native bundle directives and build planner.
// It is process-wide boot configuration, safe to update while other goroutines
// prepare harnesses or preprocess sources.
func SetNativeIntegration(integration NativeIntegration) {
	nativeIntegrationMu.Lock()
	nativeIntegration = integration
	nativeIntegrationMu.Unlock()
}

func currentNativeIntegration() NativeIntegration {
	nativeIntegrationMu.RLock()
	integration := nativeIntegration
	nativeIntegrationMu.RUnlock()
	return integration
}

func nativeDirectives() (*compiler.DirectiveTable, error) {
	integration := currentNativeIntegration()
	if integration.Directives == nil {
		return nil, errors.New("builder: native integration is not configured; call builder.SetNativeIntegration with native.Directives and native.PlanBuild")
	}
	return integration.Directives(), nil
}

func planNativeBuild(sources []compiler.BuildSource, requirements []require.Requirement, all bool) ([]NativeBundle, error) {
	integration := currentNativeIntegration()
	if integration.PlanBuild == nil {
		return nil, errors.New("builder: native build planning is not configured; call builder.SetNativeIntegration with native.Directives and native.PlanBuild")
	}
	return integration.PlanBuild(sources, requirements, all)
}

// PlanNativeBundles plans which of the supplied default bundles a build needs.
// It is the shared implementation behind native.PlanBuild and hosts that link
// only a selected native bundle set.
func PlanNativeBundles(defaults, descriptors []compiler.Bundle, sources []compiler.BuildSource, requirements []require.Requirement, all bool) ([]NativeBundle, error) {
	return buildplan.Native(defaults, descriptors, sources, requirements, all)
}
