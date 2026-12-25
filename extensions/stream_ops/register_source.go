//go:build !flow_precompiled

package stream_ops

import "github.com/nexssp/flow/compiler"

func init() {
	compiler.Register(ID, Bundle)
}
