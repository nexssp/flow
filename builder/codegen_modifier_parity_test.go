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
		"once":            "",
		"hedge":           "200ms",
		"exclusive":       "",
		"leader":          "",
		"transactional":   "",
		"tenant":          "",
		"role-any":        "admin,auditor",
		"feature-any":     "beta,premium",
	}
	for _, descriptor := range compiler.ModifierDescriptors() {
		// :compensate is saga syntax rejected outright by the builder
		// parse (covered by the invalid table below); it has no valid
		// standalone value.
		if descriptor.Name == "compensate" {
			continue
		}
		raw, ok := valid[descriptor.Name]
		if !ok {
			t.Fatalf("descriptor %q has no valid-value case; add one to TestGeneratedParseModifierInstructionDescriptorParity", descriptor.Name)
		}
		instruction, err := generatedParseModifierInstruction(descriptor.Name, raw, nil, settings)
		if err != nil {
			t.Errorf("%s=%q: %v, want accepted", descriptor.Name, raw, err)
			continue
		}
		if instruction.Name != descriptor.Name {
			t.Errorf("%s: instruction name = %q, want %q", descriptor.Name, instruction.Name, descriptor.Name)
		}
	}
	// Retry defaults and circuit policy are filled from settings.
	retry, err := generatedParseModifierInstruction("retry", "", nil, settings)
	if err != nil {
		t.Fatalf("retry empty: %v", err)
	}
	if retry.IntValue != compiler.DefaultRetryMax {
		t.Errorf("retry empty IntValue = %d, want default %d", retry.IntValue, compiler.DefaultRetryMax)
	}
	breaker, err := generatedParseModifierInstruction("circuit_breaker", "payments", nil, settings)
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
		if _, err := generatedParseModifierInstruction(tc.name, tc.raw, nil, settings); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s=%q err = %v, want substring %q", tc.name, tc.raw, err, tc.want)
		}
	}
	// Unknown names keep the embedded-mode hint.
	if _, err := generatedParseModifierInstruction("bogus_modifier", "x", nil, settings); err == nil || !strings.Contains(err.Error(), "--embedded") {
		t.Errorf("unknown modifier err = %v, want --embedded hint", err)
	}
}

