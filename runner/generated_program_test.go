package runner_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/contracts"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestExecuteGeneratedProgramUsesStaticKernelGraphAndRunnerLifecycle(t *testing.T) {
	var hookCalls atomic.Int32
	var wrapperBuildCalls atomic.Int32
	var wrapperRunCalls atomic.Int32
	var preprocessCalls atomic.Int32
	echo := action.New("test.generated_echo", func(ctx context.Context, input any) (any, error) {
		if value := ctx.Value(generatedContextKey{}); value != "present" {
			return nil, fmt.Errorf("generated context value = %#v, want present", value)
		}
		return input, nil
	}).Build()
	wrapper := compiler.PipelineWrapFunc(func(_ map[string]any, program action.AnyAction) (action.AnyAction, error) {
		wrapperBuildCalls.Add(1)
		return action.New("test.generated_wrapper", func(ctx context.Context, input any) (any, error) {
			wrapperRunCalls.Add(1)
			return action.InvokeAny(ctx, program, input)
		}).Build(), nil
	})
	cfg, err := runner.BuildConfig(append(native.Bundles(), compiler.Bundle{
		ID:                        "generated-program-test",
		Libraries:                 []action.Library{{Name: "test", Actions: []action.AnyAction{echo}}},
		PrecompiledBareActionSafe: true,
		WrapPipeline:              wrapper,
		OnPreprocess: func(map[string]any) compiler.PreprocessContributions {
			preprocessCalls.Add(1)
			return compiler.PreprocessContributions{}
		},
	}))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	generatedCfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{{
		ID:               "generated-program-test",
		Libraries:        []action.Library{{Name: "test", Actions: []action.AnyAction{echo}}},
		PipelineWrappers: []compiler.PipelineWrapFunc{wrapper},
	}})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	cfg.Hooks = []action.AnyHook{{
		Before: func(ctx context.Context, _ any, _ *action.Meta) (context.Context, error) {
			hookCalls.Add(1)
			return context.WithValue(ctx, generatedContextKey{}, "present"), nil
		},
	}}
	generatedCfg.Hooks = cfg.Hooks

	prepared, err := runner.Preflight(t.Context(), cfg, "test.generated_echo", "workflow.nflow")
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	compiled, err := runner.CompilePreparedForPrecompiledBuild(t.Context(), cfg, prepared)
	if err != nil {
		t.Fatalf("CompilePreparedForPrecompiledBuild: %v", err)
	}
	if !compiled.PrecompiledKernelEligible() {
		t.Fatal("precompiled compile result is not marked eligible")
	}
	buildTimeWrapperCalls := wrapperBuildCalls.Load()
	sourceName, sourceHash := compiled.SourceIdentity()
	program, err := runner.NewGeneratedProgram(sourceName, sourceHash, compiled.Meta, runner.NewGeneratedAction(
		"test.generated_echo", runner.GeneratedPosition{File: sourceName, Line: 1, Col: 1},
	), generatedCfg.PipelineWrappers...)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	if got := wrapperBuildCalls.Load() - buildTimeWrapperCalls; got != 1 {
		t.Fatalf("generated static-graph wrapper constructions = %d, want 1", got)
	}
	if got := preprocessCalls.Load(); got != 1 {
		t.Fatalf("preprocess calls before execution = %d, want 1", got)
	}

	for i := range 2 {
		result, runErr := runner.ExecuteGeneratedProgram(t.Context(), generatedCfg, program, map[string]any{"run": i + 1})
		if runErr != nil {
			t.Fatalf("ExecuteGeneratedProgram call %d: %v", i+1, runErr)
		}
		output, ok := result.Output.(map[string]any)
		if !ok || output["run"] != i+1 {
			t.Errorf("call %d output = %#v", i+1, result.Output)
		}
		if result.CompileDuration != 0 {
			t.Errorf("call %d CompileDuration = %s, want zero", i+1, result.CompileDuration)
		}
		if result.ProgramBuildDuration != 0 {
			t.Errorf("call %d ProgramBuildDuration = %s, want zero", i+1, result.ProgramBuildDuration)
		}
		if result.ExecutionID == "" {
			t.Errorf("call %d has empty execution identity", i+1)
		}
	}
	if got := hookCalls.Load(); got != 2 {
		t.Errorf("generated per-execution hook calls = %d, want 2", got)
	}
	if got := wrapperRunCalls.Load(); got != 2 {
		t.Errorf("generated wrapper run calls = %d, want 2", got)
	}
	if got := wrapperBuildCalls.Load() - buildTimeWrapperCalls; got != 1 {
		t.Errorf("generated static-graph wrapper constructions = %d, want 1", got)
	}
	if got := preprocessCalls.Load(); got != 1 {
		t.Errorf("preprocess calls after execution = %d, want 1", got)
	}
}

