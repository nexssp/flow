package projection

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	exprfile "github.com/expr-lang/expr/file"
	"github.com/nexssp/kernel/xerr"
)

// expr v1.17.8 has no budget sentinel; its VM reports exhaustion as a
// source-positioned *expr/file.Error with this message.
const (
	expressionMemoryBudgetExceeded = "memory budget exceeded"
	projectionMemoryBudgetMessage  = "projection expression exceeded its configured memory budget"
	projectionMemoryBudgetHint     = "Reduce allocations in the projection, or increase runner.Config.ExpressionMemoryBudget (an estimated-allocation limit, not bytes)."
)

type projectionMemoryBudgetError struct {
	cause error
}

func (e projectionMemoryBudgetError) Error() string {
	return e.cause.Error()
}

func (e projectionMemoryBudgetError) Unwrap() error {
	return e.cause
}

func (projectionMemoryBudgetError) FlowDiagnosticHint() string {
	return projectionMemoryBudgetHint
}

func (projectionMemoryBudgetError) FlowDiagnosticSuppressCause() bool {
	return true
}

func isProjectionMemoryBudgetError(err error) bool {
	if err == nil {
		return false
	}
	var expressionError *exprfile.Error
	if errors.As(err, &expressionError) && expressionError != nil && expressionError.Message == expressionMemoryBudgetExceeded {
		return true
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		return slices.ContainsFunc(joined.Unwrap(), isProjectionMemoryBudgetError)
	}
	return isProjectionMemoryBudgetError(errors.Unwrap(err))
}

func newProjectionMemoryBudgetError(cause error) error {
	return xerr.BadRequest(projectionMemoryBudgetMessage, projectionMemoryBudgetError{cause: cause})
}

func projectionEvaluationMessage(raw string) string {
	return fmt.Sprintf(
		"projection %q: evaluation failed. If an input field and pipeline `as` binding share a name, use .field or input.field to select the input explicitly, or rename the binding to select its output.",
		strings.TrimSpace(raw),
	)
}
