package syntax_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

// sagaRecorder collects an ordered event log shared by the test
// actions below, so execution and compensation order are directly
// observable instead of inferred.
type sagaRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *sagaRecorder) add(event string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *sagaRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

// sagaStepAction returns an action that records its name and
// returns its input unchanged; when failErr is non-nil it records
// and then returns that error.
func sagaStepAction(rec *sagaRecorder, name string, failErr error) action.AnyAction {
	return action.New("probe."+name, func(_ context.Context, input any) (any, error) {
		rec.add(name)
		if failErr != nil {
			return nil, failErr
		}
		return input, nil
	}).Build()
}

func sagaTestConfig(t *testing.T, rec *sagaRecorder, failStep3, failUndo bool, journal action.SagaJournal) runner.Config {
	t.Helper()
	boom := errors.New("step3 exploded")
	undoBoom := errors.New("undo exploded")
	fail := func(on bool, err error) error {
		if on {
			return err
		}
		return nil
	}
	cfg, err := runner.BuildConfig(append(native.SelftestBundles(), compiler.Bundle{
		ID: "saga-test",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{
			sagaStepAction(rec, "charge", nil),
			sagaStepAction(rec, "book", nil),
			sagaStepAction(rec, "confirm", fail(failStep3, boom)),
			sagaStepAction(rec, "refund", fail(failUndo, undoBoom)),
			sagaStepAction(rec, "cancel", nil),
			sagaStepAction(rec, "unconfirm", nil),
		}}},
	}))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	cfg.SagaJournal = journal
	return cfg
}

const sagaSource = `saga {
  probe.charge :compensate probe.refund,
  probe.book :compensate probe.cancel,
  probe.confirm :compensate probe.unconfirm
}`

