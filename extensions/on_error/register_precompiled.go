//go:build flow_precompiled || flow_external_precompiled

package on_error

import "github.com/nexssp/flow/compiler"

func init() {
	compiler.RegisterRuntime(ID, RuntimeBundle)
}
