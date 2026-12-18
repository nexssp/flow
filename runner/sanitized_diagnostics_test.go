package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/secret"
	"github.com/nexssp/flow/native"
)

func TestSanitizedDiagnosticOfScrubsAndBoundsMetadata(t *testing.T) {
	t.Parallel()

	canary := "diagnostic-secret-canary"
	scrubber := secret.NewScrubber()
	scrubber.Capture(secret.New(canary), nil)
	ctx := secretScrubberContextKey.With(context.Background(), scrubber)

	frames := []CallFrame{{
		Action:   "pipeline." + canary,
		Phase:    "execution failed",
		Position: compiler.Position{File: `C:\private\frame-` + canary + `.nflow`, Line: 9, Col: 0},
	}, {Action: "parallel.branch#2"}}
	for index := range maxSanitizedDiagnosticFrames + 3 {
		frames = append(frames, CallFrame{Action: "pipeline.step" + string(rune('a'+index))})
	}
	err := &DiagnosticError{
		detail: Diagnostic{
			Code:     "BadRequest",
			Message:  "raw message " + canary,
			Stage:    "run",
			Position: compiler.Position{File: "/private/module-" + canary + ".nflow", Line: 7, Col: 0},
			Hint:     "raw hint " + canary,
			Frames:   frames,
		},
		cause: errors.New("raw cause " + canary),
	}

	got, ok := SanitizedDiagnosticOf(ctx, err)
	if !ok {
		t.Fatal("SanitizedDiagnosticOf returned false for a Flow diagnostic")
	}
	if got.Code != "BadRequest" || got.Stage != "run" {
		t.Fatalf("sanitized code/stage = %q/%q", got.Code, got.Stage)
	}
	if got.Position == nil || got.Position.Module != "module-[REDACTED].nflow" || got.Position.Line != 7 || got.Position.Column != 0 {
		t.Fatalf("sanitized position = %#v; want safe basename, line 7, column 0", got.Position)
	}
	if len(got.CallFrames) != maxSanitizedDiagnosticFrames {
		t.Fatalf("got %d call frames, want bounded maximum %d", len(got.CallFrames), maxSanitizedDiagnosticFrames)
	}
	if got.CallFrames[0].Action != "pipeline.[REDACTED]" || got.CallFrames[0].Phase != "execution failed" {
		t.Fatalf("sanitized call frame = %#v", got.CallFrames[0])
	}
	if got.CallFrames[0].Position == nil || got.CallFrames[0].Position.Module != "frame-[REDACTED].nflow" || got.CallFrames[0].Position.Column != 0 {
		t.Fatalf("sanitized frame position = %#v", got.CallFrames[0].Position)
	}
	if got.CallFrames[1].Action != "parallel.branch#2" {
		t.Fatalf("disambiguated parallel branch label = %q", got.CallFrames[1].Action)
	}

	encoded, marshalErr := json.Marshal(got)
	if marshalErr != nil {
		t.Fatalf("json.Marshal: %v", marshalErr)
	}
	for _, forbidden := range []string{canary, "raw message", "raw hint", "raw cause", "/private/", "C:"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Errorf("serialized diagnostic contains %q: %s", forbidden, encoded)
		}
	}
}

func TestSanitizedDiagnosticOfFailsClosedWithoutExecutionScrubber(t *testing.T) {
	t.Parallel()

	err := &DiagnosticError{detail: Diagnostic{Code: "Internal", Message: "sensitive"}}
	if _, ok := SanitizedDiagnosticOf(context.Background(), err); ok {
		t.Fatal("SanitizedDiagnosticOf succeeded without an execution scrubber")
	}
}

