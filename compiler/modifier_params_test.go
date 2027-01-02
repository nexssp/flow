package compiler_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nexssp/flow/compiler"
)

// parseAtomForParams parses src and returns the single top-level atom.
func parseAtomForParams(t *testing.T, src string) *compiler.Atom {
	t.Helper()
	expr, err := compiler.NewParser(context.Background(), compiler.NewOperatorTable(), src).Parse()
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	atom, ok := expr.(*compiler.Atom)
	if !ok {
		t.Fatalf("parse %q: got %T, want *compiler.Atom", src, expr)
	}
	return atom
}

// TestModifierParamsAttachToModifier (Step 6) pins the parenthesized
// parameter grammar: ":name(k=v)" parameters land on the modifier's
// own ModifierValue.Params, never in the atom's argument map, and the
// raw modifier spelling (used by explain/catalogs) is unchanged.
func TestModifierParamsAttachToModifier(t *testing.T) {
	t.Parallel()
	cases := []struct {
		src      string
		raw      string
		params   map[string]string
		atomArgs map[string]string
	}{
		{
			src:      "test.effect :idempotent(ttl=24h,lease=30s)",
			raw:      "idempotent",
			params:   map[string]string{"ttl": "24h", "lease": "30s"},
			atomArgs: map[string]string{},
		},
		{
			src:      "test.effect :circuit_breaker(threshold=5,reset=30s)",
			raw:      "circuit_breaker",
			params:   map[string]string{"threshold": "5", "reset": "30s"},
			atomArgs: map[string]string{},
		},
		{
			src:      "test.effect :circuit_breaker=payments(threshold=3)",
			raw:      "circuit_breaker=payments",
			params:   map[string]string{"threshold": "3"},
			atomArgs: map[string]string{},
		},
		{
			// Atom arguments and modifier parameters coexist without
			// merging into one map.
			src:      "test.effect(key=val) :idempotent(ttl=24h)",
			raw:      "idempotent",
			params:   map[string]string{"ttl": "24h"},
			atomArgs: map[string]string{"key": "val"},
		},
		{
			src:      "test.effect :idempotent(ttl=24h) :retry=3",
			raw:      "idempotent",
			params:   map[string]string{"ttl": "24h"},
			atomArgs: map[string]string{},
		},
	}
	for _, tc := range cases {
		atom := parseAtomForParams(t, tc.src)
		if len(atom.ModifierValues) == 0 {
			t.Fatalf("%q: no modifier values", tc.src)
		}
		got := atom.ModifierValues[0]
		if got.Raw != tc.raw {
			t.Errorf("%q: raw = %q, want %q", tc.src, got.Raw, tc.raw)
		}
		if len(got.Params) != len(tc.params) {
			t.Errorf("%q: params = %v, want %v", tc.src, got.Params, tc.params)
		}
		for key, want := range tc.params {
			if got.Params[key] != want {
				t.Errorf("%q: params[%q] = %q, want %q", tc.src, key, got.Params[key], want)
			}
		}
		if len(atom.Params) != len(tc.atomArgs) {
			t.Errorf("%q: atom params = %v, want %v (modifier params must not leak into atom args)", tc.src, atom.Params, tc.atomArgs)
		}
		for key, want := range tc.atomArgs {
			if atom.Params[key] != want {
				t.Errorf("%q: atom params[%q] = %q, want %q", tc.src, key, atom.Params[key], want)
			}
		}
	}

	// Bare and legacy forms carry no params.
	for _, src := range []string{
		"test.effect :idempotent",
		"test.effect :circuit_breaker=payments",
	} {
		atom := parseAtomForParams(t, src)
		if len(atom.ModifierValues[0].Params) != 0 {
			t.Errorf("%q: params = %v, want none", src, atom.ModifierValues[0].Params)
		}
	}

	// A duplicate parameter key is a parse error, not a silent overwrite.
	if _, err := compiler.NewParser(context.Background(), compiler.NewOperatorTable(),
		"test.effect :idempotent(ttl=1h,ttl=2h)").Parse(); err == nil ||
		!strings.Contains(err.Error(), "duplicate modifier parameter") {
		t.Errorf("duplicate param err = %v, want duplicate modifier parameter error", err)
	}
}

// TestParseModifierIdempotencyKnobs pins the SSOT knob parser: valid
// combinations, kernel-default zeros for the empty map, and the
// descriptive rejections shared by every consumer path.
func TestParseModifierIdempotencyKnobs(t *testing.T) {
	t.Parallel()
	knobs, err := compiler.ParseModifierIdempotencyKnobs(map[string]string{
		"ttl": "24h", "lease": "30s", "flight": "45s", "flights": "128",
	})
	if err != nil {
		t.Fatalf("valid knobs: %v", err)
	}
	if knobs.TTL != 24*time.Hour || knobs.LeaseTTL != 30*time.Second ||
		knobs.FlightTimeout != 45*time.Second || knobs.MaxConcurrentFlights != 128 {
		t.Errorf("knobs = %+v, want (24h, 30s, 45s, 128)", knobs)
	}

	zero, err := compiler.ParseModifierIdempotencyKnobs(nil)
	if err != nil {
		t.Fatalf("nil knobs: %v", err)
	}
	if zero != (compiler.IdempotencyKnobs{}) {
		t.Errorf("nil knobs = %+v, want zero (kernel defaults)", zero)
	}

	invalid := []struct {
		params map[string]string
		want   string
	}{
		{map[string]string{"bogus": "1"}, "unknown idempotent parameter"},
		{map[string]string{"ttl": "0s"}, "positive duration"},
		{map[string]string{"ttl": "-1h"}, "positive duration"},
		{map[string]string{"lease": "soon"}, "expected duration"},
		{map[string]string{"flights": "0"}, "positive count"},
		{map[string]string{"flights": "-3"}, "positive count"},
		{map[string]string{"flights": "many"}, "positive count"},
	}
	for _, tc := range invalid {
		if _, err := compiler.ParseModifierIdempotencyKnobs(tc.params); err == nil ||
			!strings.Contains(err.Error(), tc.want) {
			t.Errorf("params=%v err = %v, want substring %q", tc.params, err, tc.want)
		}
	}
}

