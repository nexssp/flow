package compiler_test

import (
	"testing"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/retry"
)

// TestModifierDescriptorTableIsSSOT pins the descriptor table as the
// single source of truth: names are unique, kinds are set, the
// kernel-owned reserved set is exactly the OwnerKernel descriptors,
// and the retry defaults match extensions/retry's normalized config.
func TestModifierDescriptorTableIsSSOT(t *testing.T) {
	t.Parallel()
	seen := make(map[string]bool)
	for _, descriptor := range compiler.ModifierDescriptors() {
		if descriptor.Name == "" {
			t.Fatal("descriptor with empty name")
		}
		if seen[descriptor.Name] {
			t.Fatalf("duplicate descriptor %q", descriptor.Name)
		}
		seen[descriptor.Name] = true
		if compiler.RequiredModifierOwner(descriptor.Name) != descriptor.Owner {
			t.Fatalf("descriptor %q owner = %v, RequiredModifierOwner = %v",
				descriptor.Name, descriptor.Owner, compiler.RequiredModifierOwner(descriptor.Name))
		}
		if byName, ok := compiler.ModifierDescriptorByName(descriptor.Name); !ok || byName != descriptor {
			t.Fatalf("ModifierDescriptorByName(%q) = %#v, %t, want %#v", descriptor.Name, byName, ok, descriptor)
		}
	}
	// The stale "breaker" name must not be reserved anymore; the
	// canonical name is circuit_breaker.
	if owner := compiler.RequiredModifierOwner("breaker"); owner != compiler.OwnerBundle {
		t.Fatalf("RequiredModifierOwner(breaker) = %v, want OwnerBundle (stale name removed)", owner)
	}
	if owner := compiler.RequiredModifierOwner("circuit_breaker"); owner != compiler.OwnerKernel {
		t.Fatalf("RequiredModifierOwner(circuit_breaker) = %v, want OwnerKernel", owner)
	}
	// Retry defaults: descriptor constants must equal retry.Config
	// normalization, so modifiers_core, the retry/resilience
	// advisors, and the precompiled builder all share one policy.
	normalized := retry.Config{}.Normalized()
	if normalized.DefaultMax != compiler.DefaultRetryMax {
		t.Fatalf("retry default_max = %d, descriptor = %d", normalized.DefaultMax, compiler.DefaultRetryMax)
	}
	if normalized.MinBackoff != compiler.DefaultRetryMinBackoff {
		t.Fatalf("retry min_backoff = %s, descriptor = %s", normalized.MinBackoff, compiler.DefaultRetryMinBackoff)
	}
	if normalized.MaxBackoff != compiler.DefaultRetryMaxBackoff {
		t.Fatalf("retry max_backoff = %s, descriptor = %s", normalized.MaxBackoff, compiler.DefaultRetryMaxBackoff)
	}
	if normalized.Backoff != retry.BackoffExponentialJitter {
		t.Fatalf("retry backoff kind = %q, want exponential_jitter (the descriptor default kind)", normalized.Backoff)
	}
}

func TestValidateModifierDescriptorValueParityRules(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		value string
		valid bool
	}{
		{"timeout", "5s", true},
		{"timeout", "0s", false},
		{"timeout", "-1s", false},
		{"timeout", "bogus", false},
		{"cache", "1m", true},
		{"cache", "0s", false},
		{"retry", "", true},
		{"retry", "0", true},
		{"retry", "3", true},
		{"retry", "-1", false},
		{"retry", "abc", false},
		{"concurrency", "4", true},
		{"concurrency", "0", false},
		{"concurrency", "-2", false},
		{"rate_limit", "10", true},
		{"rate_limit", "0", false},
		{"rate_limit", "-5", false},
		{"scope", "public", true},
		{"scope", "PUBLIC", true},
		{"scope", "bogus", false},
		{"name", "anything", true},
	} {
		err := compiler.ValidateModifierDescriptorValue(tc.name, tc.value)
		if tc.valid && err != nil {
			t.Errorf("%s=%q: unexpected error %v", tc.name, tc.value, err)
		}
		if !tc.valid && err == nil {
			t.Errorf("%s=%q: want rejection, got nil", tc.name, tc.value)
		}
	}
}
