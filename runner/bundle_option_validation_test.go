package runner_test

import (
	"context"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/resilience"
	"github.com/nexssp/flow/extensions/retry"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func nativeBundlesWith(bundle compiler.Bundle) []compiler.Bundle {
	bundles := native.Bundles()
	for i := range bundles {
		if bundles[i].ID == bundle.ID {
			bundles[i] = bundle
			return bundles
		}
	}
	return append(bundles, bundle)
}

func TestBuildConfigValidatesRequiredBundleOptionsWithoutAtoms(t *testing.T) {
	cases := []struct {
		name   string
		bundle compiler.Bundle
		want   string
	}{
		{
			name:   "retry",
			bundle: retry.Bundle(map[string]string{"default_max": "not-an-integer"}),
			want:   "retry @require options",
		},
		{
			name:   "resilience",
			bundle: resilience.Bundle(map[string]string{"failure_threshold": "not-an-integer"}),
			want:   "resilience @require options",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runner.BuildConfig(nativeBundlesWith(tc.bundle))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("BuildConfig error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestBuildConfigAcceptsValidRetryAndResilienceOptions(t *testing.T) {
	for _, bundle := range []compiler.Bundle{retry.Bundle(nil), resilience.Bundle(nil)} {
		if _, err := runner.BuildConfig(nativeBundlesWith(bundle)); err != nil {
			t.Errorf("BuildConfig(%q): %v", bundle.ID, err)
		}
	}
}

func TestBuildConfigCanBeRepeatedWithBundleSymbols(t *testing.T) {
	const namespace = "runner_repeat_build_symbols"
	bundle := compiler.Bundle{
		ID: "runner-repeat-build-symbols",
		Libraries: []action.Library{{
			Name: "test",
			Actions: []action.AnyAction{
				action.New("test.echo", func(_ context.Context, input map[string]any) (any, error) {
					return input["value"], nil
				}).Build(),
			},
		}},
		Symbols: []compiler.SymbolNamespace{{
			Name:    namespace,
			Symbols: map[string]any{"answer": 42},
		}},
	}
	source := "{} -> test.echo(value: " + namespace + ".answer)\n"
	for build := range 2 {
		cfg, err := runner.BuildConfig(nativeBundlesWith(bundle))
		if err != nil {
			t.Fatalf("BuildConfig run %d: %v", build+1, err)
		}
		execution, err := runner.Execute(t.Context(), cfg, source, "repeat-build-symbols.nflow", nil)
		if err != nil {
			t.Fatalf("Execute run %d: %v", build+1, err)
		}
		if execution.Output != float64(42) {
			t.Fatalf("Execute run %d output = %#v, want 42", build+1, execution.Output)
		}
	}
	if _, ok := compiler.LookupSymbol(namespace, "answer"); ok {
		t.Fatal("BuildConfig registered bundle symbols in the process-global registry")
	}
}
