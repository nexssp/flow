package projection

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/secret"
)

type secretExpressionInput struct {
	APIKey secret.Value `json:"api_key"`
}

type secretProjectionActionOutput struct {
	Value  secret.Value `json:"value"`
	Digest secret.Value `json:"digest"`
	Hint   string       `json:"hint"`
}

type secretPointerProjectionActionOutput struct {
	Value *secret.Value `json:"value"`
	Nil   *secret.Value `json:"nil"`
}

func TestProjectionPreservesSecretsFromActionBindings(t *testing.T) {
	const valueCanary = "projection-secret-value-canary"
	const digestCanary = "projection-secret-digest-canary"
	ctx := compiler.WithExpressionScope(context.Background(), map[string]any{})
	if err := compiler.BindExpressionValue(ctx, "generated", secretProjectionActionOutput{
		Value:  secret.New(valueCanary),
		Digest: secret.New(digestCanary),
		Hint:   "canary",
	}); err != nil {
		t.Fatalf("bind action output: %v", err)
	}

	got, err := NewExprEvaluator()(ctx, Request{
		Raw:   "value: generated.value, digest: generated.digest, hint: generated.hint",
		Input: map[string]any{},
	})
	if err != nil {
		t.Fatalf("evaluate typed secret projection: %v", err)
	}
	projected, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("projection output type = %T, want map[string]any", got)
	}
	for field, want := range map[string]string{"value": valueCanary, "digest": digestCanary} {
		value, ok := projected[field].(secret.Value)
		if !ok {
			t.Errorf("projected %s type = %T, want secret.Value", field, projected[field])
			continue
		}
		matches := false
		if err := secret.WithValue(value, func(raw []byte) error {
			matches = string(raw) == want
			return nil
		}); err != nil {
			t.Errorf("projected %s did not preserve its value", field)
		} else if !matches {
			t.Errorf("projected %s did not preserve its value", field)
		}
	}
	if projected["hint"] != "canary" {
		t.Errorf("projected hint = %v, want canary", projected["hint"])
	}
}

func TestProjectionNormalizesSecretPointers(t *testing.T) {
	const valueCanary = "pointer-secret-value-canary"
	value := secret.New(valueCanary)
	ctx := compiler.WithExpressionScope(context.Background(), map[string]any{})
	if err := compiler.BindExpressionValue(ctx, "generated", secretPointerProjectionActionOutput{Value: &value}); err != nil {
		t.Fatalf("bind action output: %v", err)
	}

	got, err := NewExprEvaluator()(ctx, Request{
		Raw:   "value: generated.value, nil_value: generated.nil",
		Input: map[string]any{},
	})
	if err != nil {
		t.Fatalf("evaluate pointer secret projection: %v", err)
	}
	projected, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("projection output type = %T, want map[string]any", got)
	}
	projectedValue, ok := projected["value"].(secret.Value)
	if !ok {
		t.Fatalf("projected value type = %T, want secret.Value", projected["value"])
	}
	if err := secret.WithValue(projectedValue, func(raw []byte) error {
		if string(raw) != valueCanary {
			t.Errorf("projected secret = %q, want original value", raw)
		}
		return nil
	}); err != nil {
		t.Fatalf("read projected secret: %v", err)
	}
	if nilValue, exists := projected["nil_value"]; !exists || nilValue != nil {
		t.Fatalf("projected nil secret = %#v (present=%t), want ordinary nil", nilValue, exists)
	}
}

func TestTypedSourceExpressionAllowsOnlySecretPassThrough(t *testing.T) {
	ctx := compiler.TypeAnalysisContext{Input: compiler.TypeDescriptor{Type: reflect.TypeFor[secretExpressionInput]()}}
	passThrough, err := CheckTypedSourceExpression(".api_key", ctx, compiler.Position{})
	if err != nil {
		t.Fatalf("direct Secret pass-through was rejected: %v", err)
	}
	if passThrough.Type != reflect.TypeFor[secret.Value]() {
		t.Fatalf("pass-through type = %v, want secret.Value", passThrough.Type)
	}

	for _, source := range []string{
		`.api_key + "suffix"`,
		`string(.api_key)`,
		`sprintf("%s", .api_key)`,
	} {
		if _, err := CheckTypedSourceExpression(source, ctx, compiler.Position{}); err == nil || !strings.Contains(err.Error(), "secret values cannot be") {
			t.Errorf("expression %q error = %v, want Secret-operation rejection", source, err)
		}
	}
}
