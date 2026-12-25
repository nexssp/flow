//go:build !flow_precompiled

package io

import "github.com/nexssp/flow/compiler"

func init() {
	compiler.Register(ID, Bundle)
}
