//go:build flow_precompiled || flow_external_precompiled

package template

import "github.com/nexssp/flow/compiler"

func init() { compiler.RegisterRuntime(ID, RuntimeBundle) }
