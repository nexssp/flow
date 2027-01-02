package modifiers_auth

import (
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func TestBundle_WiresModifiers(t *testing.T) {
	t.Parallel()
	b := Bundle(nil)
	ktest.RequireEqual(t, b.ID, ID)
	ktest.RequireEqual(t, len(b.Libraries), 1)
	ktest.RequireEqual(t, b.Libraries[0].Name, ID)
	ktest.RequireCondition(t, b.Fixtures != nil, "Fixtures is nil")
	ktest.RequireCondition(t, b.SelfTest == nil, "duplicate inline SelfTest remains")

	want := map[string]bool{"auth": false, "role": false, "perm": false, "feature": false, "tenant": false, "role-any": false, "feature-any": false}
	for _, m := range b.Modifiers {
		if _, ok := want[m.Name]; !ok {
			t.Errorf("unexpected modifier %q", m.Name)
		}
		want[m.Name] = true
	}
	for name, seen := range want {
		ktest.RequireCondition(t, seen, "modifier %q missing", name)
	}
}

func TestBundle_FixturesShape(t *testing.T) {
	t.Parallel()
	sections := Bundle(nil).AllSelfTests()
	ktest.RequireCondition(t, len(sections) > 0, "no sections")

	seen := make(map[string]bool)
	for _, s := range sections {
		ktest.RequireCondition(t, s.Name != "", "empty section name")
		for _, f := range s.Features {
			ktest.RequireCondition(t, f.Name != "", "feature has empty Name")
			ktest.RequireCondition(t, f.DSL != "", "feature %q has empty DSL", f.Name)
			ktest.RequireCondition(t, !seen[f.Name], "duplicate Name %q", f.Name)
			seen[f.Name] = true
		}
	}
}
