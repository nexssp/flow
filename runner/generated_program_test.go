package runner_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func TestExecuteGeneratedProgramIdempotentUsesConfiguredStore(t *testing.T) {
	// End-to-end wiring: GeneratedConfig.IdempotencyStore must reach the
	// generated :idempotent modifier through ExecuteGeneratedProgram's
	// context injection. If that injection line breaks, this test fails
	// even though the unit tests that inject the ctx key directly pass.
	var runs atomic.Int32
	target := action.New("test.generated_program_idem", func(_ context.Context, _ any) (any, error) {
		runs.Add(1)
		return map[string]any{"ok": true}, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "idempotent"}})
	program, err := runner.NewGeneratedProgram("idem-program.nflow", strings.Repeat("e", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	cfg, err := runner.BuildGeneratedConfig(nil)
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	cfg.IdempotencyStore = action.NewMemoryIdempotencyStore(time.Hour)

	ctx := xctx.WithIdempotencyKey(t.Context(), "program-key")
	for range 2 {
		if _, runErr := runner.ExecuteGeneratedProgram(ctx, cfg, program, map[string]any{"value": "input"}); runErr != nil {
			t.Fatalf("ExecuteGeneratedProgram: %v", runErr)
		}
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1 (second execution replayed from GeneratedConfig.IdempotencyStore)", got)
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

func TestExecuteGeneratedProgramIdempotentStoresAreIsolatedConcurrently(t *testing.T) {
	// Two concurrent executions with the same idempotency token but
	// different configured stores must each execute exactly once: kernel's
	// shared flights are keyed by the scoped key, so the entry point scopes
	// the token by store identity before running. Without that scoping the
	// second call would coalesce onto the first store's flight.
	var runs atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	target := action.New("test.generated_program_idem_iso", func(_ context.Context, _ any) (any, error) {
		if runs.Add(1) == 1 {
			close(started)
		}
		<-release
		return map[string]any{"ok": true}, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "idempotent"}})
	program, err := runner.NewGeneratedProgram("idem-iso.nflow", strings.Repeat("f", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	newCfg := func(store action.IdempotencyStore) runner.GeneratedConfig {
		cfg, cfgErr := runner.BuildGeneratedConfig(nil)
		if cfgErr != nil {
			t.Fatalf("BuildGeneratedConfig: %v", cfgErr)
		}
		cfg.IdempotencyStore = store
		return cfg
	}
	cfgA := newCfg(action.NewMemoryIdempotencyStore(time.Hour))
	cfgB := newCfg(action.NewMemoryIdempotencyStore(time.Hour))
	// Each goroutine gets its own context: xctx scope setters mutate the
	// shared RequestScope in place, so concurrent executions must not
	// share one ctx (CloneForAsync is the kernel-sanctioned detach).
	ctxA := xctx.WithIdempotencyKey(t.Context(), "shared-token")
	ctxB := xctx.CloneForAsync(ctxA)

	done := make(chan error, 2)
	go func() {
		_, runErr := runner.ExecuteGeneratedProgram(ctxA, cfgA, program, map[string]any{"value": "a"})
		done <- runErr
	}()
	<-started
	go func() {
		_, runErr := runner.ExecuteGeneratedProgram(ctxB, cfgB, program, map[string]any{"value": "b"})
		done <- runErr
	}()
	// Give the second execution a chance to (incorrectly) coalesce onto the
	// first flight before releasing the handler.
	time.Sleep(50 * time.Millisecond)
	close(release)
	for range 2 {
		if runErr := <-done; runErr != nil {
			t.Fatalf("ExecuteGeneratedProgram: %v", runErr)
		}
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("handler runs=%d, want 2 (one execution per store, no cross-store flight sharing)", got)
	}
	// Sequential replays through the entry point hit each store's own entry
	// (same token and same request as the original execution per store).
	for _, replay := range []struct {
		cfg     runner.GeneratedConfig
		ctx     context.Context
		payload map[string]any
	}{
		{cfgA, ctxA, map[string]any{"value": "a"}},
		{cfgB, ctxB, map[string]any{"value": "b"}},
	} {
		if _, runErr := runner.ExecuteGeneratedProgram(replay.ctx, replay.cfg, program, replay.payload); runErr != nil {
			t.Fatalf("ExecuteGeneratedProgram replay: %v", runErr)
		}
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("handler runs=%d after replays, want 2 (each store replays its own entry)", got)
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

func TestExecuteGeneratedProgramIdempotentFileJournalEndToEnd(t *testing.T) {
	// FileJournal through the production entry point: the scoped token
	// must be derived inside ExecuteGeneratedProgram (not injected by the
	// test), stay stable across a restart that reopens the same
	// directory by a different path spelling, and replay instead of
	// re-executing.
	dir := t.TempDir()
	journal, err := runner.NewFileJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	var runs atomic.Int32
	target := action.New("test.generated_program_idem_file", func(_ context.Context, _ any) (any, error) {
		runs.Add(1)
		return map[string]any{"ok": true}, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "idempotent"}})
	program, err := runner.NewGeneratedProgram("idem-file.nflow", strings.Repeat("a", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	newCfg := func(store action.IdempotencyStore) runner.GeneratedConfig {
		cfg, cfgErr := runner.BuildGeneratedConfig(nil)
		if cfgErr != nil {
			t.Fatalf("BuildGeneratedConfig: %v", cfgErr)
		}
		cfg.IdempotencyStore = store
		return cfg
	}
	ctx := xctx.WithIdempotencyKey(t.Context(), "file-key")
	if _, err := runner.ExecuteGeneratedProgram(ctx, newCfg(journal), program, map[string]any{"value": "x"}); err != nil {
		t.Fatalf("first ExecuteGeneratedProgram: %v", err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	// Reopen via a trailing-slash spelling of the same directory: the
	// journal identity must canonicalize to the same store scope.
	reopened, err := runner.NewFileJournal(dir + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	if _, err := runner.ExecuteGeneratedProgram(ctx, newCfg(reopened), program, map[string]any{"value": "x"}); err != nil {
		t.Fatalf("restart ExecuteGeneratedProgram: %v", err)
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1 (replayed from FileJournal after restart through ExecuteGeneratedProgram)", got)
	}
	if got := xctx.IdempotencyKeyFrom(ctx); got != "file-key" {
		t.Fatalf("caller idempotency key = %q, want untouched %q", got, "file-key")
	}
}

func TestExecuteGeneratedProgramPreservesCallerIdempotencyKey(t *testing.T) {
	// The scoped token lives on a cloned scope: after the call the
	// caller's context must still carry its original token, so logging,
	// forwarding, and a second execution with a different store all see
	// the caller's key — not an internal prefix.
	var runs atomic.Int32
	target := action.New("test.generated_program_idem_token", func(_ context.Context, _ any) (any, error) {
		runs.Add(1)
		return map[string]any{"ok": true}, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "idempotent"}})
	program, err := runner.NewGeneratedProgram("idem-token.nflow", strings.Repeat("b", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	newCfg := func(store action.IdempotencyStore) runner.GeneratedConfig {
		cfg, cfgErr := runner.BuildGeneratedConfig(nil)
		if cfgErr != nil {
			t.Fatalf("BuildGeneratedConfig: %v", cfgErr)
		}
		cfg.IdempotencyStore = store
		return cfg
	}
	ctx := xctx.WithIdempotencyKey(t.Context(), "caller-key")
	cfgA := newCfg(action.NewMemoryIdempotencyStore(time.Hour))
	cfgB := newCfg(action.NewMemoryIdempotencyStore(time.Hour))
	for _, cfg := range []runner.GeneratedConfig{cfgA, cfgB} {
		if _, err := runner.ExecuteGeneratedProgram(ctx, cfg, program, map[string]any{"value": "x"}); err != nil {
			t.Fatalf("ExecuteGeneratedProgram: %v", err)
		}
		if got := xctx.IdempotencyKeyFrom(ctx); got != "caller-key" {
			t.Fatalf("caller idempotency key = %q, want untouched %q", got, "caller-key")
		}
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("handler runs=%d, want 2 (each store executed once with the bare caller key)", got)
	}
}

func TestExecuteGeneratedProgramIdempotentLongKeyAtValidationBoundary(t *testing.T) {
	// A previously valid 255-byte caller key must keep working when a
	// store is configured: the scoped token falls back to a digest
	// instead of growing past kernel's 1–255 validation limit.
	var runs atomic.Int32
	target := action.New("test.generated_program_idem_long", func(_ context.Context, _ any) (any, error) {
		runs.Add(1)
		return map[string]any{"ok": true}, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "idempotent"}})
	program, err := runner.NewGeneratedProgram("idem-long.nflow", strings.Repeat("c", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	cfg, err := runner.BuildGeneratedConfig(nil)
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	cfg.IdempotencyStore = action.NewMemoryIdempotencyStore(time.Hour)

	ctx := xctx.WithIdempotencyKey(t.Context(), strings.Repeat("k", 255))
	for range 2 {
		if _, err := runner.ExecuteGeneratedProgram(ctx, cfg, program, map[string]any{"value": "x"}); err != nil {
			t.Fatalf("ExecuteGeneratedProgram with 255-byte key: %v", err)
		}
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1 (255-byte key replays via digest-scoped token)", got)
	}
}

func TestExecuteGeneratedProgramNestedIdempotencyScoping(t *testing.T) {
	// Nested executions receive the ctx from inside the outer execution
	// (detached with WithoutCancel here because the outer execution has
	// finished and canceled its context by the time the inner calls run).
	// An inner call with no store preserves the outer store and scoping;
	// an inner call with a different store re-scopes from the bare token
	// (no stacked prefixes) and must not leak its scoping back into the
	// outer execution's context.
	var runs atomic.Int32
	var capturedMu sync.Mutex
	var captured context.Context
	target := action.New("test.generated_program_idem_nested", func(ctx context.Context, _ any) (any, error) {
		if runs.Add(1) == 1 {
			capturedMu.Lock()
			captured = context.WithoutCancel(ctx) //nolint:fatcontext // test captures the in-execution ctx for nested calls
			capturedMu.Unlock()
		}
		return map[string]any{"ok": true}, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "idempotent"}})
	program, err := runner.NewGeneratedProgram("idem-nested.nflow", strings.Repeat("d", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	newCfg := func(store action.IdempotencyStore) runner.GeneratedConfig {
		cfg, cfgErr := runner.BuildGeneratedConfig(nil)
		if cfgErr != nil {
			t.Fatalf("BuildGeneratedConfig: %v", cfgErr)
		}
		cfg.IdempotencyStore = store
		return cfg
	}
	storeA := action.NewMemoryIdempotencyStore(time.Hour)
	storeB := action.NewMemoryIdempotencyStore(time.Hour)
	cfgA := newCfg(storeA)
	cfgB := newCfg(storeB)
	cfgNil := newCfg(nil)

	outer := xctx.WithIdempotencyKey(t.Context(), "nested-key")
	if _, err := runner.ExecuteGeneratedProgram(outer, cfgA, program, map[string]any{"value": "x"}); err != nil {
		t.Fatalf("outer ExecuteGeneratedProgram: %v", err)
	}
	capturedMu.Lock()
	inner := context.WithoutCancel(captured)
	capturedMu.Unlock()
	if inner == nil {
		t.Fatal("handler did not capture its execution context")
	}
	if got := xctx.IdempotencyKeyFrom(inner); got == "nested-key" || got == "" {
		t.Fatalf("in-execution idempotency key = %q, want store-scoped token", got)
	}
	outerScopedToken := xctx.IdempotencyKeyFrom(inner)
	// Inner with the same store replays against the outer entry.
	if _, err := runner.ExecuteGeneratedProgram(inner, cfgA, program, map[string]any{"value": "x"}); err != nil {
		t.Fatalf("inner same-store ExecuteGeneratedProgram: %v", err)
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1 (same-store inner call replays)", got)
	}
	// A direct call with storeB and the bare key executes once; a nested
	// storeB call from the storeA-scoped context must hit that same entry,
	// not a double-prefixed miss.
	fresh := xctx.WithIdempotencyKey(t.Context(), "nested-key")
	if _, err := runner.ExecuteGeneratedProgram(fresh, cfgB, program, map[string]any{"value": "x"}); err != nil {
		t.Fatalf("direct storeB ExecuteGeneratedProgram: %v", err)
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("handler runs=%d, want 2 (storeB executes its own entry)", got)
	}
	if _, err := runner.ExecuteGeneratedProgram(inner, cfgB, program, map[string]any{"value": "x"}); err != nil {
		t.Fatalf("nested storeB ExecuteGeneratedProgram: %v", err)
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("handler runs=%d, want 2 (nested storeB replays the direct storeB entry; prefixes must not stack)", got)
	}
	if got := xctx.IdempotencyKeyFrom(inner); got != outerScopedToken {
		t.Fatalf("outer in-execution idempotency key = %q, want unchanged %q (inner scoping leaked back)", got, outerScopedToken)
	}
	// Inner with a nil store preserves the outer store: still replays.
	if _, err := runner.ExecuteGeneratedProgram(inner, cfgNil, program, map[string]any{"value": "x"}); err != nil {
		t.Fatalf("nested nil-store ExecuteGeneratedProgram: %v", err)
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("handler runs=%d, want 2 (nil-store inner call preserves outer store)", got)
	}
	if got := xctx.IdempotencyKeyFrom(outer); got != "nested-key" {
		t.Fatalf("caller idempotency key = %q, want untouched %q", got, "nested-key")
	}
}

func TestExecuteGeneratedProgramIdempotentInvalidLongKeyRejected(t *testing.T) {
	// A caller key that is already invalid (>255 bytes) must fail kernel
	// validation exactly as it would without a configured store — the
	// digest fallback must not launder it into a valid token.
	var runs atomic.Int32
	target := action.New("test.generated_program_idem_invalid_long", func(_ context.Context, _ any) (any, error) {
		runs.Add(1)
		return map[string]any{"ok": true}, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "idempotent"}})
	program, err := runner.NewGeneratedProgram("idem-invalid-long.nflow", strings.Repeat("e", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	cfg, err := runner.BuildGeneratedConfig(nil)
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	cfg.IdempotencyStore = action.NewMemoryIdempotencyStore(time.Hour)

	ctx := xctx.WithIdempotencyKey(t.Context(), strings.Repeat("k", 500))
	if _, err := runner.ExecuteGeneratedProgram(ctx, cfg, program, map[string]any{"value": "x"}); err == nil {
		t.Fatal("ExecuteGeneratedProgram error = nil, want kernel validation failure for 500-byte key")
	}
	if got := runs.Load(); got != 0 {
		t.Fatalf("handler runs=%d, want 0 (invalid key rejected before execution)", got)
	}
}

func TestExecuteGeneratedProgramNestedTokenOverrideHonored(t *testing.T) {
	// Code inside an execution may replace the idempotency token with
	// xctx.WithIdempotencyKey. A nested execution must treat that
	// override as the bare key for its store instead of resurrecting
	// the outer execution's original key.
	var runs atomic.Int32
	var captureNext atomic.Bool
	var capturedMu sync.Mutex
	var captured context.Context
	target := action.New("test.generated_program_idem_override", func(ctx context.Context, _ any) (any, error) {
		runs.Add(1)
		if captureNext.CompareAndSwap(true, false) {
			capturedMu.Lock()
			captured = context.WithoutCancel(ctx) //nolint:fatcontext // test captures the in-execution ctx for nested calls
			capturedMu.Unlock()
		}
		return map[string]any{"ok": true}, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "idempotent"}})
	program, err := runner.NewGeneratedProgram("idem-override.nflow", strings.Repeat("f", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	newCfg := func(store action.IdempotencyStore) runner.GeneratedConfig {
		cfg, cfgErr := runner.BuildGeneratedConfig(nil)
		if cfgErr != nil {
			t.Fatalf("BuildGeneratedConfig: %v", cfgErr)
		}
		cfg.IdempotencyStore = store
		return cfg
	}
	storeB := action.NewMemoryIdempotencyStore(time.Hour)
	cfgB := newCfg(storeB)

	// Seed storeB with the "override" key via a direct execution.
	direct := xctx.WithIdempotencyKey(t.Context(), "override")
	if _, err := runner.ExecuteGeneratedProgram(direct, cfgB, program, map[string]any{"value": "x"}); err != nil {
		t.Fatalf("direct ExecuteGeneratedProgram: %v", err)
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1", got)
	}
	// Run the outer execution to capture its in-execution ctx, then
	// override the token on it and nest into storeB: must replay the
	// "override" entry, not execute against the outer key.
	outer := xctx.WithIdempotencyKey(t.Context(), "outer-key")
	cfgA := newCfg(action.NewMemoryIdempotencyStore(time.Hour))
	captureNext.Store(true)
	if _, err := runner.ExecuteGeneratedProgram(outer, cfgA, program, map[string]any{"value": "x"}); err != nil {
		t.Fatalf("outer ExecuteGeneratedProgram: %v", err)
	}
	capturedMu.Lock()
	inner := context.WithoutCancel(captured)
	capturedMu.Unlock()
	if inner == nil {
		t.Fatal("handler did not capture its execution context")
	}
	inner = xctx.WithIdempotencyKey(inner, "override")
	if _, err := runner.ExecuteGeneratedProgram(inner, cfgB, program, map[string]any{"value": "x"}); err != nil {
		t.Fatalf("nested override ExecuteGeneratedProgram: %v", err)
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("handler runs=%d, want 2 (nested call replayed the override-key entry in storeB)", got)
	}
}

func TestExecuteGeneratedProgramIdempotentNonPrintableKeyRejected(t *testing.T) {
	// A long key containing non-printable bytes is invalid for kernel
	// (0x21–0x7e). Scoping must pass it through to kernel validation
	// instead of hashing it into a valid printable digest token.
	var runs atomic.Int32
	target := action.New("test.generated_program_idem_nonprint", func(_ context.Context, _ any) (any, error) {
		runs.Add(1)
		return map[string]any{"ok": true}, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "idempotent"}})
	program, err := runner.NewGeneratedProgram("idem-nonprint.nflow", strings.Repeat("a", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	cfg, err := runner.BuildGeneratedConfig(nil)
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	cfg.IdempotencyStore = action.NewMemoryIdempotencyStore(time.Hour)

	badKey := strings.Repeat("k", 240) + " bad" // space is outside 0x21–0x7e; length forces the digest path
	ctx := xctx.WithIdempotencyKey(t.Context(), badKey)
	if _, err := runner.ExecuteGeneratedProgram(ctx, cfg, program, map[string]any{"value": "x"}); err == nil {
		t.Fatal("ExecuteGeneratedProgram error = nil, want kernel validation failure for non-printable key")
	}
	if got := runs.Load(); got != 0 {
		t.Fatalf("handler runs=%d, want 0 (invalid key rejected before execution)", got)
	}
}
