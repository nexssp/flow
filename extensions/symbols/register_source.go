//go:build !flow_precompiled

package symbols

import "github.com/nexssp/flow/compiler"

func init() {
	compiler.Register(ID, Bundle)
}