func TestExecuteGeneratedProgramAppliesHooksToBoundActions(t *testing.T) {
	var hookCalls atomic.Int32
	bound := action.New("test.generated_bound", func(ctx context.Context, input any) (any, error) {
		if value := ctx.Value(generatedContextKey{}); value != "present" {
			return nil, fmt.Errorf("generated bound action context value = %#v, want present", value)
		}
		return input, nil
	}).Build()
	cfg, err := runner.BuildGeneratedConfig(nil)
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	cfg.Hooks = []action.AnyHook{{
		Before: func(ctx context.Context, _ any, _ *action.Meta) (context.Context, error) {
			hookCalls.Add(1)
			return context.WithValue(ctx, generatedContextKey{}, "present"), nil
		},
	}}
	program, err := runner.NewGeneratedProgram("bound-hook.nflow", strings.Repeat("b", 64), nil,
		runner.NewGeneratedBoundAction("test.generated_bound", runner.GeneratedPosition{File: "bound-hook.nflow", Line: 1, Col: 1}, bound))
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	for range 2 {
		if _, runErr := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"value": "input"}); runErr != nil {
			t.Fatalf("ExecuteGeneratedProgram: %v", runErr)
		}
	}
	if got := hookCalls.Load(); got != 2 {
		t.Fatalf("generated bound-action hook calls = %d, want 2", got)
	}
}

func TestExecuteGeneratedProgramBuildsFreshTypedRequestsFromStaticValues(t *testing.T) {
	var literalFactories atomic.Int32
	var argumentFactories atomic.Int32
	typed := action.New("test.generated_typed", func(_ context.Context, request generatedTypedRequest) (any, error) {
		if request.Seed != "from-literal" || request.Count != 7 || len(request.Values) != 2 || request.Values[0] != 3 {
			return nil, fmt.Errorf("typed request = %#v, want merged literal seed and explicit typed fields", request)
		}
		if enabled, ok := request.Options["enabled"].(bool); !ok || !enabled {
			return nil, fmt.Errorf("typed request options = %#v, want enabled=true", request.Options)
		}
		firstValue := request.Values[0]
		request.Values[0] = 99
		request.Options["enabled"] = false
		return map[string]any{
			"seed":    request.Seed,
			"count":   request.Count,
			"first":   firstValue,
			"enabled": true,
		}, nil
	}).Build()
	cfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{{
		ID:        "generated-typed-request-test",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{typed}}},
	}})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	position := runner.GeneratedPosition{File: "typed-literals.nflow", Line: 1, Col: 1}
	programGraph := action.PipeAny("flow.generated.pipe",
		runner.NewGeneratedLiteral(position, func() any {
			literalFactories.Add(1)
			return map[string]any{
				"seed":    "from-literal",
				"count":   int64(2),
				"values":  []any{int64(1), int64(2)},
				"options": map[string]any{"enabled": true},
			}
		}),
		runner.NewGeneratedActionWithArguments("test.generated_typed", position, func() map[string]any {
			argumentFactories.Add(1)
			return map[string]any{
				"count":   float64(7),
				"values":  []any{float64(3), float64(4)},
				"options": map[string]any{"enabled": true},
			}
		}),
	).Build()
	program, err := runner.NewGeneratedProgram("typed-literals.nflow", strings.Repeat("c", 64), nil, programGraph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	for range 2 {
		result, runErr := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"ignored": true})
		if runErr != nil {
			t.Fatalf("ExecuteGeneratedProgram: %v", runErr)
		}
		output, ok := result.Output.(map[string]any)
		if !ok || output["seed"] != "from-literal" || output["count"] != 7 || output["first"] != 3 || output["enabled"] != true {
			t.Errorf("generated typed request output = %#v, want the converted and overlaid request", result.Output)
		}
	}
	if got := literalFactories.Load(); got != 2 {
		t.Errorf("literal factory calls = %d, want once per execution (2)", got)
	}
	if got := argumentFactories.Load(); got != 2 {
		t.Errorf("argument factory calls = %d, want once per execution (2)", got)
	}
}

