// Copyright 2018-2026 Marcin Polak. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license
// that can be found in the LICENSE file.

package nodes_supervisor

import "github.com/nexssp/flow/compiler"

// RegisterPair (Step 12, D4) replaces the former build-tagged
// register_source.go / register_precompiled.go pair: one registration
// serves both compilation modes.
func init() { compiler.RegisterPair(ID, Bundle, RuntimeBundle) }
