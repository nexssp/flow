package runner_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	flowonerror "github.com/nexssp/flow/extensions/on_error"
	onerruntime "github.com/nexssp/flow/extensions/on_error/runtime"
	flowruntime "github.com/nexssp/flow/extensions/runtime"
	"github.com/nexssp/flow/runner"
)

func TestGeneratedCatchAllOnErrorMatchesSourceExecution(t *testing.T) {
	primaryErr := xerr.Validation("primary failure")
	recoveryErr := errors.New("recovery handler failed")
	var recoveryProbeCalls atomic.Int32

	fail := action.New("test.fail", func(context.Context, any) (any, error) {
		return nil, primaryErr
	}).Build()
	cancel := action.New("test.cancel", func(context.Context, any) (any, error) {
		return nil, context.Canceled
	}).Build()
	recoveryFail := action.New("test.recovery_fail", func(context.Context, any) (any, error) {
		return nil, recoveryErr
	}).Build()
	recoveryProbe := action.New("test.recovery_probe", func(_ context.Context, req any) (any, error) {
		recoveryProbeCalls.Add(1)
		return req, nil
	}).Build()
	testLibrary := action.Library{
		Name: "test",
		Actions: []action.AnyAction{
			fail,
			cancel,
			recoveryFail,
			recoveryProbe,
		},
	}

	sourceConfig, err := runner.BuildConfig([]compiler.Bundle{
		flowruntime.Bundle(nil),
		flowonerror.Bundle(nil),
		{
			ID:                        "generated-on-error-parity-test",
			Libraries:                 []action.Library{testLibrary},
			PrecompiledBareActionSafe: true,
		},
	})
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	generatedConfig, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{
		flowruntime.PrecompiledBundle(nil),
		flowonerror.RuntimeBundle(nil),
		{ID: "generated-on-error-parity-test", Libraries: []action.Library{testLibrary}},
	})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}

	for _, test := range []struct {
		name        string
		primary     string
		target      string
		wantOutput  any
		wantErrors  []error
		wantSuccess bool
		wantInfo    bool
	}{
		{
			name:        "handler receives and passes through the original request",
			primary:     "test.fail",
			target:      "error.passthrough",
			wantOutput:  map[string]any{"request": "original"},
			wantSuccess: true,
		},
		{
			name:        "error.info preserves the primary kind and message",
			primary:     "test.fail",
			target:      "error.info",
			wantSuccess: true,
			wantInfo:    true,
		},
		{
			name:       "error.reraise returns the original error",
			primary:    "test.fail",
			target:     "error.reraise",
			wantErrors: []error{primaryErr},
		},
		{
			name:       "recovery failure joins both errors",
			primary:    "test.fail",
			target:     "test.recovery_fail",
			wantErrors: []error{primaryErr, recoveryErr},
		},
		{
			name:       "standard cancellation does not invoke the handler",
			primary:    "test.cancel",
			target:     "test.recovery_probe",
			wantErrors: []error{context.Canceled},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := "@on_error " + test.target + "\n" + test.primary
			const sourceName = "on-error-parity.nflow"
			prepared, err := runner.Preflight(t.Context(), sourceConfig, source, sourceName)
			if err != nil {
				t.Fatalf("Preflight: %v", err)
			}
			compiled, err := runner.CompilePreparedForPrecompiledBuild(t.Context(), sourceConfig, prepared)
			if err != nil {
				t.Fatalf("CompilePreparedForPrecompiledBuild: %v", err)
			}
			if !compiled.PrecompiledKernelEligible() {
				t.Fatal("source did not pass precompiled compatibility validation")
			}
			onErrorConfig, ok := compiled.Meta["on_error"].(flowonerror.Config)
			if !ok || onErrorConfig.ElseTarget != test.target || len(onErrorConfig.Rules) != 0 {
				t.Fatalf("compiled @on_error metadata = %#v, want catch-all target %q", compiled.Meta["on_error"], test.target)
			}
			sourceIdentity, sourceHash := compiled.SourceIdentity()
			generatedMeta := map[string]any{
				onerruntime.GeneratedTargetMetadataKey: test.target,
				"generated.atom_names":                 []string{test.primary},
			}
			generated, err := runner.NewGeneratedProgram(
				sourceName,
				sourceHash,
				generatedMeta,
				runner.NewGeneratedAction(test.primary, runner.GeneratedPosition{File: sourceName, Line: 2, Col: 1}),
				generatedConfig.PipelineWrappers...,
			)
			if err != nil {
				t.Fatalf("NewGeneratedProgram (source identity %q): %v", sourceIdentity, err)
			}

			payload := map[string]any{"request": "original"}
			sourceResult, sourceErr := runner.Execute(t.Context(), sourceConfig, source, sourceName, payload)
			generatedResult, generatedErr := runner.ExecuteGeneratedProgram(t.Context(), generatedConfig, generated, map[string]any{"request": "original"})
			if test.wantSuccess {
				if sourceErr != nil || generatedErr != nil {
					t.Fatalf("source error = %v, generated error = %v; both should recover", sourceErr, generatedErr)
				}
				if test.wantInfo {
					sourceInfo, sourceOK := sourceResult.Output.(map[string]any)
					generatedInfo, generatedOK := generatedResult.Output.(map[string]any)
					if !sourceOK || !generatedOK {
						t.Fatalf("error.info outputs: source=%T %#v, generated=%T %#v", sourceResult.Output, sourceResult.Output, generatedResult.Output, generatedResult.Output)
					}
					for label, info := range map[string]map[string]any{"source": sourceInfo, "generated": generatedInfo} {
						message, messageOK := info["message"].(string)
						if info["kind"] != "Validation" || !messageOK || !strings.Contains(message, "primary failure") {
							t.Errorf("%s error.info output = %#v, want Validation and the original message", label, info)
						}
					}
					if sourceInfo["kind"] != generatedInfo["kind"] {
						t.Errorf("source error.info kind = %#v, generated = %#v", sourceInfo, generatedInfo)
					}
				} else if !reflect.DeepEqual(sourceResult.Output, test.wantOutput) || !reflect.DeepEqual(generatedResult.Output, test.wantOutput) {
					t.Fatalf("source output = %#v, generated output = %#v; want %#v", sourceResult.Output, generatedResult.Output, test.wantOutput)
				}
				return
			}

			if sourceErr == nil || generatedErr == nil {
				t.Fatalf("source error = %v, generated error = %v; both should propagate", sourceErr, generatedErr)
			}
			if got, want := string(xerr.From(sourceErr).Kind), string(xerr.From(generatedErr).Kind); got != want {
				t.Errorf("source error kind = %q, generated = %q", got, want)
			}
			for _, cause := range test.wantErrors {
				if !errors.Is(sourceErr, cause) || !errors.Is(generatedErr, cause) {
					t.Errorf("cause %q not preserved by source (%v) and generated (%v)", cause, sourceErr, generatedErr)
				}
			}
			if test.target == "test.recovery_fail" {
				if !strings.Contains(sourceErr.Error(), "primary failure") || !strings.Contains(sourceErr.Error(), "recovery handler failed") {
					t.Errorf("source joined error = %q, want both causes", sourceErr)
				}
				if !strings.Contains(generatedErr.Error(), "primary failure") || !strings.Contains(generatedErr.Error(), "recovery handler failed") {
					t.Errorf("generated joined error = %q, want both causes", generatedErr)
				}
			}
		})
	}
	if got := recoveryProbeCalls.Load(); got != 0 {
		t.Errorf("cancellation recovery target calls = %d, want 0", got)
	}
}

