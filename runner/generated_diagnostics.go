package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/nexssp/kernel/ai/dag"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler/secret"
	"github.com/nexssp/flow/internal/terminal"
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
	code     string
	message  string
	stage    string
	position GeneratedPosition
	cause    error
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
	diagnostic := &generatedDiagnosticError{
		code:    code,
		message: safeErr.Error(),
		stage:   stage,
		cause:   safeErr,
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
			diagnostic.cause = sanitizedErr
			diagnostic.message = sanitizedErr.Error()
			return diagnostic
		}
	}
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
	if diagnostic.position.File != "" {
		fmt.Fprintf(&detail, "\n  at %s", diagnostic.position.String())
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

func reportRunGeneratedError(ex Execution, err error, stderr io.Writer, observer *generatedObserver, verbosity int) int {
	if ex.Suspension != nil && errors.Is(err, dag.ErrSuspended) {
		fmt.Fprintf(stderr, "Approval required: gate %s (role %s): %s\n", ex.Suspension.Gate, ex.Suspension.Role, ex.Suspension.Reason)
		if !ex.Suspension.Persisted {
			fmt.Fprintln(stderr, "Approval pause was not persisted; configure a suspension-capable journal to resume safely.")
		}
		return 3
	}
	if ex.Suspension != nil {
		fmt.Fprintf(stderr, "Suspension persistence error: %v\n", err)
		fmt.Fprintln(stderr, "Approval pause was not persisted; configure a suspension-capable journal to resume safely.")
	}
	useColor := terminal.IsTerminal(stderr)
	heading := diagnosticPaint("✗ Pipeline Execution Failed", diagnosticANSIRed, useColor)
	fmt.Fprintf(stderr, "\n%s\n\n  %s\n\n", heading, formatGeneratedErrorDetail(err))
	if verbosity >= 1 {
		if trace := formatGeneratedErrorTrace(err); trace != "" {
			fmt.Fprintln(stderr, trace)
		}
		if observer != nil {
			observer.PrintSummary(stderr)
		}
	}
	return 1
}
