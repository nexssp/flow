//go:build !flow_precompiled

package on_error

import "github.com/nexssp/flow/compiler"

func init() {
	compiler.Register(ID, Bundle)
}
