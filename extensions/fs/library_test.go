package fs

import (
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
)

func TestBundle_WiresLibraryAndFixtures(t *testing.T) {
	t.Parallel()
	b := Bundle(nil)
	ktest.RequireEqual(t, b.ID, ID)
	ktest.RequireEqual(t, len(b.Libraries), 1)
	ktest.RequireEqual(t, b.Libraries[0].Name, ID)
	ktest.RequireCondition(t, b.Fixtures != nil, "Fixtures is nil")
	ktest.RequireCondition(t, b.SelfTest == nil, "duplicate inline SelfTest remains")
}

func TestBundle_DeclaresTypedFSArguments(t *testing.T) {
	bundle := Bundle(nil)
	runtimeBundle := RuntimeBundle(nil)
	for name, schemas := range map[string]map[string][]compiler.ArgFieldSpec{
		"Bundle":        bundle.ArgSchemas,
		"RuntimeBundle": runtimeBundle.ArgSchemas,
	} {
		t.Run(name, func(t *testing.T) {
			ktest.RequireEqual(t, schemas["fs.read_lines"], []compiler.ArgFieldSpec{
				{Name: "path", Kind: compiler.ArgString},
				{Name: "comment_prefix", Kind: compiler.ArgString},
			})
			ktest.RequireEqual(t, schemas["redact.secrets"], []compiler.ArgFieldSpec{
				{Name: "text", Kind: compiler.ArgString},
				{Name: "disabled", Kind: compiler.ArgBool},
			})
			ktest.RequireEqual(t, len(schemas["fs.download"]), 8)
			ktest.RequireEqual(t, schemas["fs.download"][1], compiler.ArgFieldSpec{Name: "max_bytes", Kind: compiler.ArgInt})
			ktest.RequireEqual(t, schemas["fs.walk"], []compiler.ArgFieldSpec{
				{Name: "dir", Kind: compiler.ArgString},
				{Name: "include_hidden", Kind: compiler.ArgBool},
				{Name: "include_all", Kind: compiler.ArgBool},
				{Name: "fail_on_error", Kind: compiler.ArgBool},
				{Name: "ext", Kind: compiler.ArgString},
				{Name: "max_depth", Kind: compiler.ArgInt},
			})
		})
	}
}

func TestLibrary_HasSourceAndOperators(t *testing.T) {
	t.Parallel()
	lib := Library()
	ktest.RequireEqual(t, len(lib.Sources), 1)
	ktest.RequireEqual(t, len(lib.Actions), 3)
	ktest.RequireEqual(t, lib.Actions[0].Describe().Name, "fs.download")
	ktest.RequireEqual(t, lib.Actions[1].Describe().Name, "fs.read_lines")
	ktest.RequireEqual(t, lib.Actions[2].Describe().Name, "redact.secrets")

	wantOperators := map[string]bool{
		"fs.filter": false, "fs.read": false, "fs.write": false,
		"fs.sort": false, "out.stdout": false, "out.file": false,
	}
	for _, op := range lib.Operators {
		if _, ok := wantOperators[op.Name]; ok {
			wantOperators[op.Name] = true
		}
	}
	for name, seen := range wantOperators {
		ktest.RequireCondition(t, seen, "operator %q missing", name)
	}
}

func TestFixturesShape(t *testing.T) {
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
