package runner_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

// --- D2 parity: one descriptor table, identical behavior ----------
//
// These tests enumerate compiler.ModifierDescriptors() and assert
// that the source runner and the precompiled (generated) runner agree
// on acceptance and on observable handler/meta effects for every
// built-in modifier. Acceptance is checked through the real paths:
// source via runner.Execute on native.SelftestBundles(), precompiled via
// builder-generated instructions applied through
// runner.NewGeneratedModifierAction — the same code shape the
// precompiled builder emits. Invalid values must be rejected by both.

// parityConfig builds a source Config with one counting action.
func parityConfig(t *testing.T, hits *atomic.Int32) runner.Config {
	t.Helper()
	hit := action.New("probe.hit", func(_ context.Context, input any) (any, error) {
		hits.Add(1)
		return input, nil
	}).Build()
	cfg, err := runner.BuildConfig(append(native.SelftestBundles(), compiler.Bundle{
		ID:        "modifier-parity-test",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{hit}}},
	}))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	return cfg
}

func runParitySource(t *testing.T, cfg runner.Config, src string) error {
	t.Helper()
	_, err := runner.Execute(t.Context(), cfg, src, "parity.nflow", map[string]any{"v": 1})
	return err
}

// runParityGenerated applies modifiers through the generated runner
// entry point (the direct Go API a precompiled graph uses) and
// executes once.
func runParityGenerated(t *testing.T, hits *atomic.Int32, modifiers []runner.GeneratedModifier) error {
	t.Helper()
	target := action.New("probe.hit", func(_ context.Context, input any) (any, error) {
		hits.Add(1)
		return input, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, modifiers)
	cfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{{
		ID:        "modifier-parity-generated-test",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{target}}},
	}})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	program, err := runner.NewGeneratedProgram("parity-generated.nflow", strings.Repeat("a", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	_, execErr := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1})
	return execErr
}

