// Package nexssflow exposes the optional NFlow summary extension through
// Flow's external-bundle adapter convention.
package nexssflow

import (
	"github.com/nexssp/flow/compiler"
	summaryext "github.com/nexssp/flow/extensions/summary"
)

// Bundle returns the optional flow.summarize bundle configured by @require.
func Bundle(opts map[string]string) compiler.Bundle {
	return summaryext.Bundle(opts)
}
