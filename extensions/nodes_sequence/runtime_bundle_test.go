package nodes_sequence

import (
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
)

func TestRuntimeBundle_SharesTypedSequenceContracts(t *testing.T) {
	runtimeBundle := RuntimeBundle(nil)
	bundle := Bundle(nil)
	ktest.RequireEqual(t, runtimeBundle.ID, ID)
	ktest.RequireEqual(t, runtimeBundle.ArgSchemas, bundle.ArgSchemas)
	ktest.RequireEqual(t, runtimeBundle.ArgSchemas["sequence.range"], []compiler.ArgFieldSpec{
		{Name: "start", Kind: compiler.ArgInt},
		{Name: "count", Kind: compiler.ArgInt},
	})
	ktest.RequireEqual(t, len(runtimeBundle.Libraries), 1)
}
