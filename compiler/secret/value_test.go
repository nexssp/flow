package secret

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xerr"
)

type testRequest struct {
	APIKey  Value  `json:"api_key"`
	Message string `json:"message"`
}

func TestValueDoesNotFormatOrSerializeContents(t *testing.T) {
	value := New("sensitive-canary")
	if got := fmt.Sprint(value); got != Redacted {
		t.Fatalf("fmt.Sprint(secret) = %q, want %q", got, Redacted)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal(secret): %v", err)
	}
	if got := string(encoded); got != `"[REDACTED]"` {
		t.Fatalf("JSON secret = %s, want redaction marker", got)
	}
	var decoded Value
	if err := json.Unmarshal([]byte(`"sensitive-canary"`), &decoded); err == nil {
		t.Fatal("JSON unmarshal unexpectedly created a Secret from a source literal")
	}
}

func TestFitsTypeRequiresNominalSecretField(t *testing.T) {
	target := reflect.TypeFor[testRequest]()
	if !FitsType(target, target) {
		t.Fatal("identical typed Secret request should fit")
	}
	if FitsType(target, reflect.TypeFor[map[string]any]()) {
		t.Fatal("Secret request unexpectedly fits an untyped map")
	}
	if got := WithoutSecrets(target); got == target || TypeContains(got) {
		t.Fatalf("WithoutSecrets(%v) = %v, want a distinct secret-free type", target, got)
	}
	if !FitsValue(map[string]any{"api_key": New("sensitive-canary")}, target) {
		t.Fatal("map payload with the exact typed Secret field should fit the schema request")
	}
	if FitsValue(map[string]any{"api_key": "sensitive-canary"}, target) {
		t.Fatal("plain string unexpectedly fits a typed Secret field")
	}
}

func TestSecretTypeProjectionCachesResults(t *testing.T) {
	target := reflect.TypeFor[testRequest]()
	if got, again := WithoutSecrets(target), WithoutSecrets(target); got != again {
		t.Fatalf("WithoutSecrets returned distinct types for one input: %v vs %v", got, again)
	}
	if got, again := WireType(target), WireType(target); got != again {
		t.Fatalf("WireType returned distinct types for one input: %v vs %v", got, again)
	}
}

func TestSanitizeWithSourcesRedactsTypedSecretAndEcho(t *testing.T) {
	const token = "sensitive-canary"
	input := map[string]any{"api_key": New(token)}
	output := map[string]any{"body": "server echoed: " + token}
	got, err := json.Marshal(SanitizeWithSources(output, input))
	if err != nil {
		t.Fatalf("marshal sanitized event: %v", err)
	}
	if strings.Contains(string(got), token) || !strings.Contains(string(got), Redacted) {
		t.Fatalf("sanitized event leaked or omitted marker: %s", got)
	}
	sanitized, ok := SanitizeWithSources(input, input).(map[string]any)
	if !ok {
		t.Fatalf("sanitized Secret payload type = %T, want map[string]any", SanitizeWithSources(input, input))
	}
	if got := sanitized["api_key"]; got != Redacted {
		t.Fatalf("typed Secret event field = %#v, want %q", got, Redacted)
	}
}

func TestSanitizeErrorRedactsSecretContents(t *testing.T) {
	const token = "sensitive-canary"
	err := SanitizeError(fmt.Errorf("request failed with %s", token), New(token))
	if err == nil || strings.Contains(err.Error(), token) || !strings.Contains(err.Error(), Redacted) {
		t.Fatalf("sanitized error = %v, want the token redacted", err)
	}
}

func TestSanitizeErrorPreservesKindWhenSecretIsNotEchoed(t *testing.T) {
	original := xerr.Unauthorized("invalid API key")
	sanitized := SanitizeError(original, New("sensitive-canary"))
	if sanitized.Error() != original.Error() {
		t.Fatalf("sanitized error = %v, want original message %v", sanitized, original)
	}
	if got := xerr.From(sanitized).Kind; got != xerr.KindUnauthorized {
		t.Fatalf("sanitized error kind = %q, want %q", got, xerr.KindUnauthorized)
	}
}

func TestSanitizeErrorRedactsEchoAndPreservesKindWithoutCause(t *testing.T) {
	const token = "sensitive-canary"
	original := &xerr.AppError{
		Kind:    xerr.KindUnauthorized,
		Message: "key rejected: " + token,
		Cause:   fmt.Errorf("nested error also includes %s", token),
	}
	sanitized := SanitizeError(original, New(token))
	if strings.Contains(sanitized.Error(), token) || !strings.Contains(sanitized.Error(), Redacted) {
		t.Fatalf("sanitized error = %v, want echoed token redacted", sanitized)
	}
	classified := xerr.From(sanitized)
	if classified.Kind != xerr.KindUnauthorized {
		t.Fatalf("sanitized error kind = %q, want %q", classified.Kind, xerr.KindUnauthorized)
	}
	if classified.Cause != nil {
		t.Fatalf("sanitized error retained original cause: %v", classified.Cause)
	}
}

