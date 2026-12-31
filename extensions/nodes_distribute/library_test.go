package nodes_distribute

import (
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
)

func TestBundle_DeclaresTypedDistributeArguments(t *testing.T) {
	bundle := Bundle(nil)
	runtimeBundle := RuntimeBundle(nil)
	for name, schemas := range map[string]map[string][]compiler.ArgFieldSpec{
		"Bundle":        bundle.ArgSchemas,
		"RuntimeBundle": runtimeBundle.ArgSchemas,
	} {
		t.Run(name, func(t *testing.T) {
			ktest.RequireEqual(t, schemas["distribute.map"], []compiler.ArgFieldSpec{
				{Name: "action", Kind: compiler.ArgCapabilityRef},
				{Name: "concurrency", Kind: compiler.ArgInt},
				{Name: "rate_limit", Kind: compiler.ArgInt},
				{Name: "timeout_ms", Kind: compiler.ArgInt},
				{Name: "retries", Kind: compiler.ArgInt},
				{Name: "fail_fast", Kind: compiler.ArgBool},
			})
			ktest.RequireEqual(t, schemas["distribute.reduce"], []compiler.ArgFieldSpec{
				{Name: "strategy", Kind: compiler.ArgString},
			})
		})
	}
}
