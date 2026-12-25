//go:build !flow_precompiled

package external

import "github.com/nexssp/flow/compiler"

func init() {
	compiler.Register(ID, Bundle)
}
