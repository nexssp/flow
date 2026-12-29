package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler/secret"
)

// GeneratedPosition is the source location retained by generated actions. It is
// intentionally independent of compiler.Position so generated execution does
// not need compiler-position discovery.
type GeneratedPosition struct {
	File string
	Line int
	Col  int
}

func (p GeneratedPosition) String() string {
	file := p.File
	if file == "" {
		file = "<input>"
	}
	switch {
	case p.Line <= 0:
		return file
	case p.Col <= 0:
		return fmt.Sprintf("%s:%d", file, p.Line)
	default:
		return fmt.Sprintf("%s:%d:%d", file, p.Line, p.Col)
	}
}

type generatedActionError struct {
	position GeneratedPosition
	cause    error
}

func (e *generatedActionError) Error() string {
	if e == nil || e.cause == nil {
		return "generated action failed"
	}
	return e.cause.Error()
}

func (e *generatedActionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func (e *generatedActionError) GeneratedPosition() GeneratedPosition {
	if e == nil {
		return GeneratedPosition{}
	}
	return e.position
}

func newGeneratedActionError(position GeneratedPosition, cause error) error {
	if cause == nil {
		return nil
	}
	return &generatedActionError{position: position, cause: cause}
}

type generatedDiagnosticError struct {
	code      string
	message   string
	causeText string
	hint      string
	stage     string
	position  GeneratedPosition
	cause     error
}

func (e *generatedDiagnosticError) Error() string {
	if e == nil {
		return "generated program failed"
	}
	if e.cause != nil {
		return e.cause.Error()
	}
	return e.message
}

func (e *generatedDiagnosticError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func newGeneratedDiagnosticError(scrubber *secret.Scrubber, err error, stage string) *generatedDiagnosticError {
	if err == nil {
		return nil
	}
	var existing *generatedDiagnosticError
	if errors.As(err, &existing) && existing != nil {
		return existing
	}
	safeErr := err
	if scrubber != nil {
		safeErr = scrubber.SanitizeError(err)
	}
	code := diagnosticFallbackCode
	var appErr *xerr.AppError
	if errors.As(err, &appErr) && appErr != nil && appErr.Kind != "" {
		code = string(appErr.Kind)
	}
	message, causeText := generatedDiagnosticParts(safeErr)
	if scrubber != nil {
		causeText = safeDiagnosticText(scrubber, causeText)
	}
	hint := ""
	var hintProvider DiagnosticHintProvider
	if errors.As(err, &hintProvider) && hintProvider != nil {
		hint = strings.TrimSpace(hintProvider.FlowDiagnosticHint())
		if scrubber != nil {
			hint = safeDiagnosticText(scrubber, hint)
		}
	}
	diagnostic := &generatedDiagnosticError{
		code:      code,
		message:   message,
		causeText: causeText,
		hint:      hint,
		stage:     stage,
		cause:     safeErr,
	}
	var positioned interface{ GeneratedPosition() GeneratedPosition }
	if errors.As(err, &positioned) && positioned != nil {
		diagnostic.position = positioned.GeneratedPosition()
	}
	return diagnostic
}

func generatedExecutionErrorHandler(scrubber *secret.Scrubber) executionErrorHandler {
	return func(_ context.Context, err error, stage string) func(error) error {
		diagnostic := newGeneratedDiagnosticError(scrubber, err, stage)
		if diagnostic == nil {
			return nil
		}
		return func(sanitizedErr error) error {
			if sanitizedErr == nil {
				return nil
			}
			diagnostic.setCause(sanitizedErr)
			return diagnostic
		}
	}
}

func (e *generatedDiagnosticError) setCause(err error) {
	if e == nil {
		return
	}
	e.cause = err
	message, causeText := generatedDiagnosticParts(err)
	e.message = message
	e.causeText = causeText
	var hintProvider DiagnosticHintProvider
	if errors.As(err, &hintProvider) && hintProvider != nil {
		e.hint = strings.TrimSpace(hintProvider.FlowDiagnosticHint())
	}
}

func generatedDiagnosticParts(err error) (message, causeText string) {
	if err == nil {
		return "", ""
	}
	var appErr *xerr.AppError
	if !errors.As(err, &appErr) || appErr == nil {
		return err.Error(), ""
	}
	full := err.Error()
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) || appErr.Cause == nil || full != appErr.Error() {
		return full, ""
	}
	return fmt.Sprintf("[%s] %s", appErr.Kind, appErr.Message), diagnosticCause(err, appErr.Message)
}

func sourceExecutionErrorHandler(ctx context.Context, err error, stage string) func(error) error {
	diagnostic := newSanitizedDiagnosticError(ctx, err, stage)
	if diagnostic == nil || !diagnostic.hasSanitized {
		return nil
	}
	return func(sanitizedErr error) error {
		return newSanitizedDiagnosticErrorWithSnapshot(sanitizedErr, stage, diagnostic)
	}
}

func formatGeneratedErrorDetail(err error) string {
	if err == nil {
		return ""
	}
	var diagnostic *generatedDiagnosticError
	if !errors.As(err, &diagnostic) || diagnostic == nil {
		return err.Error()
	}
	code := diagnostic.code
	if code == "" {
		code = "FLOW_ERROR"
	}
	message := diagnostic.message
	if message == "" {
		message = "unknown generated program error"
	}
	var detail strings.Builder
	fmt.Fprintf(&detail, "%s: %s", code, message)
	if diagnostic.stage != "" {
		fmt.Fprintf(&detail, " (stage: %s)", diagnostic.stage)
	}
	if diagnostic.causeText != "" {
		fmt.Fprintf(&detail, "\n  cause: %s", diagnostic.causeText)
	}
	if diagnostic.position.File != "" {
		fmt.Fprintf(&detail, "\n  at %s", diagnostic.position.String())
	}
	if diagnostic.hint != "" {
		fmt.Fprintf(&detail, "\n  hint: %s", diagnostic.hint)
	}
	return detail.String()
}

func formatGeneratedErrorTrace(err error) string {
	var diagnostic *generatedDiagnosticError
	if !errors.As(err, &diagnostic) || diagnostic == nil {
		return ""
	}
	code := diagnostic.code
	if code == "" {
		code = "FLOW_ERROR"
	}
	var trace strings.Builder
	fmt.Fprintf(&trace, "  debug: code=%s stage=%s", code, diagnostic.stage)
	if diagnostic.position.File != "" {
		fmt.Fprintf(&trace, "\n  generated action at %s", diagnostic.position.String())
	}
	return trace.String()
}

func reportRunGeneratedError(ex Execution, err error, stderr io.Writer, observer *Observer, verbosity int) int {
	var summary runSummaryObserver
	if observer != nil {
		summary = observer
	}
	return reportRunError(ex, err, stderr, summary, verbosity,
		func(bool) string { return formatGeneratedErrorDetail(err) },
		func() string { return formatGeneratedErrorTrace(err) })
}
