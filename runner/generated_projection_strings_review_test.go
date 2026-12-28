package runner

import (
	"strings"
	"testing"
)

func TestGeneratedProjectionRepeatBoundsAllocatedBytes(t *testing.T) {
	t.Parallel()
	if _, err := GeneratedProjectionStringBuiltin("repeat", strings.Repeat("x", 10_000), 999_999); err == nil ||
		!strings.Contains(err.Error(), "memory budget exceeded") {
		t.Fatalf("oversized repeat error = %v, want memory budget error", err)
	}
	got, err := GeneratedProjectionStringBuiltin("repeat", "ab", 3)
	if err != nil || got != "ababab" {
		t.Fatalf("repeat result = %#v, %v; want ababab", got, err)
	}
}

func TestGeneratedProjectionJoinRejectsNonStringSeparator(t *testing.T) {
	t.Parallel()
	if _, err := GeneratedProjectionStringBuiltin("join", []any{"a", "b"}, 7); err == nil ||
		!strings.Contains(err.Error(), "separator must be a string") {
		t.Fatalf("join with numeric separator error = %v, want separator type error", err)
	}
	got, err := GeneratedProjectionStringBuiltin("join", []any{"a", "b"}, "-")
	if err != nil || got != "a-b" {
		t.Fatalf("join result = %#v, %v; want a-b", got, err)
	}
}

func TestGeneratedProjectionRegexpIsCachedAndBounded(t *testing.T) {
	t.Parallel()
	first, err := generatedProjectionRegexp("^cached-[0-9]+$")
	if err != nil {
		t.Fatal(err)
	}
	second, err := generatedProjectionRegexp("^cached-[0-9]+$")
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("compiled regexp was not reused from the bounded cache")
	}
	projectionRegexCache.Lock()
	count := len(projectionRegexCache.entries)
	projectionRegexCache.Unlock()
	if count > maxCachedProjectionRegexes {
		t.Fatalf("projection regexp cache entries = %d, limit %d", count, maxCachedProjectionRegexes)
	}
}