func TestGeneratedActionWithInputReplacesIncomingPayloadWithFreshValue(t *testing.T) {
	var factories atomic.Int32
	echo := action.New("test.generated_direct_input", func(_ context.Context, input any) (any, error) {
		request, ok := input.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("direct input type = %T, want map[string]any", input)
		}
		values, ok := request["values"].([]any)
		if !ok || len(values) != 1 || values[0] != "fresh" {
			return nil, fmt.Errorf("direct input values = %#v, want a fresh [fresh] slice", request["values"])
		}
		values[0] = "mutated"
		return request, nil
	}).Build()
	cfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{{
		ID:        "generated-direct-input-test",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{echo}}},
	}})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	position := runner.GeneratedPosition{File: "direct-input.nflow", Line: 1, Col: 1}
	program, err := runner.NewGeneratedProgram(
		"direct-input.nflow", strings.Repeat("d", 64), nil,
		runner.NewGeneratedActionWithInput("test.generated_direct_input", position, func() any {
			factories.Add(1)
			return map[string]any{"values": []any{"fresh"}}
		}),
	)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	for range 2 {
		if _, runErr := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"values": []any{"incoming"}}); runErr != nil {
			t.Fatalf("ExecuteGeneratedProgram: %v", runErr)
		}
	}
	if got := factories.Load(); got != 2 {
		t.Fatalf("direct-input factory calls = %d, want once per execution (2)", got)
	}
}

func TestExecuteGeneratedProgramRejectsRuntimePipelineCompilation(t *testing.T) {
	compileChild := action.New("test.generated_compile_child", func(ctx context.Context, _ any) (any, error) {
		pipelineCompiler := contracts.CompilerFromContext(ctx)
		if pipelineCompiler == nil {
			return nil, errors.New("generated execution has no pipeline compiler service")
		}
		return pipelineCompiler.CompilePipeline("runtime.noop")
	}).Build()
	cfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{{
		ID:        "generated-compile-test",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{compileChild}}},
	}})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	program, err := runner.NewGeneratedProgram(
		"workflow.nflow", strings.Repeat("a", 64), nil,
		runner.NewGeneratedAction("test.generated_compile_child", runner.GeneratedPosition{File: "workflow.nflow", Line: 1, Col: 1}),
	)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	_, err = runner.ExecuteGeneratedProgram(t.Context(), cfg, program, nil)
	if !errors.Is(err, runner.ErrPrecompiledRuntimeCompilation) {
		t.Fatalf("ExecuteGeneratedProgram error = %v, want %v", err, runner.ErrPrecompiledRuntimeCompilation)
	}
}

func TestExecuteGeneratedProgramJournalsStaticActionLeaves(t *testing.T) {
	var actionCalls atomic.Int32
	leaf := action.New("test.generated_journal", func(_ context.Context, input any) (any, error) {
		actionCalls.Add(1)
		return input, nil
	}).Build()
	cfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{{
		ID:        "generated-journal-test",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{leaf}}},
	}})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	journal, err := runner.NewFileJournal(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileJournal: %v", err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	cfg.Journal = journal
	position := runner.GeneratedPosition{File: "workflow.nflow", Line: 1, Col: 1}
	program, err := runner.NewGeneratedProgram(
		"workflow.nflow", strings.Repeat("b", 64), nil,
		runner.NewGeneratedAction("test.generated_journal", position),
	)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	const executionID = "generated-journal-replay"
	ctx := xctx.WithExecutionID(t.Context(), executionID)
	for range 2 {
		result, runErr := runner.ExecuteGeneratedProgram(ctx, cfg, program, map[string]any{"value": "cached"})
		if runErr != nil {
			t.Fatalf("ExecuteGeneratedProgram: %v", runErr)
		}
		if result.ExecutionID != executionID {
			t.Fatalf("ExecutionID = %q, want %q", result.ExecutionID, executionID)
		}
	}
	if got := actionCalls.Load(); got != 1 {
		t.Fatalf("generated action calls after replay = %d, want 1", got)
	}
	stepName := position.String() + "|test.generated_journal#0"
	if _, found, getErr := journal.GetStep(ctx, executionID, stepName); getErr != nil || !found {
		t.Fatalf("GetStep(%q) = found %t, error %v; want recorded step", stepName, found, getErr)
	}
}