func TestSanitizeErrorFallsBackToRedactedErrorWhenMessageIsEmpty(t *testing.T) {
	const token = "sensitive-canary"
	original := &xerr.AppError{
		Kind:  xerr.KindUnauthorized,
		Cause: fmt.Errorf("remote service echoed %s", token),
	}
	if !strings.Contains(original.Error(), token) {
		t.Fatalf("test error = %v, want the cause to echo the token", original)
	}

	sanitized := SanitizeError(original, New(token))
	if strings.Contains(sanitized.Error(), token) || !strings.Contains(sanitized.Error(), Redacted) {
		t.Fatalf("sanitized error = %v, want the redacted fallback message", sanitized)
	}
	if got := xerr.From(sanitized).Kind; got != xerr.KindUnauthorized {
		t.Fatalf("sanitized error kind = %q, want %q", got, xerr.KindUnauthorized)
	}
}

func TestSanitizeBoundaryRedactsRawWireSecretAndEchoes(t *testing.T) {
	const token = "sensitive-canary"
	request := map[string]any{"api_key": token, "message": "safe"}
	sanitized, values := SanitizeBoundary(request, reflect.TypeFor[testRequest]())
	fields, ok := sanitized.(map[string]any)
	if !ok {
		t.Fatalf("sanitized request type = %T, want map[string]any", sanitized)
	}
	if fields["api_key"] != Redacted || fields["message"] != "safe" {
		t.Fatalf("sanitized request = %#v, want redacted key and preserved safe field", fields)
	}
	if len(values) != 1 || values[0] != token {
		t.Fatalf("extracted secret values = %#v, want the one schema Secret", values)
	}
	response := SanitizeWithSecretValues(map[string]any{"body": "server echoed " + token}, values...)
	if strings.Contains(fmt.Sprint(response), token) || !strings.Contains(fmt.Sprint(response), Redacted) {
		t.Fatalf("sanitized response leaked the schema Secret: %#v", response)
	}
	err := SanitizeErrorWithSecretValues(fmt.Errorf("failure echoed %s", token), values...)
	if strings.Contains(err.Error(), token) || !strings.Contains(err.Error(), Redacted) {
		t.Fatalf("sanitized wire Secret error = %v", err)
	}
}

func TestSanitizeWithSecretValuesFailsClosedForUnmarshalableData(t *testing.T) {
	const token = "sensitive-canary"
	cycle := map[string]any{"body": token}
	cycle["cycle"] = cycle
	if got := SanitizeWithSecretValues(cycle, token); got != Redacted {
		t.Fatalf("unmarshalable secret-bearing payload = %#v, want redaction marker", got)
	}
}

func TestSanitizeWithSecretValuesPreservesJSONNumberTypes(t *testing.T) {
	const token = "typed-number-canary"
	input := map[string]any{"body": "echo " + token, "count": 77}
	sanitized, ok := SanitizeWithSecretValues(input, token).(map[string]any)
	if !ok {
		t.Fatalf("sanitized value type = %T, want map[string]any", SanitizeWithSecretValues(input, token))
	}
	if sanitized["count"] != 77 {
		t.Fatalf("sanitized number = %#v (%T), want int 77", sanitized["count"], sanitized["count"])
	}
	body, isString := sanitized["body"].(string)
	if !isString || body == input["body"] || !strings.Contains(body, Redacted) {
		t.Fatalf("sanitized body = %#v, want echoed token redacted", sanitized["body"])
	}
	if input["body"] != "echo "+token {
		t.Fatal("sanitizer mutated the input map")
	}
}

func TestScrubberPreservesNonSecretPointerWhenEmpty(t *testing.T) {
	type output struct {
		Message string
	}
	value := &output{Message: "ordinary result"}
	scrubbed := NewScrubber().Sanitize(value)
	got, ok := scrubbed.(*output)
	if !ok {
		t.Fatalf("scrubbed output type = %T, want *output", scrubbed)
	}
	if got != value {
		t.Fatalf("scrubbed pointer = %p, want original %p", got, value)
	}
}

func TestScrubberCapturesAndClearsTypedSecretValues(t *testing.T) {
	const token = "sensitive-canary"
	scrubber := NewScrubber()
	scrubber.Capture(map[string]any{"api_key": New(token)}, nil)
	output := scrubber.Sanitize(map[string]any{"body": "server echoed " + token})
	encoded, err := json.Marshal(output)
	if err != nil {
		t.Fatalf("marshal scrubbed output: %v", err)
	}
	if strings.Contains(string(encoded), token) || !strings.Contains(string(encoded), Redacted) {
		t.Fatalf("scrubbed output leaked or omitted marker: %s", encoded)
	}
	scrubber.Clear()
	if got := scrubber.Sanitize("ordinary value " + token); got != "ordinary value "+token {
		t.Fatalf("cleared scrubber retained values: %#v", got)
	}
}

type containsCycleNode struct {
	Next  *containsCycleNode
	Token Value
}