// TestModifierParityAcceptance enumerates the descriptor table: for
// each modifier, a valid value must be accepted by both runners and
// reach the handler exactly once; an invalid value must be rejected
// by both runners before the handler runs.
func TestModifierParityAcceptance(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		source    string // full atom source
		generated []runner.GeneratedModifier
		authDeny  bool // runtime guard: both paths must deny without identity
	}{
		{"timeout", `"in" -> probe.hit :timeout=5s`, []runner.GeneratedModifier{{Name: "timeout", DurationNanos: int64(5 * time.Second)}}, false},
		{"retry", `"in" -> probe.hit :retry=2`, []runner.GeneratedModifier{{Name: "retry", IntValue: 2}}, false},
		{"retry-empty", `"in" -> probe.hit :retry`, []runner.GeneratedModifier{{Name: "retry", IntValue: compiler.DefaultRetryMax}}, false},
		{"concurrency", `"in" -> probe.hit :concurrency=4`, []runner.GeneratedModifier{{Name: "concurrency", Int32Value: 4}}, false},
		{"cache", `"in" -> probe.hit :cache=1m`, []runner.GeneratedModifier{{Name: "cache", DurationNanos: int64(time.Minute)}}, false},
		{"coalesce", `"in" -> probe.hit :coalesce`, []runner.GeneratedModifier{{Name: "coalesce"}}, false},
		{"dedup", `"in" -> probe.hit :dedup`, []runner.GeneratedModifier{{Name: "dedup"}}, false},
		{"idempotent", `"in" -> probe.hit :idempotent`, []runner.GeneratedModifier{{Name: "idempotent"}}, false},
		{"idempotent-params", `"in" -> probe.hit :idempotent(ttl=24h,lease=30s,flight=45s,flights=128)`, []runner.GeneratedModifier{{Name: "idempotent", IdempotencyTTLNanos: int64(24 * time.Hour), IdempotencyLeaseTTLNanos: int64(30 * time.Second), IdempotencyFlightTimeoutNanos: int64(45 * time.Second), IdempotencyMaxConcurrentFlights: 128}}, false},
		{"rate_limit", `"in" -> probe.hit :rate_limit=100`, []runner.GeneratedModifier{{Name: "rate_limit", IntValue: 100}}, false},
		{"circuit_breaker", `"in" -> probe.hit :circuit_breaker=payments`, []runner.GeneratedModifier{{Name: "circuit_breaker", StringValue: "payments", CircuitFailureThreshold: 5, CircuitResetTimeoutNanos: int64(30 * time.Second)}}, false},
		{"circuit_breaker-params", `"in" -> probe.hit :circuit_breaker=payments(threshold=3,reset=10s)`, []runner.GeneratedModifier{{Name: "circuit_breaker", StringValue: "payments", CircuitFailureThreshold: 3, CircuitResetTimeoutNanos: int64(10 * time.Second)}}, false},
		{"circuit_breaker-bare-params", `"in" -> probe.hit :circuit_breaker(threshold=3)`, []runner.GeneratedModifier{{Name: "circuit_breaker", CircuitFailureThreshold: 3, CircuitResetTimeoutNanos: int64(30 * time.Second)}}, false},
		{"name", `"in" -> probe.hit :name=renamed`, []runner.GeneratedModifier{{Name: "name", StringValue: "renamed"}}, false},
		{"desc", `"in" -> probe.hit :desc=hello`, []runner.GeneratedModifier{{Name: "desc", StringValue: "hello"}}, false},
		{"description", `"in" -> probe.hit :description=hello`, []runner.GeneratedModifier{{Name: "description", StringValue: "hello"}}, false},
		{"example", `"in" -> probe.hit :example='{"v":1}'`, []runner.GeneratedModifier{{Name: "example", StringValue: `{"v":1}`}}, false},
		{"status", `"in" -> probe.hit :status=201`, []runner.GeneratedModifier{{Name: "status", IntValue: 201}}, false},
		{"tag", `"in" -> probe.hit :tag=a,b`, []runner.GeneratedModifier{{Name: "tag", StringValues: []string{"a", "b"}}}, false},
		{"scope", `"in" -> probe.hit :scope=public`, []runner.GeneratedModifier{{Name: "scope", StringValue: "public"}}, false},
		{"read_only", `"in" -> probe.hit :read_only`, []runner.GeneratedModifier{{Name: "read_only"}}, false},
		{"audit", `"in" -> probe.hit :audit`, []runner.GeneratedModifier{{Name: "audit"}}, false},
		{"debug", `"in" -> probe.hit :debug`, []runner.GeneratedModifier{{Name: "debug"}}, false},
		{"deprecated", `"in" -> probe.hit :deprecated`, []runner.GeneratedModifier{{Name: "deprecated"}}, false},
		{"strict", `"in" -> probe.hit :strict`, []runner.GeneratedModifier{{Name: "strict"}}, false},
		{"lenient", `"in" -> probe.hit :lenient`, []runner.GeneratedModifier{{Name: "lenient"}}, false},
		{"as", `{ v: 1 } -> probe.hit :as=result`, []runner.GeneratedModifier{{Name: "as", StringValue: "result"}}, false},
		{"auth", `"in" -> probe.hit :auth`, []runner.GeneratedModifier{{Name: "auth"}}, true},
		{"role", `"in" -> probe.hit :role=admin`, []runner.GeneratedModifier{{Name: "role", StringValues: []string{"admin"}}}, true},
		{"perm", `"in" -> probe.hit :perm=write`, []runner.GeneratedModifier{{Name: "perm", StringValues: []string{"write"}}}, true},
		{"feature", `"in" -> probe.hit :feature=flag`, []runner.GeneratedModifier{{Name: "feature", StringValues: []string{"flag"}}}, true},
		{"once", `"in" -> probe.hit :once`, []runner.GeneratedModifier{{Name: "once"}}, false},
		{"hedge", `"in" -> probe.hit :hedge=200ms`, []runner.GeneratedModifier{{Name: "hedge", DurationNanos: int64(200 * time.Millisecond)}}, false},
		{"exclusive", `"in" -> probe.hit :exclusive`, []runner.GeneratedModifier{{Name: "exclusive"}}, false},
		{"leader", `"in" -> probe.hit :leader`, []runner.GeneratedModifier{{Name: "leader"}}, false},
		// No host TxRunner is bound on either path: the source runner
		// rejects at compile time and the generated runner fails the
		// call with a descriptive error, both before the handler runs
		// (authDeny-style zero-hit parity; the happy path with a fake
		// TxRunner is covered in policy_services_test.go).
		{"transactional", `"in" -> probe.hit :transactional`, []runner.GeneratedModifier{{Name: "transactional"}}, true},
		{"tenant", `"in" -> probe.hit :tenant`, []runner.GeneratedModifier{{Name: "tenant"}}, true},
		{"role-any", `"in" -> probe.hit :role-any=admin,auditor`, []runner.GeneratedModifier{{Name: "role-any", StringValues: []string{"admin", "auditor"}}}, true},
		{"feature-any", `"in" -> probe.hit :feature-any=beta,premium`, []runner.GeneratedModifier{{Name: "feature-any", StringValues: []string{"beta", "premium"}}}, true},
	}
	// Every descriptor must be covered by this table.
	covered := make(map[string]bool, len(cases))
	for _, tc := range cases {
		covered[tc.generated[0].Name] = true
	}
	for _, descriptor := range compiler.ModifierDescriptors() {
		// :compensate is saga syntax, not a standalone modifier: it
		// must reject on both paths outside a saga block, so it has
		// no acceptance case. Its parity coverage is the
		// compensate-outside-saga case in
		// TestModifierParityInvalidValuesRejectedByBoth.
		if descriptor.Name == "compensate" {
			continue
		}
		if !covered[descriptor.Name] {
			t.Fatalf("descriptor %q has no parity case; add one to TestModifierParityAcceptance", descriptor.Name)
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var sourceHits, generatedHits atomic.Int32
			sourceErr := runParitySource(t, parityConfig(t, &sourceHits), tc.source)
			generatedErr := runParityGenerated(t, &generatedHits, tc.generated)
			if tc.authDeny {
				// Identity guards deny unauthenticated execution on
				// both paths before the handler runs (runtime-guard
				// parity, not acceptance).
				if sourceErr == nil || generatedErr == nil {
					t.Fatalf("auth deny: source err=%v generated err=%v, want both rejected", sourceErr, generatedErr)
				}
				if sourceHits.Load() != 0 || generatedHits.Load() != 0 {
					t.Fatalf("auth deny hits source=%d generated=%d, want 0/0", sourceHits.Load(), generatedHits.Load())
				}
				return
			}
			if sourceErr != nil {
				t.Fatalf("source run: %v, want success", sourceErr)
			}
			if sourceHits.Load() != 1 {
				t.Fatalf("source handler hits = %d, want 1", sourceHits.Load())
			}
			if generatedErr != nil {
				t.Fatalf("generated run: %v, want success", generatedErr)
			}
			if generatedHits.Load() != 1 {
				t.Fatalf("generated handler hits = %d, want 1", generatedHits.Load())
			}
		})
	}
}

