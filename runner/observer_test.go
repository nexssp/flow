package runner_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/observe"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

const observerTestSource = `probe.echo(api_key: "topsecret", token: "response-secret", visible: "ok")`

func TestObserverHookCapturesKernelLifecycleAndKeepsLegacyTrace(t *testing.T) {
	var live bytes.Buffer
	observer := runner.NewObserver(&live, 3)
	hook := observer.Hook()
	ctx := context.Background()
	meta := &action.Meta{Name: "test.observed"}
	req := map[string]any{"api_key": "topsecret", "visible": "request"}
	res := map[string]any{"token": "response-secret", "visible": "response"}

	hook.OnRetry(ctx, req, 2, errors.New("retry"), meta)
	hook.OnCacheHit(ctx, req, res, meta)
	hook.OnCacheMiss(ctx, req, meta)
	hook.OnTimeout(ctx, req, meta)
	hook.OnCancel(ctx, req, meta)
	hook.OnPanic(ctx, req, "panic-value", meta)
	hook.OnCoalesced(ctx, req, meta)
	hook.OnDeduplicated(ctx, req, meta)
	hook.OnSuccess(ctx, req, res, meta)
	hook.OnError(ctx, req, errors.New("action failed"), meta)

	wantKinds := []string{
		observe.KindRetry,
		observe.KindCacheHit,
		observe.KindCacheMiss,
		observe.KindTimeout,
		observe.KindCanceled,
		observe.KindPanic,
		observe.KindCoalesced,
		observe.KindDeduplicated,
		observe.KindSuccess,
		observe.KindError,
	}
	events := observer.Events()
	if len(events) != len(wantKinds) {
		t.Fatalf("captured %d events, want %d: %+v", len(events), len(wantKinds), events)
	}
	for i, kind := range wantKinds {
		if events[i].Kind != kind || events[i].Action != meta.Name {
			t.Errorf("event[%d] = {kind:%q action:%q}, want {kind:%q action:%q}", i, events[i].Kind, events[i].Action, kind, meta.Name)
		}
	}
	if events[0].Attempt != 2 || events[5].Recovered != nil {
		t.Fatalf("retry metadata or payload-free panic event is incorrect: retry=%+v panic=%+v", events[0], events[5])
	}

	if got := observer.ActionNames(); len(got) != 2 || got[0] != meta.Name || got[1] != meta.Name {
		t.Fatalf("legacy action names = %#v, want two terminal action rows", got)
	}
	if got := strings.Count(live.String(), "  ✓ test.observed") + strings.Count(live.String(), "  ✗ test.observed"); got != 2 {
		t.Fatalf("live trace printed %d terminal rows, want 2; output:\n%s", got, live.String())
	}
	if strings.Contains(live.String(), "topsecret") || strings.Contains(live.String(), "response-secret") ||
		!strings.Contains(live.String(), "in:  <omitted; intermediate payload>") ||
		!strings.Contains(live.String(), "out: <omitted; intermediate payload>") {
		t.Fatalf("verbose trace exposed intermediate payloads:\n%s", live.String())
	}
	if strings.Contains(live.String(), "retry") || strings.Contains(live.String(), "cache_hit") {
		t.Fatalf("non-terminal Kernel events changed legacy CLI live output:\n%s", live.String())
	}
	var summary bytes.Buffer
	observer.PrintSummary(&summary)
	if got := strings.Count(summary.String(), "test.observed"); got != 2 {
		t.Fatalf("legacy summary contains %d action rows, want 2:\n%s", got, summary.String())
	}
}

func TestObserverSnapshotDoesNotExposePayloadSecrets(t *testing.T) {
	observer := runner.NewObserver(nil, 0)
	hook := observer.Hook()
	hook.OnSuccess(context.Background(),
		map[string]any{"api_key": "request-secret", "visible": "request"},
		map[string]any{"password": "response-secret", "visible": "response"},
		&action.Meta{Name: "test.private"},
	)

	events := observer.Events()
	if len(events) != 1 {
		t.Fatalf("snapshot has %d events, want one", len(events))
	}
	event := events[0]
	if event.Request != nil || event.Response != nil || event.Error != nil || event.Recovered != nil {
		t.Fatalf("Flow-owned snapshot retained payload data: %+v", event)
	}
	if snapshot := fmt.Sprintf("%#v", events); strings.Contains(snapshot, "request-secret") || strings.Contains(snapshot, "response-secret") {
		t.Fatalf("secret was retrievable from Flow-owned snapshot: %s", snapshot)
	}
	if event.Kind != observe.KindSuccess || event.Action != "test.private" {
		t.Fatalf("payload stripping lost lifecycle metadata: %+v", event)
	}
}

