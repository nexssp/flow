package resilience

import (
	"context"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
)

type pluggableBackend struct {
	allowed  bool
	permit   any
	outcomes []action.CircuitBreakerOutcome
}

func (b *pluggableBackend) Acquire(context.Context, string, action.CircuitBreakerConfig) (action.CircuitBreakerPermit, bool, error) {
	return b.permit, b.allowed, nil
}

func (b *pluggableBackend) Complete(_ context.Context, _ string, _ action.CircuitBreakerPermit, outcome action.CircuitBreakerOutcome) error {
	b.outcomes = append(b.outcomes, outcome)
	return nil
}

func TestAdviseUsesPluggableCircuitBreakerBackend(t *testing.T) {
	cfg, err := ConfigFromOptions(map[string]string{
		"failure_threshold": "1",
		"reset_timeout":     "1s",
	})
	if err != nil {
		t.Fatal(err)
	}
	backend := &pluggableBackend{allowed: true, permit: "permit"}
	cfg.Backend = backend
	atom := &compiler.Atom{Name: "test.backend", Modifiers: []string{"circuit_breaker=shared"}}
	builder := action.New[any, any]("test.backend", func(context.Context, any) (any, error) {
		return "ok", nil
	})
	if err := advise(cfg, atom, builder); err != nil {
		t.Fatal(err)
	}
	if len(atom.Modifiers) != 0 {
		t.Fatalf("remaining modifiers = %#v", atom.Modifiers)
	}
	got, err := builder.Build().Do(t.Context(), nil)
	if err != nil || got != "ok" {
		t.Fatalf("got = %#v, err = %v", got, err)
	}
	if len(backend.outcomes) != 1 || backend.outcomes[0].Err != nil || backend.outcomes[0].Canceled {
		t.Fatalf("backend outcomes = %#v", backend.outcomes)
	}
}

func TestAdvisePluggableBackendUsesDerivedActionKey(t *testing.T) {
	cfg, err := ConfigFromOptions(nil)
	if err != nil {
		t.Fatal(err)
	}
	var acquiredKey string
	backend := &keyRecordingBackend{onAcquire: func(key string) { acquiredKey = key }}
	cfg.Backend = backend
	atom := &compiler.Atom{Name: "test.derived", Modifiers: []string{"circuit_breaker"}}
	builder := action.New[any, any]("test.derived", func(context.Context, any) (any, error) {
		return "ok", nil
	})
	if err := advise(cfg, atom, builder); err != nil {
		t.Fatal(err)
	}
	if _, err := builder.Build().Do(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if acquiredKey != "test.derived" {
		t.Fatalf("acquired key = %q, want test.derived", acquiredKey)
	}
}

type keyRecordingBackend struct {
	onAcquire func(string)
}

func (b *keyRecordingBackend) Acquire(_ context.Context, key string, _ action.CircuitBreakerConfig) (action.CircuitBreakerPermit, bool, error) {
	b.onAcquire(key)
	return nil, true, nil
}

func (b *keyRecordingBackend) Complete(context.Context, string, action.CircuitBreakerPermit, action.CircuitBreakerOutcome) error {
	return nil
}