func TestSagaRunsStepsInOrderAndSkipsCompensationsOnSuccess(t *testing.T) {
	rec := &sagaRecorder{}
	cfg := sagaTestConfig(t, rec, false, false, nil)

	if _, err := runner.Execute(t.Context(), cfg, sagaSource, "saga.nflow", map[string]any{"v": 1}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	got := strings.Join(rec.snapshot(), ",")
	if got != "charge,book,confirm" {
		t.Fatalf("events = %q, want charge,book,confirm (no compensations on success)", got)
	}
}

func TestSagaCompensatesInReverseOrderOnFailure(t *testing.T) {
	rec := &sagaRecorder{}
	cfg := sagaTestConfig(t, rec, true, false, nil)

	_, err := runner.Execute(t.Context(), cfg, sagaSource, "saga.nflow", map[string]any{"v": 1})
	if err == nil {
		t.Fatal("Execute succeeded, want step3 failure")
	}
	if !strings.Contains(err.Error(), "confirm") {
		t.Fatalf("error %q does not name the failing step confirm", err)
	}
	got := strings.Join(rec.snapshot(), ",")
	want := "charge,book,confirm,cancel,refund"
	if got != want {
		t.Fatalf("events = %q, want %q (reverse-order compensation, failing step not compensated)", got, want)
	}
}

func TestSagaReportsCompensationFailureDistinctly(t *testing.T) {
	rec := &sagaRecorder{}
	cfg := sagaTestConfig(t, rec, true, true, nil)

	_, err := runner.Execute(t.Context(), cfg, sagaSource, "saga.nflow", map[string]any{"v": 1})
	if err == nil {
		t.Fatal("Execute succeeded, want step3 failure")
	}
	msg := err.Error()
	if !strings.Contains(msg, "confirm") || !strings.Contains(msg, "compensation") {
		t.Fatalf("error %q must name the failing step and the compensation failure distinctly", msg)
	}
	got := strings.Join(rec.snapshot(), ",")
	if got != "charge,book,confirm,cancel,refund" {
		t.Fatalf("events = %q, want both compensations attempted despite refund failure", got)
	}
}

// TestSagaJournalResumeContinuesRollback proves the journal path
// with the kernel's rollback-resume semantics: a previous run
// crashed mid-rollback (steps 1-2 completed, step 3 failed, step
// 2's compensation recorded, step 1's compensation pending). A
// later call with the same execution ID must run ONLY the pending
// compensation and return the recorded failure — completed steps
// and already-compensated steps never re-run, and the failed step
// is never retried.
func TestSagaJournalResumeContinuesRollback(t *testing.T) {
	rec := &sagaRecorder{}
	journal := action.NewMemorySagaJournal()
	ctx := xctx.WithExecutionID(t.Context(), "saga-exec-1")

	// Seed the crashed run's journal exactly as the kernel engine
	// would have appended it before dying mid-rollback.
	seed := []action.SagaEvent{
		{Kind: action.SagaEventStarted},
		{Kind: action.SagaEventStepCompleted, Step: "probe.charge", StepIndex: 0},
		{Kind: action.SagaEventStepCompleted, Step: "probe.book", StepIndex: 1},
		{Kind: action.SagaEventStepFailed, Step: "probe.confirm", StepIndex: 2, Error: "step3 exploded"},
		{Kind: action.SagaEventCompensationCompleted, Step: "probe.book", StepIndex: 1},
	}
	for _, event := range seed {
		if err := journal.Append(ctx, "saga-exec-1", event); err != nil {
			t.Fatalf("seed journal: %v", err)
		}
	}

	cfg := sagaTestConfig(t, rec, false, false, journal)
	_, err := runner.Execute(ctx, cfg, sagaSource, "saga.nflow", map[string]any{"v": 1})
	if err == nil {
		t.Fatal("resume Execute succeeded, want the recorded step3 failure replayed")
	}
	if !strings.Contains(err.Error(), "confirm") {
		t.Fatalf("resume error %q does not name the recorded failing step", err)
	}
	got := strings.Join(rec.snapshot(), ",")
	if got != "refund" {
		t.Fatalf("resume events = %q, want only refund (pending compensation; steps and cancel not re-run)", got)
	}
}

func TestSagaRejectsDuplicateCompensate(t *testing.T) {
	rec := &sagaRecorder{}
	cfg := sagaTestConfig(t, rec, false, false, nil)

	_, err := runner.Execute(t.Context(), cfg, `saga { probe.charge :compensate probe.refund :compensate probe.cancel }`, "saga.nflow", nil)
	if err == nil {
		t.Fatal("Execute succeeded, want duplicate-:compensate compile error")
	}
	if !strings.Contains(err.Error(), "duplicate :compensate") {
		t.Fatalf("error %q does not name the duplicate :compensate", err)
	}
}

// TestSagaStepErrorKindPreserved proves a step failure keeps its
// original xerr classification: sagaFailureError wraps with %w and
// must not reclassify every failure as KindValidation.
func TestSagaStepErrorKindPreserved(t *testing.T) {
	rec := &sagaRecorder{}
	cfg, err := runner.BuildConfig(append(native.SelftestBundles(), compiler.Bundle{
		ID: "saga-kind-test",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{
			sagaStepAction(rec, "charge", nil),
			sagaStepAction(rec, "confirm", xerr.Unavailable("upstream down")),
		}}},
	}))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	src := `saga {
	  probe.charge :compensate probe.charge,
	  probe.confirm
	}`

	_, err = runner.Execute(t.Context(), cfg, src, "saga.nflow", map[string]any{"v": 1})
	if err == nil {
		t.Fatal("Execute succeeded, want step failure")
	}
	if kind := xerr.KindFrom(err); kind != xerr.KindUnavailable {
		t.Fatalf("error kind = %v, want %v (step classification must be preserved, err=%v)", kind, xerr.KindUnavailable, err)
	}
	// The step error text must appear exactly once: sagaFailureError
	// appends it via the trailing %w only, never also in the prefix.
	if n := strings.Count(err.Error(), "upstream down"); n != 1 {
		t.Fatalf("step error text appears %d times in %q, want exactly 1", n, err.Error())
	}
}