func TestObserverEventSnapshotIsBoundedAndConcurrencySafe(t *testing.T) {
	observer := runner.NewObserver(nil, 0)
	const callers = 8
	const each = 128
	var wg sync.WaitGroup
	for caller := range callers {
		wg.Add(1)
		go func(caller int) {
			defer wg.Done()
			for i := range each {
				observer.Emit(context.Background(), observe.Event{
					Kind:   observe.KindRetry,
					Action: fmt.Sprintf("worker-%d-event-%d", caller, i),
				})
			}
		}(caller)
	}
	wg.Wait()

	events := observer.Events()
	if len(events) != 256 {
		t.Fatalf("bounded snapshot has %d events, want capacity 256", len(events))
	}
	for _, event := range events {
		if event.Kind != observe.KindRetry || !strings.HasPrefix(event.Action, "worker-") {
			t.Fatalf("corrupt or unexpected concurrent event: %+v", event)
		}
	}
	events[0].Action = "mutated snapshot"
	if got := observer.Events()[0].Action; got == "mutated snapshot" {
		t.Fatal("modifying an event snapshot changed the observer's retained events")
	}
}

func TestObserverSerializesCompleteVerboseEventOutput(t *testing.T) {
	var live bytes.Buffer
	observer := runner.NewObserver(&live, 3)
	const callers = 8
	const each = 64
	var wg sync.WaitGroup
	for caller := range callers {
		wg.Add(1)
		go func(caller int) {
			defer wg.Done()
			for i := range each {
				observer.Emit(context.Background(), observe.Event{
					Kind:     observe.KindSuccess,
					Action:   fmt.Sprintf("worker-%d-event-%d", caller, i),
					Duration: time.Millisecond,
				})
			}
		}(caller)
	}
	wg.Wait()

	lines := strings.Split(strings.TrimSuffix(live.String(), "\n"), "\n")
	if want := callers * each * 3; len(lines) != want {
		t.Fatalf("verbose output has %d lines, want %d; output starts %q", len(lines), want, strings.Join(lines[:min(len(lines), 12)], "\n"))
	}
	seen := make(map[string]struct{}, callers*each)
	for i := 0; i < len(lines); i += 3 {
		if !strings.HasPrefix(lines[i], "  ✓ worker-") || lines[i+1] != "      in:  <omitted; intermediate payload>" || lines[i+2] != "      out: <omitted; intermediate payload>" {
			t.Fatalf("event output block at lines %d-%d is interleaved or incomplete: %q", i+1, i+3, lines[i:min(i+3, len(lines))])
		}
		seen[strings.TrimSpace(strings.TrimPrefix(lines[i], "  ✓ "))] = struct{}{}
	}
	if want := callers * each; len(seen) != want {
		t.Fatalf("received %d distinct event blocks, want %d", len(seen), want)
	}
}

func TestObserverRecordAndActionHistoryAreBounded(t *testing.T) {
	observer := runner.NewObserver(nil, 0)
	const capacity = 256
	count := capacity + 10
	for i := range count {
		observer.Emit(context.Background(), observe.Event{
			Kind:     observe.KindSuccess,
			Action:   fmt.Sprintf("action-%d", i),
			Duration: time.Millisecond,
			Time:     time.Now(),
		})
	}

	records := observer.Records()
	if len(records) != capacity {
		t.Fatalf("records retained %d entries, want %d", len(records), capacity)
	}
	if records[0].Action != "action-10" {
		t.Fatalf("records start at %q, want action-10", records[0].Action)
	}
	actions := observer.ActionNames()
	if len(actions) != capacity {
		t.Fatalf("action history retained %d entries, want %d", len(actions), capacity)
	}
	if actions[0] != "action-10" || actions[len(actions)-1] != fmt.Sprintf("action-%d", count-1) {
		t.Fatalf("action history has unexpected bounds/order: %d entries, first %q, last %q", len(actions), actions[0], actions[len(actions)-1])
	}
	if observer.ActionNamesComplete() {
		t.Fatal("truncated action history was reported as complete")
	}

	var summary bytes.Buffer
	observer.PrintSummary(&summary)
	if !strings.Contains(summary.String(), "earlier trace records omitted") {
		t.Fatalf("summary did not disclose omitted records:\n%s", summary.String())
	}
}

