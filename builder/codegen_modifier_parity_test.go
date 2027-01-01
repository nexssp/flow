package builder

import (
	"strings"
	"testing"
	"time"

	"github.com/nexssp/flow/compiler"
)

// TestGeneratedParseModifierInstructionDescriptorParity enumerates the
// SSOT descriptor table and asserts the precompiled builder accepts a
// valid value for every built-in modifier and rejects the invalid
// matrix with the shared descriptor messages. This is the builder-side
// companion to runner's TestModifierParityAcceptance (which exercises
// the generated runner via hand-built instructions): together they pin
// source, builder, and generated-runner behavior to one vocabulary.
func TestGeneratedParseModifierInstructionDescriptorParity(t *testing.T) {
	t.Parallel()
	settings := generatedResilienceSettings{
		retryDefaultMax:         compiler.DefaultRetryMax,
		retryBackoff:            "exponential_jitter",
		retryMinBackoff:         compiler.DefaultRetryMinBackoff,
		retryMaxBackoff:         compiler.DefaultRetryMaxBackoff,
		breakerFailureThreshold: 5,
		breakerResetTimeout:     30 * time.Second,
	}
	valid := map[string]string{
		"timeout":         "5s",
		"retry":           "2",
		"concurrency":     "4",
		"cache":           "1m",
		"coalesce":        "",
		"dedup":           "",
		"idempotent":      "",
		"rate_limit":      "100",
		"circuit_breaker": "payments",
		"name":            "renamed",
		"desc":            "hello",
		"description":     "hello",
		"example":         `{"v":1}`,
		"status":          "201",
		"tag":             "a,b",
		"scope":           "public",
		"read_only":       "",
		"audit":           "",
		"debug":           "",
		"deprecated":      "",
		"strict":          "",
		"lenient":         "",
		"auth":            "",
		"role":            "admin",
		"perm":            "write",
		"feature":         "flag",
	}
	for _, descriptor := range compiler.ModifierDescriptors() {
		raw, ok := valid[descriptor.Name]
		if !ok {
			t.Fatalf("descriptor %q has no valid-value case; add one to TestGeneratedParseModifierInstructionDescriptorParity", descriptor.Name)
		}
		instruction, err := generatedParseModifierInstruction(descriptor.Name, raw, settings)
		if err != nil {
			t.Errorf("%s=%q: %v, want accepted", descriptor.Name, raw, err)
			continue
		}
		if instruction.Name != descriptor.Name {
			t.Errorf("%s: instruction name = %q, want %q", descriptor.Name, instruction.Name, descriptor.Name)
		}
	}
	// Retry defaults and circuit policy are filled from settings.
	retry, err := generatedParseModifierInstruction("retry", "", settings)
	if err != nil {
		t.Fatalf("retry empty: %v", err)
	}
	if retry.IntValue != compiler.DefaultRetryMax {
		t.Errorf("retry empty IntValue = %d, want default %d", retry.IntValue, compiler.DefaultRetryMax)
	}
	breaker, err := generatedParseModifierInstruction("circuit_breaker", "payments", settings)
	if err != nil {
		t.Fatalf("circuit_breaker: %v", err)
	}
	if breaker.CircuitFailureThreshold != 5 || breaker.CircuitResetTimeoutNanos != int64(30*time.Second) {
		t.Errorf("circuit_breaker policy = (%d, %d), want (5, %d)", breaker.CircuitFailureThreshold, breaker.CircuitResetTimeoutNanos, int64(30*time.Second))
	}
}

func TestGeneratedParseModifierInstructionInvalidValues(t *testing.T) {
	t.Parallel()
	settings := generatedResilienceSettings{
		retryDefaultMax:         compiler.DefaultRetryMax,
		retryBackoff:            "exponential_jitter",
		retryMinBackoff:         compiler.DefaultRetryMinBackoff,
		retryMaxBackoff:         compiler.DefaultRetryMaxBackoff,
		breakerFailureThreshold: 5,
		breakerResetTimeout:     30 * time.Second,
	}
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"timeout", "0s", "positive duration"},
		{"timeout", "-1s", "positive duration"},
		{"timeout", "bogus", "expected duration"},
		{"cache", "0s", "positive duration"},
		{"retry", "-1", "non-negative retry count"},
		{"concurrency", "0", "positive limit"},
		{"concurrency", "-2", "positive limit"},
		{"rate_limit", "0", "must be positive"},
		{"rate_limit", "-5", "must be positive"},
		{"scope", "bogus", "invalid scope"},
		{"dedup", "yes", "flag does not take a value"},
		{"tag", "", "at least one value"},
		{"example", "notjson", "JSON"},
	}
	for _, tc := range cases {
		if _, err := generatedParseModifierInstruction(tc.name, tc.raw, settings); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s=%q err = %v, want substring %q", tc.name, tc.raw, err, tc.want)
		}
	}
	// Unknown names keep the embedded-mode hint.
	if _, err := generatedParseModifierInstruction("bogus_modifier", "x", settings); err == nil || !strings.Contains(err.Error(), "--embedded") {
		t.Errorf("unknown modifier err = %v, want --embedded hint", err)
	}
}
