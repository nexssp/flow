//go:build flow_precompiled

package progress

import "github.com/nexssp/flow/compiler"

func init() {
	compiler.RegisterRuntime(ID, RuntimeBundle)
}
