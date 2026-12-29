//go:build flow_precompiled || flow_external_precompiled

package data

import "github.com/nexssp/flow/compiler"

func init() { compiler.RegisterRuntime(ID, RuntimeBundle) }