// TestSagaNamesStepWithoutCompensate proves a completed step that
// declared no :compensate is named in the failure error (the kernel
// reports it only as a bare uncompensated flag).
func TestSagaNamesStepWithoutCompensate(t *testing.T) {
	rec := &sagaRecorder{}
	cfg := sagaTestConfig(t, rec, true, false, nil)
	src := `saga {
	  probe.charge,
	  probe.book :compensate probe.cancel,
	  probe.confirm :compensate probe.unconfirm
	}`

	_, err := runner.Execute(t.Context(), cfg, src, "saga.nflow", map[string]any{"v": 1})
	if err == nil {
		t.Fatal("Execute succeeded, want step3 failure")
	}
	msg := err.Error()
	if !strings.Contains(msg, "probe.charge") || !strings.Contains(msg, "without :compensate") {
		t.Fatalf("error %q must name the uncompensated completed step probe.charge", msg)
	}
	got := strings.Join(rec.snapshot(), ",")
	if got != "charge,book,confirm,cancel" {
		t.Fatalf("events = %q, want charge,book,confirm,cancel (charge has no compensation to run)", got)
	}
}

// TestSagaConcurrentExecutionsUsePerCallJournal proves concurrent
// executions of ONE compiled saga action each journal into their
// own host journal: the saga builder must be constructed per call,
// never shared mutable compile-time state. The runner compiles per
// Execute call, so this compiles once via compiler.CompileAction
// (the pattern hosts holding a built action use) and invokes the
// same action concurrently. Run under -race.
func TestSagaConcurrentExecutionsUsePerCallJournal(t *testing.T) {
	rec := &sagaRecorder{}
	journalA := action.NewMemorySagaJournal()
	journalB := action.NewMemorySagaJournal()
	cfg := sagaTestConfig(t, rec, false, false, journalA)

	// Compile once with the runner config's own tables (the exact
	// production wiring), then invoke the same built action
	// concurrently. runner.Execute compiles per call and would give
	// every goroutine its own program, never exercising the race.
	compiled, err := compiler.CompileAction(
		cfg.Resolver,
		cfg.Directives,
		cfg.Modifiers,
		cfg.Operators,
		cfg.PrimariesFor(nil),
	).Do(t.Context(), compiler.CompileReq{
		Source: "probe.book -> " + sagaSource,
		Name:   "saga.nflow",
	})
	if err != nil {
		t.Fatalf("CompileAction: %v", err)
	}
	program := compiled.Program
	if program == nil {
		t.Fatal("compiled saga action is nil")
	}

	const calls = 16
	var wg sync.WaitGroup
	errs := make(chan error, calls)
	for i := range calls {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			journal := journalA
			execID := "saga-host-a"
			if n%2 == 1 {
				journal = journalB
				execID = "saga-host-b"
			}
			ctx := xctx.WithExecutionID(t.Context(), execID)
			ctx = compiler.WithSagaJournal(ctx, journal)
			_, err := action.InvokeAny(ctx, program, map[string]any{"v": n})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Execute: %v", err)
		}
	}
	// Each host's journal must hold its own host's execution events
	// and none of the other host's: with a shared builder, concurrent
	// Journal() overwrites send events to the wrong host's journal
	// (and -race flags the unsynchronized field access).
	for _, tc := range []struct {
		name, ownID, otherID string
		journal              action.SagaJournal
	}{
		{"A", "saga-host-a", "saga-host-b", journalA},
		{"B", "saga-host-b", "saga-host-a", journalB},
	} {
		own, err := tc.journal.Load(t.Context(), tc.ownID)
		if err != nil {
			t.Fatalf("journal %s Load own: %v", tc.name, err)
		}
		if len(own) == 0 {
			t.Fatalf("journal %s has no events for its own host %q; executions journaled into the wrong (shared) builder", tc.name, tc.ownID)
		}
		other, err := tc.journal.Load(t.Context(), tc.otherID)
		if err != nil {
			t.Fatalf("journal %s Load other: %v", tc.name, err)
		}
		if len(other) != 0 {
			t.Fatalf("journal %s holds %d events for the other host %q; cross-host journal corruption", tc.name, len(other), tc.otherID)
		}
	}
}
