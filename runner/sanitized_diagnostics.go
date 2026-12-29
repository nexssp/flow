package runner

import (
	"context"
	"errors"
	"path"
	"strings"

	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/secret"
)

const (
	maxSanitizedDiagnosticFrames = 8
	maxSanitizedDiagnosticLabel  = 128
)

type diagnosticSanitizer interface {
	Sanitize(value any) any
}

// SanitizedDiagnostic contains bounded structural metadata suitable for trusted
// debug output. It deliberately excludes error messages, hints, source text, and
// causes, which may contain request data or secrets.
type SanitizedDiagnostic struct {
	Code       string                       `json:"code"`
	Stage      string                       `json:"stage,omitempty"`
	Position   *SanitizedDiagnosticPosition `json:"position,omitempty"`
	CallFrames []SanitizedDiagnosticFrame   `json:"call_frames,omitempty"`
}

// SanitizedDiagnosticPosition contains a source label without its path, plus a
// line and column. Column zero is preserved when the source position is valid.
type SanitizedDiagnosticPosition struct {
	Module string `json:"module"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
}

// SanitizedDiagnosticFrame identifies a Flow action without exposing error text.
type SanitizedDiagnosticFrame struct {
	Action   string                       `json:"action"`
	Phase    string                       `json:"phase,omitempty"`
	Position *SanitizedDiagnosticPosition `json:"position,omitempty"`
}

// SanitizedDiagnosticOf returns a previously captured safe snapshot when err is
// returned by an execution API. For live errors without a snapshot, it requires
// the active execution Secret scrubber in ctx and extracts only scrubbed
// structural fields. Messages, hints, source snippets, and causes are never copied.
func SanitizedDiagnosticOf(ctx context.Context, err error) (SanitizedDiagnostic, bool) {
	if err == nil {
		return SanitizedDiagnostic{}, false
	}
	var diagnosticErr *DiagnosticError
	if errors.As(err, &diagnosticErr) && diagnosticErr != nil && diagnosticErr.hasSanitized {
		return cloneSanitizedDiagnostic(diagnosticErr.sanitized), true
	}
	return sanitizedDiagnosticOfContext(ctx, err)
}

func sanitizedDiagnosticOfContext(ctx context.Context, err error) (SanitizedDiagnostic, bool) {
	scrubber := activeSecretScrubber(ctx, nil)
	if scrubber == nil {
		return SanitizedDiagnostic{}, false
	}
	diagnostic, ok := DiagnosticOf(err)
	if !ok {
		var appErr *xerr.AppError
		if errors.As(err, &appErr) && appErr != nil {
			diagnostic.Code = string(appErr.Kind)
		} else {
			diagnostic.Code = diagnosticFallbackCode
		}
		if position, hasPosition := compiler.PositionOf(err); hasPosition {
			diagnostic.Position = position
		}
		diagnostic.Frames = collectActionFrames(err)
		if appErr == nil && diagnostic.Position.File == "" && diagnostic.Position.Line <= 0 && len(diagnostic.Frames) == 0 {
			return SanitizedDiagnostic{}, false
		}
	}

	sanitized := SanitizedDiagnostic{
		Code:     safeDiagnosticCode(scrubber, diagnostic.Code),
		Stage:    safeDiagnosticStage(scrubber, diagnostic.Stage),
		Position: sanitizeDiagnosticPosition(scrubber, diagnostic.Position),
	}
	for _, frame := range diagnostic.Frames {
		if len(sanitized.CallFrames) >= maxSanitizedDiagnosticFrames {
			break
		}
		action := safeDiagnosticLabel(scrubber, frame.Action, false)
		if action == "" {
			continue
		}
		sanitized.CallFrames = append(sanitized.CallFrames, SanitizedDiagnosticFrame{
			Action:   action,
			Phase:    safeDiagnosticPhase(scrubber, frame.Phase),
			Position: sanitizeDiagnosticPosition(scrubber, frame.Position),
		})
	}
	return sanitized, true
}

func contextWithDiagnosticScrubber(ctx context.Context, cfg Config) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.secretScrubber == nil {
		return ctx
	}
	return secret.WithScrubber(ctx, cfg.secretScrubber)
}

func safeDiagnosticCode(scrubber diagnosticSanitizer, raw string) string {
	code := safeDiagnosticLabel(scrubber, raw, false)
	if code == diagnosticFallbackCode {
		return code
	}
	for _, kind := range xerr.AllKinds() {
		if code == string(kind) {
			return code
		}
	}
	return diagnosticFallbackCode
}

func safeDiagnosticStage(scrubber diagnosticSanitizer, raw string) string {
	stage := safeDiagnosticLabel(scrubber, raw, false)
	switch stage {
	case "setup", "compile", "entrypoint", "run":
		return stage
	default:
		if raw != "" {
			return "other"
		}
		return ""
	}
}

func safeDiagnosticPhase(scrubber diagnosticSanitizer, raw string) string {
	phase := safeDiagnosticLabel(scrubber, raw, true)
	switch phase {
	case "execution failed", "before-hook failed", "configuration":
		return phase
	default:
		if raw != "" {
			return "other"
		}
		return ""
	}
}

func sanitizeDiagnosticPosition(scrubber diagnosticSanitizer, position compiler.Position) *SanitizedDiagnosticPosition {
	if position.File == "" && position.Line <= 0 {
		return nil
	}

	module := "<input>"
	if position.File != "" {
		if sanitizedPath, ok := scrubber.Sanitize(position.File).(string); ok {
			sanitizedPath = strings.ReplaceAll(sanitizedPath, "\\", "/")
			module = safeDiagnosticLabel(scrubber, path.Base(sanitizedPath), false)
		}
		if module == "" {
			module = "source"
		}
	}
	line := max(position.Line, 0)
	column := max(position.Col, 0)
	return &SanitizedDiagnosticPosition{Module: module, Line: line, Column: column}
}

func safeDiagnosticLabel(scrubber diagnosticSanitizer, raw string, allowSpaces bool) string {
	if raw == "" {
		return ""
	}
	value, ok := scrubber.Sanitize(raw).(string)
	if !ok {
		return ""
	}
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maxSanitizedDiagnosticLabel {
		return ""
	}
	for _, char := range value {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' {
			continue
		}
		if strings.ContainsRune("._-[]<>#", char) || allowSpaces && char == ' ' {
			continue
		}
		return ""
	}
	return value
}

func cloneSanitizedDiagnostic(diagnostic SanitizedDiagnostic) SanitizedDiagnostic {
	clone := diagnostic
	clone.Position = cloneSanitizedDiagnosticPosition(diagnostic.Position)
	if diagnostic.CallFrames != nil {
		clone.CallFrames = make([]SanitizedDiagnosticFrame, len(diagnostic.CallFrames))
		for index, frame := range diagnostic.CallFrames {
			clone.CallFrames[index] = frame
			clone.CallFrames[index].Position = cloneSanitizedDiagnosticPosition(frame.Position)
		}
	}
	return clone
}

func cloneSanitizedDiagnosticPosition(position *SanitizedDiagnosticPosition) *SanitizedDiagnosticPosition {
	if position == nil {
		return nil
	}
	clone := *position
	return &clone
}

func newSanitizedDiagnosticError(ctx context.Context, err error, stage string) *DiagnosticError {
	if cached, ok := cachedSanitizedDiagnosticError(err); ok {
		return newSanitizedDiagnosticErrorWithSnapshot(err, stage, cached)
	}
	diagnosticErr := newDiagnosticError(err, stage)
	if diagnosticErr == nil {
		return nil
	}
	scrubber := activeSecretScrubber(ctx, nil)
	diagnostic, hasSanitized := sanitizedDiagnosticOfContext(ctx, diagnosticErr)
	if scrubber != nil {
		diagnosticErr.detail = sanitizeDiagnosticDetail(scrubber, diagnosticErr.detail)
	}
	if hasSanitized {
		diagnosticErr.sanitized = cloneSanitizedDiagnostic(diagnostic)
		diagnosticErr.hasSanitized = true
	}
	return diagnosticErr
}

func cachedSanitizedDiagnosticError(err error) (*DiagnosticError, bool) {
	var find func(error, int) (*DiagnosticError, bool)
	find = func(current error, depth int) (*DiagnosticError, bool) {
		if current == nil || depth >= 64 {
			return nil, false
		}
		var diagnosticErr *DiagnosticError
		if errors.As(current, &diagnosticErr) && diagnosticErr != nil && diagnosticErr.hasSanitized {
			return diagnosticErr, true
		}
		var joined interface{ Unwrap() []error }
		if errors.As(current, &joined) && joined != nil {
			for _, cause := range joined.Unwrap() {
				if diagnostic, ok := find(cause, depth+1); ok {
					return diagnostic, true
				}
			}
			return nil, false
		}
		return find(errors.Unwrap(current), depth+1)
	}
	return find(err, 0)
}

func safeDiagnosticText(scrubber diagnosticSanitizer, raw string) string {
	if raw == "" {
		return ""
	}
	if sanitized, ok := scrubber.Sanitize(raw).(string); ok {
		return sanitized
	}
	return ""
}

func sanitizeDiagnosticDetail(scrubber diagnosticSanitizer, diagnostic Diagnostic) Diagnostic {
	diagnostic = cloneDiagnostic(diagnostic)
	diagnostic.Code = safeDiagnosticText(scrubber, diagnostic.Code)
	diagnostic.Message = safeDiagnosticText(scrubber, diagnostic.Message)
	diagnostic.Stage = safeDiagnosticText(scrubber, diagnostic.Stage)
	diagnostic.Cause = safeDiagnosticText(scrubber, diagnostic.Cause)
	diagnostic.Position.File = safeDiagnosticText(scrubber, diagnostic.Position.File)
	diagnostic.Hint = safeDiagnosticText(scrubber, diagnostic.Hint)
	for index := range diagnostic.Frames {
		diagnostic.Frames[index].Action = safeDiagnosticText(scrubber, diagnostic.Frames[index].Action)
		diagnostic.Frames[index].Phase = safeDiagnosticText(scrubber, diagnostic.Frames[index].Phase)
		diagnostic.Frames[index].Position.File = safeDiagnosticText(scrubber, diagnostic.Frames[index].Position.File)
	}
	return diagnostic
}

func newSanitizedDiagnosticErrorWithSnapshot(err error, stage string, cached *DiagnosticError) *DiagnosticError {
	if err == nil {
		return nil
	}
	if cached == nil || !cached.hasSanitized {
		return newDiagnosticError(err, stage)
	}
	diagnostic := cloneSanitizedDiagnostic(cached.sanitized)
	detail := cloneDiagnostic(cached.detail)
	if diagnostic.Stage == "" {
		diagnostic.Stage = stage
	}
	if detail.Stage == "" {
		detail.Stage = stage
	}
	return &DiagnosticError{
		detail:       detail,
		cause:        err,
		sanitized:    diagnostic,
		hasSanitized: true,
	}
}

func newCompileDiagnosticError(ctx context.Context, err error) *DiagnosticError {
	diagnosticErr := newSanitizedDiagnosticError(ctx, err, "compile")
	if diagnosticErr == nil || diagnosticErr.hasSanitized {
		return diagnosticErr
	}
	diagnosticErr.sanitized = minimalCompileDiagnostic(err)
	diagnosticErr.hasSanitized = true
	return diagnosticErr
}

func minimalCompileDiagnostic(err error) SanitizedDiagnostic {
	diagnostic := SanitizedDiagnostic{Code: diagnosticFallbackCode, Stage: "compile"}
	var appErr *xerr.AppError
	if errors.As(err, &appErr) && appErr != nil {
		for _, kind := range xerr.AllKinds() {
			if appErr.Kind == kind {
				diagnostic.Code = string(kind)
				break
			}
		}
	}
	if position, ok := compiler.PositionOf(err); ok && (position.File != "" || position.Line > 0) {
		diagnostic.Position = &SanitizedDiagnosticPosition{
			Module: "<input>",
			Line:   max(position.Line, 0),
			Column: max(position.Col, 0),
		}
	}
	return diagnostic
}
