package runner_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"

	"github.com/nexssp/flow/compiler"
	modifiers_core "github.com/nexssp/flow/extensions/modifiers_core"
	runtimeext "github.com/nexssp/flow/extensions/runtime"
	"github.com/nexssp/flow/runner"
)

// canonicalSource is the one .nflow source both runners execute in the
// cross-runner dedupe test. The atom sits at a fixed position so the source
// runner's static step name ("<pos>|<atom>") and the generated callsite
// stamped by codegen derivation agree byte for byte.
const canonicalSource = "test.effect:idempotent"

// newCanonicalSourceConfig builds a source-runner Config whose idempotency
// store is the shared journal.
func newCanonicalSourceConfig(t *testing.T, effect action.AnyAction, store action.IdempotencyStore) runner.Config {
	t.Helper()
	bundle := compiler.Bundle{
		ID:        "test-actions",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{effect}}},
	}
	cfg, err := runner.BuildConfig([]compiler.Bundle{bundle, modifiers_core.Bundle(nil), runtimeext.Bundle(nil)})
	if err != nil {
		t.Fatal(err)
	}
	cfg.IdempotencyStore = store
	return cfg
}

// newCanonicalGeneratedProgram builds the precompiled counterpart of
// canonicalSource: the same action wrapped with :idempotent and the
// callsite the builder emits for that source.
func newCanonicalGeneratedProgram(t *testing.T, effect action.AnyAction) runner.GeneratedProgram {
	t.Helper()
	graph := runner.NewGeneratedModifierAction(effect, []runner.GeneratedModifier{{
		Name:     "idempotent",
		Callsite: "canon.nflow:1:1|test.effect",
	}})
	program, err := runner.NewGeneratedProgram("canon.nflow", strings.Repeat("a", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	return program
}

func TestSourceAndGeneratedRunsDedupeAgainstSharedStore(t *testing.T) {
	// Step 4 (A1): the same .nflow source executed through the source
	// runner and through a precompiled program against ONE shared store
	// must derive identical canonical keys — the handler runs exactly
	// once and the second run replays.
	var calls atomic.Int32
	effect := action.New("test.effect", func(_ context.Context, input any) (any, error) {
		calls.Add(1)
		return fmt.Sprintf("done:%v", input), nil
	}).Build()

	journal, err := runner.NewFileJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })

	sourceCfg := newCanonicalSourceConfig(t, effect, journal)
	payload := map[string]any{"value": "same"}
	sourceCtx := xctx.WithIdempotencyKey(t.Context(), "shared-key")
	first, err := runner.Execute(sourceCtx, sourceCfg, canonicalSource, "canon.nflow", payload)
	if err != nil {
		t.Fatalf("source execution: %v", err)
	}
	if first.Output != "done:map[value:same]" {
		t.Fatalf("source output = %#v, want done:map[value:same]", first.Output)
	}

	generatedCfg, err := runner.BuildGeneratedConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	generatedCfg.IdempotencyStore = journal
	program := newCanonicalGeneratedProgram(t, effect)
	second, err := runner.ExecuteGeneratedProgram(sourceCtx, generatedCfg, program, payload)
	if err != nil {
		t.Fatalf("generated execution: %v", err)
	}
	if second.Output != first.Output {
		t.Fatalf("generated output = %#v, want replay of %#v", second.Output, first.Output)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("handler calls = %d, want 1 (cross-runner dedupe against the shared store)", got)
	}
}

