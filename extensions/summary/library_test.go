package summary

import (
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
)

func TestBundle_DeclaresTypedSummarizeArguments(t *testing.T) {
	bundle := Bundle(nil)
	ktest.RequireEqual(t, bundle.ArgSchemas["flow.summarize"], []compiler.ArgFieldSpec{
		{Name: "source", Kind: compiler.ArgString},
		{Name: "name", Kind: compiler.ArgString},
		{Name: "profile", Kind: compiler.ArgString},
		{Name: "comments", Kind: compiler.ArgBool},
	})
}
