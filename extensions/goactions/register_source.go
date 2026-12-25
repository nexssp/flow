//go:build !flow_precompiled

package goactions

import "github.com/nexssp/flow/compiler"

func init() {
	compiler.Register(ID, Bundle)
}