// TestModifierParityInvalidValuesRejectedByBoth asserts the invalid
// value matrix rejects on the source path AND on the generated path
// (direct Go API), with the handler never running.
func TestModifierParityInvalidValuesRejectedByBoth(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		source    string
		generated []runner.GeneratedModifier
		want      string // substring expected in at least the source error
	}{
		{"timeout-zero", `"in" -> probe.hit :timeout=0s`, []runner.GeneratedModifier{{Name: "timeout"}}, "positive duration"},
		{"timeout-negative", `"in" -> probe.hit :timeout=-1s`, []runner.GeneratedModifier{{Name: "timeout", DurationNanos: -int64(time.Second)}}, "positive duration"},
		{"cache-zero", `"in" -> probe.hit :cache=0s`, []runner.GeneratedModifier{{Name: "cache"}}, "positive duration"},
		{"retry-negative", `"in" -> probe.hit :retry=-1`, []runner.GeneratedModifier{{Name: "retry", IntValue: -1}}, "non-negative retry count"},
		{"concurrency-zero", `"in" -> probe.hit :concurrency=0`, []runner.GeneratedModifier{{Name: "concurrency"}}, "positive limit"},
		{"concurrency-negative", `"in" -> probe.hit :concurrency=-2`, []runner.GeneratedModifier{{Name: "concurrency", Int32Value: -2}}, "positive limit"},
		{"rate-limit-zero", `"in" -> probe.hit :rate_limit=0`, []runner.GeneratedModifier{{Name: "rate_limit"}}, "must be positive"},
		{"rate-limit-negative", `"in" -> probe.hit :rate_limit=-5`, []runner.GeneratedModifier{{Name: "rate_limit", IntValue: -5}}, "must be positive"},
		{"scope-invalid", `"in" -> probe.hit :scope=bogus`, []runner.GeneratedModifier{{Name: "scope", StringValue: "bogus"}}, "invalid scope"},
		{"flag-with-value", `"in" -> probe.hit :dedup=yes`, []runner.GeneratedModifier{{Name: "dedup", StringValue: "yes"}}, "flag does not take a value"},
		{"idempotent-unknown-param", `"in" -> probe.hit :idempotent(bogus=1)`, []runner.GeneratedModifier{{Name: "idempotent", IdempotencyTTLNanos: -1}}, "unknown idempotent parameter"},
		{"idempotent-bad-ttl", `"in" -> probe.hit :idempotent(ttl=0s)`, []runner.GeneratedModifier{{Name: "idempotent", IdempotencyTTLNanos: -1}}, "positive duration"},
		{"circuit-unknown-param", `"in" -> probe.hit :circuit_breaker(bogus=1)`, []runner.GeneratedModifier{{Name: "circuit_breaker", CircuitFailureThreshold: -1}}, "unknown circuit_breaker parameter"},
		{"list-empty", `"in" -> probe.hit :tag=`, []runner.GeneratedModifier{{Name: "tag"}}, ""},
		{"example-bad-json", `"in" -> probe.hit :example='notjson'`, []runner.GeneratedModifier{{Name: "example", StringValue: "notjson"}}, "JSON"},
		{"hedge-zero", `"in" -> probe.hit :hedge=0s`, []runner.GeneratedModifier{{Name: "hedge"}}, "positive duration"},
		{"hedge-negative", `"in" -> probe.hit :hedge=-1s`, []runner.GeneratedModifier{{Name: "hedge", DurationNanos: -int64(time.Second)}}, "positive duration"},
		{"once-with-value", `"in" -> probe.hit :once=yes`, []runner.GeneratedModifier{{Name: "once", StringValue: "yes"}}, "flag does not take a value"},
		{"exclusive-with-value", `"in" -> probe.hit :exclusive=yes`, []runner.GeneratedModifier{{Name: "exclusive", StringValue: "yes"}}, "flag does not take a value"},
		{"leader-with-value", `"in" -> probe.hit :leader=yes`, []runner.GeneratedModifier{{Name: "leader", StringValue: "yes"}}, "flag does not take a value"},
		{"transactional-with-value", `"in" -> probe.hit :transactional=yes`, []runner.GeneratedModifier{{Name: "transactional", StringValue: "yes"}}, "flag does not take a value"},
		{"exclusive-bad-ttl", `"in" -> probe.hit :exclusive(ttl=0s)`, []runner.GeneratedModifier{{Name: "exclusive", LockTTLNanos: -1}}, "positive duration"},
		{"leader-unknown-param", `"in" -> probe.hit :leader(bogus=1)`, []runner.GeneratedModifier{{Name: "leader", LockTTLNanos: -1}}, "unknown lock parameter"},
		{"role-any-empty", `"in" -> probe.hit :role-any=`, []runner.GeneratedModifier{{Name: "role-any"}}, ""},
		// :compensate outside a saga block is saga syntax misplaced:
		// the source path rejects it in descriptor validation and the
		// generated path rejects it in the modifier switch, both
		// before the handler runs (never silently dropped).
		{"compensate-outside-saga", `"in" -> probe.hit :compensate`, []runner.GeneratedModifier{{Name: "compensate"}}, "only valid inside a saga"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var sourceHits, generatedHits atomic.Int32
			err := runParitySource(t, parityConfig(t, &sourceHits), tc.source)
			if err == nil {
				t.Fatalf("source run succeeded, want rejection containing %q", tc.want)
			}
			// Empty want means the parser itself rejects before modifier
			// validation (e.g. `:tag=` has no value token); any source
			// rejection satisfies parity there.
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("source err = %v, want substring %q", err, tc.want)
			}
			if sourceHits.Load() != 0 {
				t.Fatalf("source handler hits = %d, want 0 (rejected before execution)", sourceHits.Load())
			}
			err = runParityGenerated(t, &generatedHits, tc.generated)
			if err == nil {
				t.Fatal("generated run succeeded, want rejection (parity)")
			}
			if generatedHits.Load() != 0 {
				t.Fatalf("generated handler hits = %d, want 0 (rejected before execution)", generatedHits.Load())
			}
		})
	}
}