// TestGeneratedParseModifierInstructionParams pins the parenthesized
// parameter forms (Step 6): :idempotent knobs land on the instruction,
// explicit :circuit_breaker parameters override the @require
// settings field by field, and parameters on modifiers that do not
// accept them are rejected instead of silently dropped.
func TestGeneratedParseModifierInstructionParams(t *testing.T) {
	t.Parallel()
	settings := generatedResilienceSettings{
		retryDefaultMax:         compiler.DefaultRetryMax,
		retryBackoff:            "exponential_jitter",
		retryMinBackoff:         compiler.DefaultRetryMinBackoff,
		retryMaxBackoff:         compiler.DefaultRetryMaxBackoff,
		breakerFailureThreshold: 5,
		breakerResetTimeout:     30 * time.Second,
	}

	knobs, err := generatedParseModifierInstruction("idempotent", "", map[string]string{
		"ttl": "24h", "lease": "30s", "flight": "45s", "flights": "128",
	}, settings)
	if err != nil {
		t.Fatalf("idempotent knobs: %v", err)
	}
	if knobs.IdempotencyTTLNanos != int64(24*time.Hour) ||
		knobs.IdempotencyLeaseTTLNanos != int64(30*time.Second) ||
		knobs.IdempotencyFlightTimeoutNanos != int64(45*time.Second) ||
		knobs.IdempotencyMaxConcurrentFlights != 128 {
		t.Errorf("idempotent knobs = (%d, %d, %d, %d), want (24h, 30s, 45s, 128) in nanos/count",
			knobs.IdempotencyTTLNanos, knobs.IdempotencyLeaseTTLNanos,
			knobs.IdempotencyFlightTimeoutNanos, knobs.IdempotencyMaxConcurrentFlights)
	}
	// The emitted Go literal must use the runner.GeneratedModifier
	// field names verbatim, so a rename on either side fails here
	// instead of breaking generated code at compile time.
	expr := generatedModifierInstructionsExpression([]generatedModifierInstruction{knobs})
	for _, field := range []string{
		"IdempotencyTTLNanos:", "IdempotencyLeaseTTLNanos:",
		"IdempotencyFlightTimeoutNanos:", "IdempotencyMaxConcurrentFlights:",
	} {
		if !strings.Contains(expr, field) {
			t.Errorf("emitted expression %q missing field %q", expr, field)
		}
	}

	// Bare :idempotent keeps zero knobs (kernel defaults downstream).
	bare, err := generatedParseModifierInstruction("idempotent", "", nil, settings)
	if err != nil {
		t.Fatalf("idempotent bare: %v", err)
	}
	if bare.IdempotencyTTLNanos != 0 || bare.IdempotencyLeaseTTLNanos != 0 ||
		bare.IdempotencyFlightTimeoutNanos != 0 || bare.IdempotencyMaxConcurrentFlights != 0 {
		t.Errorf("bare idempotent knobs = %+v, want all zero", bare)
	}

	// Explicit circuit parameters override settings field by field.
	breaker, err := generatedParseModifierInstruction("circuit_breaker", "payments", map[string]string{
		"threshold": "3",
	}, settings)
	if err != nil {
		t.Fatalf("circuit_breaker params: %v", err)
	}
	if breaker.StringValue != "payments" {
		t.Errorf("circuit_breaker key = %q, want legacy value %q", breaker.StringValue, "payments")
	}
	if breaker.CircuitFailureThreshold != 3 {
		t.Errorf("threshold = %d, want DSL override 3", breaker.CircuitFailureThreshold)
	}
	if breaker.CircuitResetTimeoutNanos != int64(30*time.Second) {
		t.Errorf("reset = %d, want settings value %d", breaker.CircuitResetTimeoutNanos, int64(30*time.Second))
	}

	invalid := []struct {
		name   string
		raw    string
		params map[string]string
		want   string
	}{
		{"idempotent", "", map[string]string{"bogus": "1"}, "unknown idempotent parameter"},
		{"idempotent", "", map[string]string{"ttl": "0s"}, "positive duration"},
		{"idempotent", "", map[string]string{"flights": "0"}, "positive count"},
		{"circuit_breaker", "", map[string]string{"bogus": "1"}, "unknown circuit_breaker parameter"},
		{"circuit_breaker", "", map[string]string{"threshold": "-1"}, "positive count"},
		{"circuit_breaker", "", map[string]string{"reset": "0s"}, "positive duration"},
		{"retry", "2", map[string]string{"n": "2"}, "does not accept parameters"},
		{"timeout", "5s", map[string]string{"x": "1"}, "does not accept parameters"},
		{"once", "", map[string]string{"x": "1"}, "does not accept parameters"},
		{"hedge", "100ms", map[string]string{"x": "1"}, "does not accept parameters"},
		{"transactional", "", map[string]string{"x": "1"}, "does not accept parameters"},
		{"exclusive", "", map[string]string{"bogus": "1"}, "unknown lock parameter"},
		{"exclusive", "", map[string]string{"ttl": "0s"}, "positive duration"},
		{"leader", "", map[string]string{"bogus": "1"}, "unknown lock parameter"},
		{"hedge", "0s", nil, "positive duration"},
		{"compensate", "", nil, "only valid inside a saga"},
	}
	for _, tc := range invalid {
		if _, err := generatedParseModifierInstruction(tc.name, tc.raw, tc.params, settings); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s params=%v err = %v, want substring %q", tc.name, tc.params, err, tc.want)
		}
	}
	// Lock TTL: explicit ttl folds into LockTTLNanos and is emitted
	// verbatim; the bare flag keeps zero (runner resolves
	// compiler.DefaultLockTTL), exactly like the source advisor.
	lock, err := generatedParseModifierInstruction("exclusive", "", map[string]string{"ttl": "10s"}, settings)
	if err != nil {
		t.Fatalf("exclusive ttl: %v", err)
	}
	if lock.LockTTLNanos != int64(10*time.Second) {
		t.Errorf("exclusive LockTTLNanos = %d, want %d", lock.LockTTLNanos, int64(10*time.Second))
	}
	lockExpr := generatedModifierInstructionsExpression([]generatedModifierInstruction{lock})
	if !strings.Contains(lockExpr, "LockTTLNanos:") {
		t.Errorf("emitted expression %q missing field %q", lockExpr, "LockTTLNanos:")
	}
	bareLock, err := generatedParseModifierInstruction("leader", "", nil, settings)
	if err != nil {
		t.Fatalf("leader bare: %v", err)
	}
	if bareLock.LockTTLNanos != 0 {
		t.Errorf("bare leader LockTTLNanos = %d, want 0 (runner default)", bareLock.LockTTLNanos)
	}
}