type containsPlainCycleNode struct {
	Next *containsPlainCycleNode
}

type containsPlainRequest struct {
	Message string
}

type containsNamedString string

func TestContainsPreservesSecretDetectionAndCycles(t *testing.T) {
	var typedNilSecret *Value
	var typedNilSecretPointerPointer **Value
	secretValue := New("secret")
	secretPointer := &secretValue
	secretPointerPointer := &secretPointer
	mapCycle := map[string]any{}
	mapCycle["cycle"] = mapCycle
	sliceCycle := make([]any, 1)
	sliceCycle[0] = sliceCycle
	secretMapCycle := map[string]any{}
	secretMapCycle["cycle"] = secretMapCycle
	secretMapCycle["token"] = New("nested-secret")
	secretSliceCycle := make([]any, 2)
	secretSliceCycle[0] = secretSliceCycle
	secretSliceCycle[1] = New("nested-secret")
	pointerCycle := &containsCycleNode{}
	pointerCycle.Next = pointerCycle
	pointerCycle.Token = New("secret")
	plainPointerCycle := &containsPlainCycleNode{}
	plainPointerCycle.Next = plainPointerCycle

	tests := []struct {
		name  string
		value any
		want  bool
	}{
		{name: "nil"},
		{name: "string", value: "ordinary", want: false},
		{name: "bool", value: true, want: false},
		{name: "number", value: int64(42), want: false},
		{name: "named scalar", value: containsNamedString("ordinary"), want: false},
		{name: "secret value", value: New("secret"), want: true},
		{name: "typed nil secret pointer", value: typedNilSecret, want: true},
		{name: "typed nil **Value", value: typedNilSecretPointerPointer, want: true},
		{name: "secret pointer", value: func() *Value { value := New("secret"); return &value }(), want: true},
		{name: "**Value secret", value: secretPointerPointer, want: true},
		{name: "secret in struct", value: testRequest{APIKey: New("secret")}, want: true},
		{name: "empty typed secret field", value: testRequest{}, want: true},
		{name: "secret map key", value: map[Value]string{New("secret"): "ordinary"}, want: true},
		{name: "nested secret", value: map[string]any{"items": []any{New("secret")}}, want: true},
		{name: "secret in array", value: [1]any{New("secret")}, want: true},
		{name: "nil non-secret pointer", value: (*containsPlainCycleNode)(nil), want: false},
		{name: "nil map", value: map[string]any(nil), want: false},
		{name: "nil slice", value: []any(nil), want: false},
		{name: "plain struct", value: containsPlainRequest{Message: "ordinary"}, want: false},
		{name: "map cycle", value: mapCycle, want: false},
		{name: "slice cycle", value: sliceCycle, want: false},
		{name: "pointer cycle", value: plainPointerCycle, want: false},
		{name: "secret in map cycle", value: secretMapCycle, want: true},
		{name: "secret in slice cycle", value: secretSliceCycle, want: true},
		{name: "secret in pointer cycle", value: pointerCycle, want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Contains(tc.value); got != tc.want {
				t.Fatalf("Contains(%#v) = %t, want %t", tc.value, got, tc.want)
			}
		})
	}
}

func TestContainsScalarValuesDoNotAllocate(t *testing.T) {
	var typedNilSecret *Value
	var typedNilSecretPointerPointer **Value
	secretValue := New("secret")
	secretPointer := &secretValue
	secretPointerPointer := &secretPointer
	tests := []struct {
		name  string
		value any
		want  bool
	}{
		{name: "nil"},
		{name: "string", value: "ordinary"},
		{name: "bool", value: true},
		{name: "int", value: int(1)},
		{name: "int8", value: int8(1)},
		{name: "int16", value: int16(1)},
		{name: "int32", value: int32(1)},
		{name: "int64", value: int64(1)},
		{name: "uint", value: uint(1)},
		{name: "uint8", value: uint8(1)},
		{name: "uint16", value: uint16(1)},
		{name: "uint32", value: uint32(1)},
		{name: "uint64", value: uint64(1)},
		{name: "uintptr", value: uintptr(1)},
		{name: "float32", value: float32(1)},
		{name: "float64", value: float64(1)},
		{name: "complex64", value: complex64(1)},
		{name: "complex128", value: complex128(1)},
		{name: "secret value", value: New("secret"), want: true},
		{name: "typed nil secret pointer", value: typedNilSecret, want: true},
		{name: "**Value secret", value: secretPointerPointer, want: true},
		{name: "typed nil **Value", value: typedNilSecretPointerPointer, want: true},
		{name: "named scalar", value: containsNamedString("ordinary")},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got bool
			if allocations := testing.AllocsPerRun(100, func() {
				got = Contains(tc.value)
			}); allocations != 0 {
				t.Fatalf("Contains(%T) allocations = %g, want 0", tc.value, allocations)
			}
			if got != tc.want {
				t.Fatalf("Contains(%T) = %t, want %t", tc.value, got, tc.want)
			}
		})
	}
}
