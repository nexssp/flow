//go:build !flow_precompiled

package console

import "github.com/nexssp/flow/compiler"

func init() {
	compiler.Register(ID, Bundle)
}
