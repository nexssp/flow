package cli

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/require"
	"github.com/nexssp/flow/runner"
)

func addRequirementCapabilityHint(err error, meta map[string]any, filePath string) error {
	var unresolved *compiler.UnresolvedCapabilityError
	if err == nil || !errors.As(err, &unresolved) {
		return err
	}
	namespace, _, ok := strings.Cut(unresolved.CapabilityName(), ".")
	if !ok {
		return err
	}
	if meta == nil {
		return err
	}
	requirements, reqErr := require.SourceRequirements(meta)
	if reqErr != nil {
		return err
	}
	for index := range requirements {
		requirement := &requirements[index]
		if requirement.IsLocal() {
			continue
		}
		version := requirement.ResolvedVersion
		if version == "" {
			version = requirement.Version
		}
		if version == "" {
			continue
		}
		if requirement.Alias != namespace &&
			require.NormalizeID(requirement.Import) != namespace &&
			path.Base(requirement.Import) != namespace {
			continue
		}
		hint := fmt.Sprintf(
			"namespace %q is provided by pinned @require %s@%s; check if this capability was added in a newer version with `nflow require check %s`",
			namespace, requirement.Import, version, filePath,
		)
		return runner.WithDiagnosticHint(err, hint)
	}
	return err
}
