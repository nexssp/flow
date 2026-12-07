// Package nexssflow exposes the optional WASM extension through Flow's external-bundle adapter convention.
package nexssflow

import (
	"github.com/nexssp/flow/compiler"
	wasmext "github.com/nexssp/flow/extensions/external/wasm"
)

// Bundle returns the optional external.wasm bundle configured by @require.
func Bundle(opts map[string]string) compiler.Bundle {
	return wasmext.Bundle(opts)
}
