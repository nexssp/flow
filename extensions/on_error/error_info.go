package on_error

import onerruntime "github.com/nexssp/flow/extensions/on_error/runtime"

// Keep the extension's public action names backed by the same implementations
// used by the parser-free generated runtime bundle.
var (
	ErrorInfoAction        = onerruntime.ErrorInfoAction
	ErrorReraiseAction     = onerruntime.ErrorReraiseAction
	ErrorPassthroughAction = onerruntime.ErrorPassthroughAction
)