func TestSanitizedDiagnosticOfUsesStaticFallbacksForUnknownLabels(t *testing.T) {
	t.Parallel()

	const canary = "request-derived-diagnostic-label"
	scrubber := secret.NewScrubber()
	scrubber.Capture(secret.New(canary), nil)
	ctx := secretScrubberContextKey.With(context.Background(), scrubber)
	err := &DiagnosticError{detail: Diagnostic{
		Code:  canary,
		Stage: canary,
		Frames: []CallFrame{{
			Action: "pipeline.safe_action",
			Phase:  canary,
		}},
	}}

	got, ok := SanitizedDiagnosticOf(ctx, err)
	if !ok {
		t.Fatal("SanitizedDiagnosticOf returned false for a Flow diagnostic")
	}
	if got.Code != "FLOW_ERROR" || got.Stage != "other" || len(got.CallFrames) != 1 || got.CallFrames[0].Phase != "other" {
		t.Fatalf("unknown labels were not reduced to static fallbacks: %#v", got)
	}
	encoded, marshalErr := json.Marshal(got)
	if marshalErr != nil {
		t.Fatalf("json.Marshal: %v", marshalErr)
	}
	if strings.Contains(string(encoded), canary) {
		t.Fatalf("serialized diagnostic contains request-derived label: %s", encoded)
	}
}

func TestSanitizedDiagnosticOfClassifiesTypedErrorsWithoutMessages(t *testing.T) {
	t.Parallel()

	const canary = "typed-error-secret-canary"
	scrubber := secret.NewScrubber()
	scrubber.Capture(secret.New(canary), nil)
	ctx := secretScrubberContextKey.With(context.Background(), scrubber)
	err := xerr.BadRequest("raw message " + canary)

	got, ok := SanitizedDiagnosticOf(ctx, err)
	if !ok || got.Code != string(xerr.KindBadRequest) {
		t.Fatalf("typed error projection = %#v, ok=%t", got, ok)
	}
	encoded, marshalErr := json.Marshal(got)
	if marshalErr != nil {
		t.Fatalf("json.Marshal: %v", marshalErr)
	}
	if strings.Contains(string(encoded), canary) || strings.Contains(string(encoded), "raw message") {
		t.Fatalf("serialized typed error leaked message text: %s", encoded)
	}
}

func TestSanitizedDiagnosticOfPreservesPositionAndFramesForUnwrappedErrors(t *testing.T) {
	t.Parallel()

	const canary = `diagnostic\path-secret`
	scrubber := secret.NewScrubber()
	scrubber.Capture(secret.New(canary), nil)
	ctx := secretScrubberContextKey.With(context.Background(), scrubber)
	position := compiler.Position{File: `C:\private\module-` + canary + `.nflow`, Line: 0, Col: 0}
	inner := compiler.SourceError(position, "compile failed: %w", xerr.BadRequest("invalid value: "+canary))
	err := fmt.Errorf("action test.compile execution failed: %w", inner)
	if _, ok := DiagnosticOf(err); ok {
		t.Fatal("test error unexpectedly already carries a Flow diagnostic")
	}

	got, ok := SanitizedDiagnosticOf(ctx, err)
	if !ok {
		t.Fatal("SanitizedDiagnosticOf returned false for a positioned wrapped error")
	}
	if got.Code != string(xerr.KindBadRequest) {
		t.Fatalf("sanitized code = %q, want %q", got.Code, xerr.KindBadRequest)
	}
	if got.Position == nil || got.Position.Module != "module-[REDACTED].nflow" || got.Position.Line != 0 || got.Position.Column != 0 {
		t.Fatalf("sanitized position = %#v, want basename and valid zero coordinates", got.Position)
	}
	if len(got.CallFrames) != 1 || got.CallFrames[0].Action != "test.compile" || got.CallFrames[0].Phase != "execution failed" {
		t.Fatalf("sanitized call frames = %#v", got.CallFrames)
	}
	encoded, marshalErr := json.Marshal(got)
	if marshalErr != nil {
		t.Fatalf("json.Marshal: %v", marshalErr)
	}
	if strings.Contains(string(encoded), canary) || strings.Contains(string(encoded), "C:") {
		t.Fatalf("serialized fallback diagnostic leaked path data: %s", encoded)
	}
	bareSourceErr := compiler.SourceError(position, "raw source failure: "+canary)
	bare, ok := SanitizedDiagnosticOf(ctx, bareSourceErr)
	if !ok || bare.Code != diagnosticFallbackCode || bare.Position == nil || bare.Position.Module != "module-[REDACTED].nflow" {
		t.Fatalf("positioned non-Kernel source diagnostic = %#v, ok=%t", bare, ok)
	}
}