func TestCanonicalIdempotencyKeyProperties(t *testing.T) {
	var scope [32]byte
	scope[0] = 7
	// Valid bare keys canonicalize to a version-prefixed 67-byte key that
	// is itself always a valid kernel key, deterministically.
	for _, bare := range []string{"k", strings.Repeat("k", 255), "a.b-c_d~e"} {
		key := runner.CanonicalIdempotencyKeyForTest("step#0", bare, scope)
		if !strings.HasPrefix(key, "v2:") || len(key) != 67 {
			t.Fatalf("canonical key for %d-byte bare = %q, want v2:-prefixed 67 bytes", len(bare), key)
		}
		if again := runner.CanonicalIdempotencyKeyForTest("step#0", bare, scope); again != key {
			t.Fatalf("canonical key not deterministic: %q vs %q", key, again)
		}
	}
	// Step, bare key, and scope hash all participate: changing any one
	// changes the derived key (the scope hash is what keeps different
	// tenants/principals from colliding at the same callsite).
	base := runner.CanonicalIdempotencyKeyForTest("step#0", "key", scope)
	for name, got := range map[string]string{
		"step": runner.CanonicalIdempotencyKeyForTest("step#1", "key", scope),
		"bare": runner.CanonicalIdempotencyKeyForTest("step#0", "other", scope),
	} {
		if got == base {
			t.Fatalf("canonical key ignores %s", name)
		}
	}
	// Invalid-key policy (A4a): keys kernel would reject pass through
	// untouched so kernel validation stays the single rejection point.
	for _, bare := range []string{"", strings.Repeat("k", 256), "has space", "tab\tkey", "del\x7fkey"} {
		if got := runner.CanonicalIdempotencyKeyForTest("step#0", bare, scope); got != bare {
			t.Fatalf("invalid bare %q canonicalized to %q, want pass-through", bare, got)
		}
	}
}

func TestInvalidIdempotencyKeyRejectedOnBothPaths(t *testing.T) {
	// A4a parity: an over-long caller key is rejected by kernel validation
	// on the source runner and on the precompiled path alike — neither
	// path launders it into a valid digest key, and the handler never runs.
	var calls atomic.Int32
	effect := action.New("test.effect", func(_ context.Context, input any) (any, error) {
		calls.Add(1)
		return fmt.Sprintf("done:%v", input), nil
	}).Build()

	journal, err := runner.NewFileJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })

	badCtx := xctx.WithIdempotencyKey(t.Context(), strings.Repeat("k", 300))
	payload := map[string]any{"value": "same"}

	sourceCfg := newCanonicalSourceConfig(t, effect, journal)
	if _, err := runner.Execute(badCtx, sourceCfg, canonicalSource, "canon.nflow", payload); err == nil {
		t.Fatal("source execution with 300-byte key: want kernel validation error, got nil")
	}

	generatedCfg, err := runner.BuildGeneratedConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	generatedCfg.IdempotencyStore = journal
	program := newCanonicalGeneratedProgram(t, effect)
	if _, err := runner.ExecuteGeneratedProgram(badCtx, generatedCfg, program, payload); err == nil {
		t.Fatal("generated execution with 300-byte key: want kernel validation error, got nil")
	}

	if got := calls.Load(); got != 0 {
		t.Fatalf("handler calls = %d, want 0 (invalid key rejected before execution)", got)
	}
}

func TestGeneratedIdempotentWithoutCallsiteStillReplays(t *testing.T) {
	// Hand-built graphs (no codegen callsite) keep working: the store falls
	// back to kernel's key (namespace + scope hash + store-scoped token),
	// and replay still holds.
	var calls atomic.Int32
	target := action.New("test.handbuilt", func(_ context.Context, _ any) (any, error) {
		calls.Add(1)
		return map[string]any{"ok": true}, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "idempotent"}})
	program, err := runner.NewGeneratedProgram("handbuilt.nflow", strings.Repeat("b", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	cfg, err := runner.BuildGeneratedConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg.IdempotencyStore = action.NewMemoryIdempotencyStore(time.Hour)
	ctx := xctx.WithIdempotencyKey(t.Context(), "handbuilt-key")
	for range 2 {
		if _, err := runner.ExecuteGeneratedProgram(ctx, cfg, program, map[string]any{"value": "x"}); err != nil {
			t.Fatalf("ExecuteGeneratedProgram: %v", err)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1 (hand-built graph replays)", got)
	}
}

func TestCallsiteLessGeneratedIdempotentActionsDoNotCollide(t *testing.T) {
	// Review regression (#1): two DIFFERENT hand-built :idempotent actions
	// sharing one store with the same caller key must not replay each
	// other. Without a callsite the store falls back to kernel's key,
	// whose namespace (the action name) keeps them apart.
	var callsA, callsB atomic.Int32
	actionA := action.New("test.collide_a", func(_ context.Context, _ any) (any, error) {
		callsA.Add(1)
		return "A", nil
	}).Build()
	actionB := action.New("test.collide_b", func(_ context.Context, _ any) (any, error) {
		callsB.Add(1)
		return "B", nil
	}).Build()
	cfg, err := runner.BuildGeneratedConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg.IdempotencyStore = action.NewMemoryIdempotencyStore(time.Hour)
	ctx := xctx.WithIdempotencyKey(t.Context(), "shared-caller-key")
	for name, target := range map[string]action.AnyAction{"a": actionA, "b": actionB} {
		graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "idempotent"}})
		program, err := runner.NewGeneratedProgram("collide-"+name+".nflow", strings.Repeat("c", 64), nil, graph)
		if err != nil {
			t.Fatalf("NewGeneratedProgram %s: %v", name, err)
		}
		if _, err := runner.ExecuteGeneratedProgram(ctx, cfg, program, map[string]any{"value": "x"}); err != nil {
			t.Fatalf("ExecuteGeneratedProgram %s: %v", name, err)
		}
	}
	if callsA.Load() != 1 || callsB.Load() != 1 {
		t.Fatalf("calls A=%d B=%d, want 1/1 (distinct actions must not replay each other)", callsA.Load(), callsB.Load())
	}
}

