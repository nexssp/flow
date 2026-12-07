package builder

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/require"
)

func TestResolveRequirementPackagesRejectsRegisteredNormalizedIDCollision(t *testing.T) {
	id := "collision_" + strings.ToLower(filepath.Base(filepath.Dir(t.TempDir())))
	compiler.Register(id, func(_ map[string]string) compiler.Bundle {
		return compiler.Bundle{ID: id}
	})

	qualified := require.Requirement{Import: "github.com/acme/" + id}
	if filtered := filterExternalRequires([]require.Requirement{qualified}); len(filtered) != 1 {
		t.Fatalf("external filter dropped qualified collision: %#v", filtered)
	}
	if _, err := resolveRequirementPackages([]require.Requirement{qualified}, ""); err == nil || !strings.Contains(err.Error(), "normalized bundle ID \""+id+"\" is already registered") {
		t.Fatalf("qualified collision error = %v; want an explicit registered-ID error", err)
	}

	if _, err := resolveRequirementPackages([]require.Requirement{{Import: id}}, ""); err != nil {
		t.Fatalf("short registered bundle name should remain valid: %v", err)
	}
}