func TestGeneratedConditionalOnErrorMatchesSourceExecution(t *testing.T) {
	primaryErr := xerr.Validation("primary failure")
	fail := action.New("test.fail", func(context.Context, any) (any, error) {
		return nil, primaryErr
	}).Build()
	route := func(name, label string) action.AnyAction {
		return action.New(name, func(context.Context, any) (any, error) {
			return map[string]any{"route": label}, nil
		}).Build()
	}
	testLibrary := action.Library{
		Name: "test",
		Actions: []action.AnyAction{
			fail,
			route("test.route_first", "first"),
			route("test.route_second", "second"),
		},
	}
	sourceConfig, err := runner.BuildConfig([]compiler.Bundle{
		flowruntime.Bundle(nil),
		flowonerror.Bundle(nil),
		{
			ID:                        "generated-on-error-conditional-parity-test",
			Libraries:                 []action.Library{testLibrary},
			PrecompiledBareActionSafe: true,
		},
	})
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	generatedConfig, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{
		flowruntime.PrecompiledBundle(nil),
		flowonerror.RuntimeBundle(nil),
		{ID: "generated-on-error-conditional-parity-test", Libraries: []action.Library{testLibrary}},
	})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}

	for _, test := range []struct {
		name       string
		directive  string
		routing    onerruntime.GeneratedRouting
		wantOutput any
		wantError  error
	}{
		{
			name: "string kind equality",
			directive: `@on_error {
  when error.kind == "Validation" -> test.route_first
  else -> error.passthrough
}`,
			routing: onerruntime.GeneratedRouting{
				Rules:      []onerruntime.KindRule{{Kind: xerr.KindValidation, Target: "test.route_first"}},
				ElseTarget: "error.passthrough",
			},
			wantOutput: map[string]any{"route": "first"},
		},
		{
			name: "known Kernel kind symbol",
			directive: `@on_error {
  when error.kind == xerr.KindValidation -> test.route_second
}`,
			routing: onerruntime.GeneratedRouting{
				Rules: []onerruntime.KindRule{{Kind: xerr.KindValidation, Target: "test.route_second"}},
			},
			wantOutput: map[string]any{"route": "second"},
		},
		{
			name: "lowered condition matches error metadata",
			directive: `@on_error {
  when error.message contains "primary" -> test.route_first
  else -> error.passthrough
}`,
			routing: onerruntime.GeneratedRouting{
				Rules: []onerruntime.KindRule{{
					Target: "test.route_first",
					Match: func(_ context.Context, _ any, err error) (bool, error) {
						return strings.Contains(err.Error(), "primary"), nil
					},
				}},
				ElseTarget: "error.passthrough",
			},
			wantOutput: map[string]any{"route": "first"},
		},
		{
			name: "non-matching condition uses else",
			directive: `@on_error {
  when error.message contains "other" -> test.route_first
  else -> test.route_second
}`,
			routing: onerruntime.GeneratedRouting{
				Rules: []onerruntime.KindRule{{
					Target: "test.route_first",
					Match: func(_ context.Context, _ any, err error) (bool, error) {
						return strings.Contains(err.Error(), "other"), nil
					},
				}},
				ElseTarget: "test.route_second",
			},
			wantOutput: map[string]any{"route": "second"},
		},
		{
			name: "first matching rule wins",
			directive: `@on_error {
  when error.kind == "Validation" -> test.route_first
  when error.kind == xerr.KindValidation -> test.route_second
  else -> error.passthrough
}`,
			routing: onerruntime.GeneratedRouting{
				Rules: []onerruntime.KindRule{
					{Kind: xerr.KindValidation, Target: "test.route_first"},
					{Kind: xerr.KindValidation, Target: "test.route_second"},
				},
				ElseTarget: "error.passthrough",
			},
			wantOutput: map[string]any{"route": "first"},
		},
		{
			name: "unmatched rule uses optional else passthrough",
			directive: `@on_error {
  when error.kind == xerr.KindNotFound -> test.route_second
  else -> error.passthrough
}`,
			routing: onerruntime.GeneratedRouting{
				Rules:      []onerruntime.KindRule{{Kind: xerr.KindNotFound, Target: "test.route_second"}},
				ElseTarget: "error.passthrough",
			},
			wantOutput: map[string]any{"request": "original"},
		},
		{
			name: "unmatched rule without else propagates original error",
			directive: `@on_error {
  when error.kind == xerr.KindTimeout -> test.route_second
}`,
			routing: onerruntime.GeneratedRouting{
				Rules: []onerruntime.KindRule{{Kind: xerr.KindTimeout, Target: "test.route_second"}},
			},
			wantError: primaryErr,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			const sourceName = "conditional-on-error-parity.nflow"
			source := test.directive + "\ntest.fail"
			prepared, err := runner.Preflight(t.Context(), sourceConfig, source, sourceName)
			if err != nil {
				t.Fatalf("Preflight: %v", err)
			}
			compiled, err := runner.CompilePreparedForPrecompiledBuild(t.Context(), sourceConfig, prepared)
			if err != nil {
				t.Fatalf("CompilePreparedForPrecompiledBuild: %v", err)
			}
			if !compiled.PrecompiledKernelEligible() {
				t.Fatal("source did not pass precompiled compatibility validation")
			}
			onErrorConfig, ok := compiled.Meta["on_error"].(flowonerror.Config)
			if !ok || len(onErrorConfig.Rules) != len(test.routing.Rules) || onErrorConfig.ElseTarget != test.routing.ElseTarget {
				t.Fatalf("compiled @on_error metadata = %#v, want %d rules and else %q", compiled.Meta["on_error"], len(test.routing.Rules), test.routing.ElseTarget)
			}
			sourceIdentity, sourceHash := compiled.SourceIdentity()
			generated, err := runner.NewGeneratedProgram(
				sourceName,
				sourceHash,
				map[string]any{
					onerruntime.GeneratedRoutingMetadataKey: test.routing,
					"generated.atom_names":                  []string{"test.fail"},
				},
				runner.NewGeneratedAction("test.fail", runner.GeneratedPosition{File: sourceName, Line: 5, Col: 1}),
				generatedConfig.PipelineWrappers...,
			)
			if err != nil {
				t.Fatalf("NewGeneratedProgram (source identity %q): %v", sourceIdentity, err)
			}

			payload := map[string]any{"request": "original"}
			sourceResult, sourceErr := runner.Execute(t.Context(), sourceConfig, source, sourceName, payload)
			generatedResult, generatedErr := runner.ExecuteGeneratedProgram(t.Context(), generatedConfig, generated, map[string]any{"request": "original"})
			if test.wantError != nil {
				if sourceErr == nil || generatedErr == nil {
					t.Fatalf("source error = %v, generated error = %v; both should propagate", sourceErr, generatedErr)
				}
				if !errors.Is(sourceErr, test.wantError) || !errors.Is(generatedErr, test.wantError) {
					t.Fatalf("original error not preserved: source=%v generated=%v", sourceErr, generatedErr)
				}
				if got, want := xerr.From(sourceErr).Kind, xerr.From(generatedErr).Kind; got != want {
					t.Errorf("source error kind = %q, generated = %q", got, want)
				}
				return
			}
			if sourceErr != nil || generatedErr != nil {
				t.Fatalf("source error = %v, generated error = %v; both should recover", sourceErr, generatedErr)
			}
			if !reflect.DeepEqual(sourceResult.Output, test.wantOutput) || !reflect.DeepEqual(generatedResult.Output, test.wantOutput) {
				t.Fatalf("source output = %#v, generated output = %#v; want %#v", sourceResult.Output, generatedResult.Output, test.wantOutput)
			}
		})
	}
}
