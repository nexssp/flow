package compiler

import "github.com/nexssp/kernel/action"

// ActionInputIsolation lets an action declare that its explicit named arguments
// form the complete request. Flow still evaluates argument expressions against
// the current input, but does not copy unrelated input fields into that request.
type ActionInputIsolation interface {
	IsolateActionInput() bool
}

func actionIsolatesInput(act action.AnyAction) bool {
	for act != nil {
		if isolation, ok := act.(ActionInputIsolation); ok && isolation.IsolateActionInput() {
			return true
		}
		wrapper, ok := act.(ActionWrapper)
		if !ok {
			return false
		}
		act = wrapper.WrappedAction()
	}
	return false
}