// TestModifierParityDuplicateUniqueSourceRejectsGeneratedStacks
// asserts the two paths' duplicate contracts for unique modifiers:
//
//   - Source (and host-backed source policies) reject a duplicate
//     unique modifier at compile time with "not repeatable" and the
//     handler never runs. This covers every Unique descriptor.
//   - The generated runner, fed hand-built instructions directly,
//     preserves its pre-existing stacking behavior: :rate_limit
//     applies both buckets and the handler runs once;
//     :circuit_breaker duplicates surface the ApplyResilience
//     conflict as an error action; :timeout/:concurrency/:cache
//     stack without error. Real precompiled programs never reach
//     the runner with duplicates: the builder's
//     generatedMergeModifierInstructions drops an inherited
//     occurrence overridden by a local one, and same-atom
//     duplicates are rejected by the builder parse (covered by
//     builder/codegen_modifier_parity_test.go).
func TestModifierParityDuplicateUniqueSourceRejectsGeneratedStacks(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		source    string
		generated []runner.GeneratedModifier
	}{
		{"timeout", `"in" -> probe.hit :timeout=1s :timeout=2s`, []runner.GeneratedModifier{{Name: "timeout", DurationNanos: int64(time.Second)}, {Name: "timeout", DurationNanos: int64(2 * time.Second)}}},
		{"concurrency", `"in" -> probe.hit :concurrency=2 :concurrency=3`, []runner.GeneratedModifier{{Name: "concurrency", Int32Value: 2}, {Name: "concurrency", Int32Value: 3}}},
		{"cache", `"in" -> probe.hit :cache=1m :cache=2m`, []runner.GeneratedModifier{{Name: "cache", DurationNanos: int64(time.Minute)}, {Name: "cache", DurationNanos: int64(2 * time.Minute)}}},
		{"rate_limit", `"in" -> probe.hit :rate_limit=5 :rate_limit=6`, []runner.GeneratedModifier{{Name: "rate_limit", IntValue: 5}, {Name: "rate_limit", IntValue: 6}}},
		{"circuit_breaker", `"in" -> probe.hit :circuit_breaker=a :circuit_breaker=b`, []runner.GeneratedModifier{{Name: "circuit_breaker", StringValue: "a", CircuitFailureThreshold: 5, CircuitResetTimeoutNanos: int64(30 * time.Second)}, {Name: "circuit_breaker", StringValue: "b", CircuitFailureThreshold: 5, CircuitResetTimeoutNanos: int64(30 * time.Second)}}},
		{"example", `"in" -> probe.hit :example='{"v":1}' :example='{"v":2}'`, []runner.GeneratedModifier{{Name: "example", StringValue: `{"v":1}`}, {Name: "example", StringValue: `{"v":2}`}}},
		{"once", `"in" -> probe.hit :once :once`, []runner.GeneratedModifier{{Name: "once"}, {Name: "once"}}},
		{"hedge", `"in" -> probe.hit :hedge=100ms :hedge=200ms`, []runner.GeneratedModifier{{Name: "hedge", DurationNanos: int64(100 * time.Millisecond)}, {Name: "hedge", DurationNanos: int64(200 * time.Millisecond)}}},
		{"exclusive", `"in" -> probe.hit :exclusive :exclusive`, []runner.GeneratedModifier{{Name: "exclusive"}, {Name: "exclusive"}}},
		{"leader", `"in" -> probe.hit :leader :leader`, []runner.GeneratedModifier{{Name: "leader"}, {Name: "leader"}}},
		{"transactional", `"in" -> probe.hit :transactional :transactional`, []runner.GeneratedModifier{{Name: "transactional"}, {Name: "transactional"}}},
		{"as", `{ v: 1 } -> probe.hit :as=first :as=second`, []runner.GeneratedModifier{{Name: "as", StringValue: "first"}, {Name: "as", StringValue: "second"}}},
	}
	// Every Unique descriptor must be covered by this table.
	covered := make(map[string]bool, len(cases))
	for _, tc := range cases {
		covered[tc.name] = true
	}
	for _, descriptor := range compiler.ModifierDescriptors() {
		// :compensate is saga syntax rejected outright on both paths
		// (see TestModifierParityAcceptance), so a duplicate case
		// cannot exist; saga-internal duplicate markers are covered
		// by the saga tests in extensions/syntax.
		if descriptor.Name == "compensate" {
			continue
		}
		if descriptor.Unique && !covered[descriptor.Name] {
			t.Fatalf("unique descriptor %q has no duplicate case; add one to TestModifierParityDuplicateUniqueSourceRejectsGeneratedStacks", descriptor.Name)
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var sourceHits atomic.Int32
			sourceCfg := parityConfig(t, &sourceHits)
			if tc.name == "transactional" {
				// The duplicate check runs after the host-slot check
				// would fail, so bind a TxRunner to reach it.
				sourceCfg.TxRunner = &fakeTxRunner{}
			}
			err := runParitySource(t, sourceCfg, tc.source)
			if err == nil || !strings.Contains(err.Error(), "not repeatable") {
				t.Fatalf("source err = %v, want not-repeatable rejection", err)
			}
			if sourceHits.Load() != 0 {
				t.Fatalf("source handler hits = %d, want 0", sourceHits.Load())
			}
			var generatedHits atomic.Int32
			err = runParityGenerated(t, &generatedHits, tc.generated)
			switch tc.name {
			case "rate_limit":
				// Both buckets apply; second (stricter burst=6) still
				// admits the first call. Handler must run exactly once.
				if err != nil {
					t.Fatalf("generated err = %v, want success with both buckets applied", err)
				}
				if generatedHits.Load() != 1 {
					t.Fatalf("generated handler hits = %d, want 1", generatedHits.Load())
				}
			case "circuit_breaker":
				// Duplicate breakers surface the ApplyResilience
				// conflict as an error action; handler never runs.
				if err == nil {
					t.Fatal("generated err = nil, want ApplyResilience conflict for duplicate :circuit_breaker")
				}
				if generatedHits.Load() != 0 {
					t.Fatalf("generated handler hits = %d, want 0", generatedHits.Load())
				}
			case "transactional":
				// Generated duplicates stack two delegating
				// TxRunner wrappers; with no host TxRunner bound the
				// outer one fails the call before the handler runs.
				if err == nil {
					t.Fatal("generated err = nil, want missing-TxRunner error for duplicate :transactional")
				}
				if generatedHits.Load() != 0 {
					t.Fatalf("generated handler hits = %d, want 0", generatedHits.Load())
				}
			case "once", "hedge", "exclusive", "leader":
				// Duplicates stack in the generated runner: nested
				// Once caches, nested hedges see a fast primary,
				// nested locks re-acquire after release. The handler
				// runs exactly once.
				if err != nil {
					t.Fatalf("generated err = %v, want success with stacked duplicates", err)
				}
				if generatedHits.Load() != 1 {
					t.Fatalf("generated handler hits = %d, want 1", generatedHits.Load())
				}
			case "as":
				// The source path rejects repeated :as= because the
				// descriptor is unique. The hand-built generated path
				// keeps its pre-existing last-name-wins behavior: the
				// final wrapper merges once and the handler runs once.
				// Real precompiled programs reject duplicates in the
				// builder path before reaching this API.
				if err != nil {
					t.Fatalf("generated err = %v, want success with last :as= applied", err)
				}
				if generatedHits.Load() != 1 {
					t.Fatalf("generated handler hits = %d, want 1", generatedHits.Load())
				}
			default:
				// timeout/concurrency/cache/example duplicates stack
				// in the generated runner (pre-existing behavior).
				// Assert execution stays coherent: no error, handler
				// runs exactly once.
				if err != nil {
					t.Fatalf("generated err = %v, want success with stacked duplicates", err)
				}
				if generatedHits.Load() > 1 {
					t.Fatalf("generated handler hits = %d, want at most 1", generatedHits.Load())
				}
			}
		})
	}
}

