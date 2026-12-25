//go:build !flow_precompiled

package runtime

import compiler "github.com/nexssp/flow/compiler"

func init() {
	compiler.Register(ID, Bundle)
}