func TestExecuteReturnsSanitizedDiagnosticAfterScrubberClear(t *testing.T) {
	t.Parallel()

	const canary = "execute-diagnostic-canary-value"
	var inInvocation SanitizedDiagnostic
	var inInvocationOK bool
	consume := action.New("test.consume_secret", func(ctx context.Context, input map[string]any) (any, error) {
		value, ok := input["api_key"].(secret.Value)
		if !ok {
			return nil, errors.New("api_key was not delivered as a Secret value")
		}
		var actual string
		if err := secret.WithValue(value, func(raw []byte) error {
			actual = string(raw)
			return nil
		}); err != nil {
			return nil, err
		}
		position := compiler.Position{File: `C:\private\module-` + actual + `.nflow`, Line: 17, Col: 0}
		actionErr := compiler.SourceError(position, "downstream failure: %w", xerr.Internal("downstream failure: "+actual))
		inInvocation, inInvocationOK = SanitizedDiagnosticOf(ctx, actionErr)
		return nil, actionErr
	}).Build()
	bundle := compiler.Bundle{
		ID:        "sanitized-diagnostic-execution-test",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{consume}}},
		ArgSchemas: map[string][]compiler.ArgFieldSpec{
			"test.consume_secret": {{Name: "api_key", Kind: compiler.ArgSecret}},
		},
	}
	cfg, err := BuildConfig(append(native.Bundles(), bundle))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	source := `@schema Request {
  APIKey secret ` + "`json:\"api_key\"`" + `
}
@pipeline handle
  :request-schema=Request
  test.consume_secret(api_key: .api_key)
@end
pipeline.handle
`
	_, err = Execute(context.Background(), cfg, source, "diagnostic-secret.nflow", map[string]any{"api_key": canary})
	if err == nil {
		t.Fatal("Execute succeeded, want the action error")
	}
	if !inInvocationOK || inInvocation.Code != string(xerr.KindInternal) {
		t.Fatalf("live in-invocation diagnostic = %#v, ok=%t", inInvocation, inInvocationOK)
	}
	got, ok := SanitizedDiagnosticOf(context.Background(), err)
	if !ok {
		t.Fatal("SanitizedDiagnosticOf failed after Execute returned and cleared its scrubber")
	}
	if got.Code != string(xerr.KindInternal) || got.Stage != "run" || len(got.CallFrames) == 0 {
		t.Fatalf("post-execution diagnostic = %#v", got)
	}
	if got.Position == nil || got.Position.Module == "" || got.Position.Line <= 0 || strings.Contains(got.Position.Module, canary) || strings.Contains(got.Position.Module, `C:\`) {
		t.Fatalf("post-execution source position = %#v", got.Position)
	}
	foundActionFrame := false
	for _, frame := range got.CallFrames {
		if frame.Action != "test.consume_secret" {
			continue
		}
		foundActionFrame = true
		if frame.Position != nil && (strings.Contains(frame.Position.Module, canary) || strings.Contains(frame.Position.Module, `C:\`)) {
			t.Errorf("post-execution action frame position = %#v", frame.Position)
		}
	}
	if !foundActionFrame {
		t.Fatalf("post-execution diagnostic lost the failing action frame: %#v", got.CallFrames)
	}
	encoded, marshalErr := json.Marshal(got)
	if marshalErr != nil {
		t.Fatalf("json.Marshal: %v", marshalErr)
	}
	if strings.Contains(string(encoded), canary) || strings.Contains(string(encoded), "downstream failure") || strings.Contains(string(encoded), "C:") {
		t.Fatalf("post-execution diagnostic leaked the runtime error: %s", encoded)
	}

	prepared, err := Preflight(context.Background(), cfg, source, "diagnostic-secret.nflow")
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	inInvocationOK = false
	_, err = ExecutePrepared(context.Background(), cfg, prepared, EntryPoint{
		Name:    "pipeline.handle",
		Payload: map[string]any{"api_key": canary},
	})
	if err == nil {
		t.Fatal("ExecutePrepared succeeded, want the action error")
	}
	preparedDiagnostic, ok := SanitizedDiagnosticOf(context.Background(), err)
	if !ok || preparedDiagnostic.Code != string(xerr.KindInternal) || preparedDiagnostic.Stage != "run" || len(preparedDiagnostic.CallFrames) == 0 || preparedDiagnostic.Position == nil {
		t.Fatalf("ExecutePrepared post-return diagnostic = %#v, ok=%t", preparedDiagnostic, ok)
	}
	preparedJSON, marshalErr := json.Marshal(preparedDiagnostic)
	if marshalErr != nil {
		t.Fatalf("json.Marshal ExecutePrepared diagnostic: %v", marshalErr)
	}
	if strings.Contains(string(preparedJSON), canary) || strings.Contains(string(preparedJSON), "downstream failure") || strings.Contains(string(preparedJSON), "C:") {
		t.Fatalf("ExecutePrepared diagnostic leaked source or error data: %s", preparedJSON)
	}
}

func TestCompileReturnsMinimalSafeDiagnosticSnapshot(t *testing.T) {
	t.Parallel()

	const canary = "compile-diagnostic-source-canary"
	_, err := Compile(context.Background(), Config{}, "@unsupported "+canary, "/private/"+canary+".nflow")
	if err == nil {
		t.Fatal("Compile succeeded for an unsupported directive")
	}
	got, ok := SanitizedDiagnosticOf(context.Background(), err)
	if !ok {
		t.Fatal("SanitizedDiagnosticOf failed for a Compile error after return")
	}
	if got.Code != diagnosticFallbackCode || got.Stage != "compile" {
		t.Fatalf("minimal compile diagnostic = %#v", got)
	}
	encoded, marshalErr := json.Marshal(got)
	if marshalErr != nil {
		t.Fatalf("json.Marshal: %v", marshalErr)
	}
	if strings.Contains(string(encoded), canary) || strings.Contains(string(encoded), "/private/") {
		t.Fatalf("minimal compile diagnostic leaked source details: %s", encoded)
	}
}

func TestPreparedPublicAPIsReturnSafeSnapshotsForNilInput(t *testing.T) {
	t.Parallel()

	checks := []struct {
		name string
		run  func() error
	}{
		{
			name: "CompilePrepared",
			run: func() error {
				_, err := CompilePrepared(context.Background(), Config{}, nil)
				return err
			},
		},
		{
			name: "ExecutePrepared",
			run: func() error {
				_, err := ExecutePrepared(context.Background(), Config{}, nil, EntryPoint{})
				return err
			},
		},
		{
			name: "ExecutePreparedSource",
			run: func() error {
				_, err := ExecutePreparedSource(context.Background(), Config{}, nil, nil)
				return err
			},
		},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			err := check.run()
			if err == nil {
				t.Fatal("nil prepared source unexpectedly succeeded")
			}
			got, ok := SanitizedDiagnosticOf(context.Background(), err)
			if !ok || got.Code != diagnosticFallbackCode || got.Stage != "compile" {
				t.Fatalf("post-return diagnostic = %#v, ok=%t", got, ok)
			}
		})
	}
}