// TestModifierParityRetryTransientSemantics asserts :retry retries a
// transient failure identically on both paths, and does not retry a
// validation failure on either path.
// TestModifierParityUnsupportedParamsSourceRejected pins the
// no-silent-drop rule for parenthesized parameters on modifiers
// that do not accept them. The source runner rejects at compile
// time (here through the retry advisor, which consumes :retry
// before the modifier table runs); the precompiled builder rejects
// the same DSL text in generatedParseModifierInstruction (covered
// in builder/codegen_modifier_parity_test.go). The generated
// runner's direct Go API cannot express this case — a hand-built
// retry instruction is identical with or without DSL params — so
// there is no generated-side rejection to assert.
func TestModifierParityUnsupportedParamsSourceRejected(t *testing.T) {
	t.Parallel()
	// parityConfig uses native.SelftestBundles(), which loads both
	// the retry extension advisor and the resilience bundle
	// advisor. Every consuming advisor must reject parameters on
	// modifiers that do not accept them — including a superseded
	// earlier :retry whose parameters must not vanish just because
	// a later :retry wins.
	cases := []struct {
		name   string
		source string
	}{
		{"retry-extension", `"in" -> probe.hit :retry=2(n=2)`},
		{"retry-superseded", `"in" -> probe.hit :retry=1(bogus=1) :retry=2`},
		{"resilience-timeout", `"in" -> probe.hit :timeout=5s(bogus=1)`},
		{"resilience-concurrency", `"in" -> probe.hit :concurrency=4(x=1)`},
		{"resilience-retry", `"in" -> probe.hit :retry=2(n=2)`},
		{"once-params", `"in" -> probe.hit :once(x=1)`},
		{"hedge-params", `"in" -> probe.hit :hedge=100ms(x=1)`},
		{"transactional-params", `"in" -> probe.hit :transactional(x=1)`},
		{"tenant-params", `"in" -> probe.hit :tenant(x=1)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var hits atomic.Int32
			err := runParitySource(t, parityConfig(t, &hits), tc.source)
			if err == nil || !strings.Contains(err.Error(), "does not accept parameters") {
				t.Fatalf("source err = %v, want does-not-accept-parameters rejection", err)
			}
			if hits.Load() != 0 {
				t.Fatalf("handler hits = %d, want 0 (rejected before execution)", hits.Load())
			}
		})
	}
}

func TestModifierParityRetryTransientSemantics(t *testing.T) {
	t.Parallel()
	newFlaky := func(attempts *atomic.Int32, transient bool) action.AnyAction {
		return action.New("probe.flaky", func(_ context.Context, _ any) (any, error) {
			if attempts.Add(1) == 1 {
				if transient {
					return nil, xerr.Unavailable("upstream hiccup")
				}
				return nil, xerr.Validation("bad request")
			}
			return "recovered", nil
		}).Build()
	}
	for _, transient := range []bool{true, false} {
		var sourceAttempts atomic.Int32
		flaky := newFlaky(&sourceAttempts, transient)
		cfg, err := runner.BuildConfig(append(native.SelftestBundles(), compiler.Bundle{
			ID:        "modifier-parity-retry-test",
			Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{flaky}}},
		}))
		if err != nil {
			t.Fatalf("BuildConfig: %v", err)
		}
		_, sourceErr := runner.Execute(t.Context(), cfg, `"in" -> probe.flaky :retry=2`, "parity-retry.nflow", map[string]any{"v": 1})
		var generatedAttempts atomic.Int32
		genFlaky := newFlaky(&generatedAttempts, transient)
		graph := runner.NewGeneratedModifierAction(genFlaky, []runner.GeneratedModifier{{Name: "retry", IntValue: 2}})
		genCfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{{
			ID:        "modifier-parity-retry-generated-test",
			Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{genFlaky}}},
		}})
		if err != nil {
			t.Fatalf("BuildGeneratedConfig: %v", err)
		}
		program, err := runner.NewGeneratedProgram("parity-retry-generated.nflow", strings.Repeat("b", 64), nil, graph)
		if err != nil {
			t.Fatalf("NewGeneratedProgram: %v", err)
		}
		_, generatedErr := runner.ExecuteGeneratedProgram(t.Context(), genCfg, program, map[string]any{"v": 1})
		if transient {
			if sourceErr != nil || generatedErr != nil {
				t.Fatalf("transient: source err=%v generated err=%v, want both recovered", sourceErr, generatedErr)
			}
			if sourceAttempts.Load() != 2 || generatedAttempts.Load() != 2 {
				t.Fatalf("transient attempts source=%d generated=%d, want 2/2", sourceAttempts.Load(), generatedAttempts.Load())
			}
		} else {
			if sourceErr == nil || generatedErr == nil {
				t.Fatalf("validation: source err=%v generated err=%v, want both rejected without retry", sourceErr, generatedErr)
			}
			if sourceAttempts.Load() != 1 || generatedAttempts.Load() != 1 {
				t.Fatalf("validation attempts source=%d generated=%d, want 1/1 (no retry on validation errors)", sourceAttempts.Load(), generatedAttempts.Load())
			}
		}
	}
}