func TestExecute_ConfigEventSinkReceivesKernelLifecycleEvents(t *testing.T) {
	cfg := observerTestConfig(t)
	sink := &eventCollector{}
	cfg.EventSink = sink

	_, err := runner.Execute(t.Context(), cfg, observerTestSource, "observer-event-sink.nflow", nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for _, event := range sink.Events() {
		if event.Action == "probe.echo" && event.Kind == observe.KindSuccess {
			response, ok := event.Response.(map[string]any)
			if !ok || response["api_key"] != "topsecret" || response["token"] != "response-secret" {
				t.Fatalf("explicit Config.EventSink did not receive the unmodified Kernel payload: %+v", event)
			}
			return
		}
	}
	t.Fatalf("Config.EventSink did not receive probe.echo lifecycle event: %+v", sink.Events())
}

func TestRunSourceWithoutActionAssertionsPreservesConfigEventSink(t *testing.T) {
	cfg := observerTestConfig(t)
	sink := &eventCollector{}
	cfg.EventSink = sink
	var stdout, stderr bytes.Buffer
	code := runner.RunSource(t.Context(), cfg, observerTestSource, "observer-explicit-sink.nflow", nil, runner.Opts{
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if code != 0 {
		t.Fatalf("RunSource returned %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	for _, event := range sink.Events() {
		if event.Action == "probe.echo" && event.Kind == observe.KindSuccess {
			return
		}
	}
	t.Fatalf("explicit Config.EventSink did not receive probe.echo lifecycle event: %+v", sink.Events())
}

func TestRunSourcePreservesLegacyVerbosityAndOmitsIntermediatePayloads(t *testing.T) {
	cfg := observerTestConfig(t)
	for _, tc := range []struct {
		verbosity int
		want      []string
		absent    []string
	}{
		{verbosity: 0, want: []string{`{"__root__":null,"api_key":"topsecret","token":"response-secret","visible":"ok"}`}, absent: []string{"EXECUTION TRACE", "      in:  ", "✓ probe.echo"}},
		{verbosity: 1, want: []string{"✓ map[__root__:map[] api_key:topsecret token:response-secret visible:ok]", "compile:", "run:", "EXECUTION TRACE"}, absent: []string{"      in:  "}},
		{verbosity: 2, want: []string{"✓ probe.echo", "EXECUTION TRACE"}, absent: []string{"      in:  "}},
		{verbosity: 3, want: []string{"✓ probe.echo", "EXECUTION TRACE", "in:  <omitted; intermediate payload>", "out: <omitted; intermediate payload>"}},
	} {
		var stdout, stderr bytes.Buffer
		code := runner.RunSource(t.Context(), cfg, observerTestSource, "observer-output.nflow", nil, runner.Opts{
			Verbosity: tc.verbosity,
			Stdout:    &stdout,
			Stderr:    &stderr,
		})
		if code != 0 {
			t.Fatalf("verbosity %d: RunSource returned %d, stderr=%s", tc.verbosity, code, stderr.String())
		}
		got := stdout.String()
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("verbosity %d output missing %q:\n%s", tc.verbosity, want, got)
			}
		}
		for _, absent := range tc.absent {
			if strings.Contains(got, absent) {
				t.Errorf("verbosity %d output unexpectedly contains %q:\n%s", tc.verbosity, absent, got)
			}
		}
		if tc.verbosity == 0 && got != `{"__root__":null,"api_key":"topsecret","token":"response-secret","visible":"ok"}`+"\n" {
			t.Errorf("verbosity 0 stdout changed: got %q", got)
		}
		if tc.verbosity >= 3 {
			for line := range strings.SplitSeq(got, "\n") {
				if (strings.Contains(line, "      in:  ") || strings.Contains(line, "      out: ")) &&
					(!strings.Contains(line, "<omitted; intermediate payload>")) {
					t.Errorf("verbosity 3 trace did not omit intermediate payload: %s", line)
				}
			}
		}
	}
}

func observerTestConfig(t *testing.T) runner.Config {
	t.Helper()
	echo := action.New("probe.echo", func(_ context.Context, input any) (any, error) {
		return input, nil
	}).Build()
	bundles := append(native.Bundles(), compiler.Bundle{
		ID: "observer-regression-test",
		Libraries: []action.Library{{
			Name:    "probe",
			Actions: []action.AnyAction{echo},
		}},
	})
	cfg, err := runner.BuildConfig(bundles)
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	return cfg
}

type eventCollector struct {
	mu     sync.Mutex
	events []observe.Event
}

func (c *eventCollector) Emit(_ context.Context, event observe.Event) {
	c.mu.Lock()
	c.events = append(c.events, event)
	c.mu.Unlock()
}

func (c *eventCollector) Events() []observe.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]observe.Event(nil), c.events...)
}

func TestObserverNilReceiverMethodsAreSafe(t *testing.T) {
	var observer *runner.Observer

	if got := observer.Records(); got != nil {
		t.Fatalf("nil Observer.Records() = %#v, want nil", got)
	}
	if got := observer.ActionNames(); got != nil {
		t.Fatalf("nil Observer.ActionNames() = %#v, want nil", got)
	}
	if observer.ActionNamesComplete() {
		t.Fatal("nil Observer.ActionNamesComplete() = true, want false")
	}

	var summary bytes.Buffer
	observer.PrintSummary(&summary)
	if summary.Len() != 0 {
		t.Fatalf("nil Observer.PrintSummary wrote %q, want no output", summary.String())
	}
}
