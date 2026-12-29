//go:build flow_precompiled || flow_external_precompiled

package nodes_supervisor

import "github.com/nexssp/flow/compiler"

func init() { compiler.RegisterRuntime(ID, RuntimeBundle) }