// TestParseModifierCircuitBreakerParams pins the SSOT breaker parser,
// including the explicit flags that let callers tell "omitted" (host
// configuration applies) apart from an explicit default-equal value.
func TestParseModifierCircuitBreakerParams(t *testing.T) {
	t.Parallel()
	parsed, err := compiler.ParseModifierCircuitBreakerParams(map[string]string{
		"threshold": "3", "reset": "10s",
	})
	if err != nil {
		t.Fatalf("valid params: %v", err)
	}
	if parsed.Threshold != 3 || parsed.ResetTimeout != 10*time.Second ||
		!parsed.ThresholdExplicit || !parsed.ResetExplicit {
		t.Errorf("params = %+v, want (3, 10s, explicit, explicit)", parsed)
	}

	none, err := compiler.ParseModifierCircuitBreakerParams(nil)
	if err != nil {
		t.Fatalf("nil params: %v", err)
	}
	if none.ThresholdExplicit || none.ResetExplicit {
		t.Errorf("nil params = %+v, want no explicit fields", none)
	}

	invalid := []struct {
		params map[string]string
		want   string
	}{
		{map[string]string{"bogus": "1"}, "unknown circuit_breaker parameter"},
		{map[string]string{"threshold": "0"}, "positive count"},
		{map[string]string{"threshold": "-1"}, "positive count"},
		{map[string]string{"threshold": "many"}, "positive count"},
		{map[string]string{"reset": "0s"}, "positive duration"},
		{map[string]string{"reset": "later"}, "expected duration"},
	}
	for _, tc := range invalid {
		if _, err := compiler.ParseModifierCircuitBreakerParams(tc.params); err == nil ||
			!strings.Contains(err.Error(), tc.want) {
			t.Errorf("params=%v err = %v, want substring %q", tc.params, err, tc.want)
		}
	}
}

// TestValidateModifierParamsRejectsUnsupportedModifiers pins the
// no-silent-drop rule: parameters on a modifier that does not accept
// them are a compile error everywhere ValidateModifierParams runs.
func TestValidateModifierParamsRejectsUnsupportedModifiers(t *testing.T) {
	t.Parallel()
	if err := compiler.ValidateModifierParams("retry", map[string]string{"n": "2"}); err == nil ||
		!strings.Contains(err.Error(), "does not accept parameters") {
		t.Errorf("retry params err = %v, want does-not-accept error", err)
	}
	if err := compiler.ValidateModifierParams("retry", nil); err != nil {
		t.Errorf("retry nil params err = %v, want nil", err)
	}
	if err := compiler.ValidateModifierParams("idempotent", map[string]string{"ttl": "1h"}); err != nil {
		t.Errorf("idempotent valid params err = %v, want nil", err)
	}
	if err := compiler.ValidateModifierParams("circuit_breaker", map[string]string{"reset": "10s"}); err != nil {
		t.Errorf("circuit_breaker valid params err = %v, want nil", err)
	}
}

// TestParseModifierLockTTL pins the :exclusive/:leader ttl parser:
// bare params yield DefaultLockTTL, an explicit ttl parses, and an
// unknown sibling key is rejected even alongside a valid ttl
// (regression: returning on the ttl hit made the outcome depend on
// Go map iteration order).
func TestParseModifierLockTTL(t *testing.T) {
	t.Parallel()
	if ttl, err := compiler.ParseModifierLockTTL(nil); err != nil || ttl != compiler.DefaultLockTTL {
		t.Errorf("empty params = %v, %v; want DefaultLockTTL", ttl, err)
	}
	if ttl, err := compiler.ParseModifierLockTTL(map[string]string{"ttl": "10s"}); err != nil || ttl != 10*time.Second {
		t.Errorf("ttl=10s = %v, %v; want 10s", ttl, err)
	}
	for range 20 {
		if _, err := compiler.ParseModifierLockTTL(map[string]string{"ttl": "10s", "bogus": "1"}); err == nil ||
			!strings.Contains(err.Error(), "unknown lock parameter") {
			t.Fatalf("ttl+bogus err = %v, want unknown-lock-parameter rejection", err)
		}
	}
	if _, err := compiler.ParseModifierLockTTL(map[string]string{"ttl": "0s"}); err == nil {
		t.Error("ttl=0s err = nil, want positive-duration rejection")
	}
	if err := compiler.ValidateModifierParams("exclusive", map[string]string{"ttl": "5s", "bogus": "1"}); err == nil {
		t.Error("exclusive ttl+bogus err = nil, want rejection")
	}
}