func TestDifferentScopesDoNotCollideAtSameCallsite(t *testing.T) {
	// Review regression (#2): kernel's scope hash (tenant/user/roles…)
	// participates in the canonical key, so the same caller key from two
	// different scopes at the same callsite executes twice — never a
	// cross-scope replay.
	var calls atomic.Int32
	effect := action.New("test.effect", func(_ context.Context, input any) (any, error) {
		calls.Add(1)
		return fmt.Sprintf("done:%v", input), nil
	}).Build()
	cfg, err := runner.BuildGeneratedConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg.IdempotencyStore = action.NewMemoryIdempotencyStore(time.Hour)
	program := newCanonicalGeneratedProgram(t, effect)
	payload := map[string]any{"value": "same"}
	for _, tenant := range []string{"tenant-a", "tenant-b"} {
		ctx := xctx.WithTenantID(t.Context(), tenant)
		ctx = xctx.WithIdempotencyKey(ctx, "order-123")
		if _, err := runner.ExecuteGeneratedProgram(ctx, cfg, program, payload); err != nil {
			t.Fatalf("tenant %s: %v", tenant, err)
		}
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("handler calls = %d, want 2 (one per scope)", got)
	}
}

func TestRepeatedCallsiteInvocationsGetDistinctOccurrences(t *testing.T) {
	// Review regression (#3): repeated invocations of the same generated
	// callsite within one execution must advance the occurrence counter
	// (#0, #1, …) instead of collapsing onto #0. The counters are bound
	// into ctx by ensureStepCounters, so repeated invocations sharing one
	// execution context advance.
	//
	// The repetition happens INSIDE one ExecuteGeneratedProgram call: a
	// wrapper action invokes the idempotent graph twice with the execution
	// context. Two separate top-level executions are a different contract
	// (each binds fresh counters, so an identical retry correctly replays
	// on #0) and must not be conflated with within-execution repetition.
	var calls atomic.Int32
	target := action.New("test.repeated", func(_ context.Context, _ any) (any, error) {
		calls.Add(1)
		return map[string]any{"ok": true}, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{
		Name:     "idempotent",
		Callsite: "repeat.nflow:1:1|test.repeated",
	}})
	// Invoke the idempotent graph twice from one execution, propagating the
	// execution context (with its bound counters and scoped token) so the
	// step-identity middleware advances #0 -> #1 across invocations.
	invoker := action.New("test.repeated_invoker", func(ctx context.Context, input any) (any, error) {
		for range 2 {
			if _, err := action.InvokeAny(ctx, graph, input); err != nil {
				return nil, err
			}
		}
		return map[string]any{"ok": true}, nil
	}).Build()
	cfg, err := runner.BuildGeneratedConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg.IdempotencyStore = action.NewMemoryIdempotencyStore(time.Hour)
	program, err := runner.NewGeneratedProgram("repeat.nflow", strings.Repeat("d", 64), nil, invoker)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	ctx := xctx.WithIdempotencyKey(t.Context(), "repeat-key")
	if _, err := runner.ExecuteGeneratedProgram(ctx, cfg, program, map[string]any{"value": "x"}); err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("handler calls = %d, want 2 (distinct occurrences must not replay each other)", got)
	}
}
