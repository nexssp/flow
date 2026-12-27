package runner

import (
	"time"

	"github.com/nexssp/kernel/action"

	flowapproval "github.com/nexssp/flow/extensions/approval"
)

// NewGeneratedApprovalAction builds a parser-free approval gate using the
// approval extension's runtime gate implementation.
func NewGeneratedApprovalAction(name, role, reason string, expires time.Duration) action.AnyAction {
	return flowapproval.NewGateAction(flowapproval.Declaration{
		Name:    name,
		Role:    role,
		Reason:  reason,
		Expires: expires,
	})
}