type generatedContextKey struct{}

type generatedTypedRequest struct {
	Seed    string         `json:"seed"`
	Count   int            `json:"count"`
	Values  []int          `json:"values"`
	Options map[string]any `json:"options"`
}

func TestGeneratedCLIConfigPlaceholdersReachExpressionEnvironments(t *testing.T) {
	placeholder := compiler.GeneratedConfigCLIIdentifier("mode")
	ctx := runner.WithGeneratedCLIValues(t.Context(), runner.GeneratedCLIValues{
		Flags:          map[string]string{"mode": "fast"},
		ConfigDefaults: map[string]string{"mode": "slow"},
	})
	position := runner.GeneratedPosition{File: "config-cli.nflow", Line: 1, Col: 1}
	check := func(label string) func(map[string]any) (any, error) {
		return func(environment map[string]any) (any, error) {
			if environment[placeholder] != "fast" {
				return nil, fmt.Errorf("%s: CLI config placeholder = %#v, want %q", label, environment[placeholder], "fast")
			}
			return true, nil
		}
	}
	thenBranch := action.New("test.then", func(_ context.Context, input any) (any, error) {
		return input, nil
	}).Build()

	for _, test := range []struct {
		name   string
		action action.AnyAction
	}{
		{
			name: "dynamic if",
			action: runner.NewGeneratedDynamicIfReferencing(
				check("if"), []string{placeholder}, position, thenBranch, nil,
			),
		},
		{
			name:   "inline assert",
			action: runner.NewGeneratedInlineAssert("@config.mode", check("assert"), "", "", nil),
		},
		{
			name: "match",
			action: runner.NewGeneratedMatch(nil, []runner.GeneratedMatchCase{
				{Condition: check("match"), Body: thenBranch},
			}, position),
		},
		{
			name:   "loop",
			action: runner.NewGeneratedLoop("true", position, thenBranch, check("loop")),
		},
		{
			name:   "let",
			action: runner.NewGeneratedLet(position, "bound", check("let")),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := action.InvokeAny(ctx, test.action, map[string]any{}); err != nil {
				t.Fatalf("invoke %s: %v", test.name, err)
			}
		})
	}

	exitCode := runner.RunGeneratedAssertionsContext(ctx, &bytes.Buffer{}, nil, 0, nil, true,
		[]runner.GeneratedAssertion{{Source: "@assert", Evaluate: check("@assert")}}, 0)
	if exitCode != 0 {
		t.Fatal("RunGeneratedAssertionsContext failed to see CLI config override")
	}
}

func TestNewGeneratedProgramRejectsInvalidDescriptor(t *testing.T) {
	graph := action.New("test.noop", func(_ context.Context, input any) (any, error) { return input, nil }).Build()
	for _, tc := range []struct {
		name, sourceName, sourceHash string
		graph                        action.AnyAction
	}{
		{name: "empty source name", sourceHash: strings.Repeat("a", 64), graph: graph},
		{name: "malformed digest", sourceName: "workflow.nflow", sourceHash: "not-a-digest", graph: graph},
		{name: "missing graph", sourceName: "workflow.nflow", sourceHash: strings.Repeat("a", 64)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runner.NewGeneratedProgram(tc.sourceName, tc.sourceHash, nil, tc.graph)
			if err == nil {
				t.Fatal("NewGeneratedProgram error = nil, want validation error")
			}
		})
	}
}
