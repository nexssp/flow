package native

import (
	"github.com/nexssp/flow/compiler"
	requireext "github.com/nexssp/flow/extensions/require"
	"github.com/nexssp/flow/internal/buildplan"
)

// BuildBundle identifies a shipped Go package needed by a generated build.
type BuildBundle = buildplan.Bundle

// PlanBuild composes the shipped preset, mandatory grammar providers and
// extension-owned contributions. Optional bundles require an explicit @require.
// The caller supplies fragments from the existing preprocessing lifecycle.
func PlanBuild(sources []compiler.BuildSource, requirements []requireext.Requirement, all bool) ([]BuildBundle, error) {
	defaults := Bundles()
	descriptors := SelftestBundlesFrom(defaults)
	return buildplan.Native(defaults, descriptors, sources, requirements, all)
}
