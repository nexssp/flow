//go:build flow_precompiled

package approval

import "github.com/nexssp/flow/compiler"

func init() {
	compiler.RegisterRuntime(ID, RuntimeBundle)
}
