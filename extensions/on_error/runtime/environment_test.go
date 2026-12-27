package runtime

import (
	"context"
	"errors"
	"testing"

	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
)

func TestPipelineErrorEnvironmentExposesErrorAndStringKinds(t *testing.T) {
	request := map[string]any{"invoice_id": "INV-1"}
	cause := errors.New("validation cause")
	err := xerr.Validation("invoice is invalid", cause)
	environment := PipelineErrorEnvironment(context.Background(), request, err)
	if input, ok := environment["input"].(map[string]any); !ok || input["invoice_id"] != "INV-1" {
		t.Fatalf("input = %#v, want original request", environment["input"])
	}
	metadata, ok := environment["error"].(map[string]any)
	if !ok {
		t.Fatalf("error = %#v, want map", environment["error"])
	}
	if metadata["kind"] != "Validation" || metadata["message"] != "invoice is invalid" {
		t.Fatalf("error metadata = %#v, want Validation / invoice is invalid", metadata)
	}
	causeValue, ok := metadata["cause"].(error)
	if !ok || !errors.Is(causeValue, cause) {
		t.Fatalf("error cause = %v, want %v", metadata["cause"], cause)
	}
	kinds, ok := environment["xerr"].(map[string]any)
	if !ok || kinds["KindValidation"] != "Validation" {
		t.Fatalf("xerr symbols = %#v, want string kind symbols", environment["xerr"])
	}
}

func TestGeneratedConditionMatched(t *testing.T) {
	for _, test := range []struct {
		name  string
		value any
		err   error
		want  bool
	}{
		{name: "true", value: true, want: true},
		{name: "false", value: false, want: false},
		{name: "non-bool", value: "true", want: false},
		{name: "nil", value: nil, want: false},
		{name: "evaluation error", value: true, err: errors.New("failed"), want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := GeneratedConditionMatched(test.value, test.err); got != test.want {
				t.Fatalf("GeneratedConditionMatched(%#v, %v) = %t, want %t", test.value, test.err, got, test.want)
			}
		})
	}
}

func TestPipelineErrorEnvironmentRespectsLocalXErrSymbols(t *testing.T) {
	ctx := compiler.WithLocalSymbols(context.Background(), map[string]compiler.SymbolNamespace{
		"xerr": {Name: "xerr", Symbols: map[string]any{"KindValidation": "local-validation"}},
	})
	environment := PipelineErrorEnvironment(ctx, nil, xerr.Validation("bad"))
	kinds, ok := environment["xerr"].(map[string]any)
	if !ok || kinds["KindValidation"] != "local-validation" {
		t.Fatalf("xerr symbols = %#v, want local override", environment["xerr"])
	}
}
