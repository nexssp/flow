//go:build !flow_precompiled

package hook

import "github.com/nexssp/flow/compiler"

func init() {
	compiler.Register(ID, Bundle)
}
