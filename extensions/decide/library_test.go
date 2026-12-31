package decide

import (
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
)

func TestBundle_WiresActionAndFixture(t *testing.T) {
	t.Parallel()
	b := Bundle(nil)
	ktest.RequireEqual(t, b.ID, ID)
	ktest.RequireEqual(t, len(b.Libraries), 1)
	ktest.RequireEqual(t, b.Libraries[0].Name, ID)
	ktest.RequireEqual(t, len(b.Libraries[0].Actions), 1)
	ktest.RequireEqual(t, b.Libraries[0].Actions[0].Describe().Name, "decide.run")
	ktest.RequireCondition(t, b.Fixtures != nil, "Fixtures is nil")
	ktest.RequireCondition(t, b.SelfTest == nil, "duplicate inline SelfTest remains")
}

func TestBundle_DeclaresTypedDecideArguments(t *testing.T) {
	t.Parallel()
	bundle := Bundle(nil)
	runtimeBundle := RuntimeBundle(nil)
	for name, schemas := range map[string]map[string][]compiler.ArgFieldSpec{
		"Bundle":        bundle.ArgSchemas,
		"RuntimeBundle": runtimeBundle.ArgSchemas,
	} {
		t.Run(name, func(t *testing.T) {
			ktest.RequireEqual(t, schemas["decide.run"], []compiler.ArgFieldSpec{
				{Name: "backend", Kind: compiler.ArgString},
				{Name: "timeout_ms", Kind: compiler.ArgInt},
			})
		})
	}
}
