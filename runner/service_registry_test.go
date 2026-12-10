package runner_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/contracts"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func registryTestConfig(t *testing.T, bundles ...compiler.Bundle) runner.Config {
	t.Helper()
	all := append(native.Bundles(), bundles...)
	cfg, err := runner.BuildConfig(all)
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	return cfg
}

func registryTestAction(name string, fn func(context.Context, any) (any, error)) action.AnyAction {
	return action.New(name, fn).Build()
}

func TestServiceProvidersResolveAndArePerInvocation(t *testing.T) {
	var providerCalls atomic.Int32
	read := registryTestAction("test.registry_read", func(ctx context.Context, _ any) (any, error) {
		registry, ok := contracts.ServiceRegistryFromContext(ctx)
		if !ok {
			return nil, errors.New("registry missing from action context")
		}
		value, ok := registry.Get("test.service")
		if !ok {
			return nil, errors.New("test.service missing")
		}
		return value, nil
	})
	bundle := compiler.Bundle{
		ID:        "service-registry-success-test",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{read}}},
		ServiceProviders: []contracts.ServiceProvider{
			{
				ID: "test.provider.base", Provides: []string{"test.base"},
				New: func(context.Context, contracts.ServiceLookup) (map[string]any, contracts.ServiceCleanupFunc, error) {
					return map[string]any{"test.base": "base"}, nil, nil
				},
			},
			{
				ID: "test.provider.service", Provides: []string{"test.service"}, Requires: []string{"test.base"},
				New: func(_ context.Context, registry contracts.ServiceLookup) (map[string]any, contracts.ServiceCleanupFunc, error) {
					base, ok := registry.Get("test.base")
					if !ok || base != "base" {
						return nil, nil, errors.New("dependency was not initialized first")
					}
					return map[string]any{"test.service": providerCalls.Add(1)}, nil, nil
				},
			},
		},
		RequiredServices: []string{"test.service"},
	}
	cfg := registryTestConfig(t, bundle)
	compiled, err := runner.Compile(t.Context(), cfg, "test.registry_read", "registry.nflow")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	for i := int32(1); i <= 2; i++ {
		result, err := runner.ExecuteCompiled(t.Context(), cfg, compiled, "test.registry_read", "registry.nflow", nil)
		if err != nil {
			t.Fatalf("ExecuteCompiled %d: %v", i, err)
		}
		if result.Output != i {
			t.Errorf("execution %d output = %#v, want invocation-local value %d", i, result.Output, i)
		}
	}
	if got := providerCalls.Load(); got != 2 {
		t.Fatalf("provider calls = %d, want one per invocation", got)
	}
}

func TestProviderFactoriesReceiveReadOnlyRegistry(t *testing.T) {
	provider := contracts.ServiceProvider{
		ID: "test.provider.read_only", Provides: []string{"test.read_only"},
		New: func(ctx context.Context, lookup contracts.ServiceLookup) (map[string]any, contracts.ServiceCleanupFunc, error) {
			if _, writable := lookup.(interface{ Register(string, any) error }); writable {
				return nil, nil, errors.New("provider lookup exposes Register")
			}
			fromContext, ok := contracts.ServiceRegistryFromContext(ctx)
			if !ok {
				return nil, nil, errors.New("provider context has no service lookup")
			}
			if _, writable := fromContext.(interface{ Register(string, any) error }); writable {
				return nil, nil, errors.New("provider context exposes Register")
			}
			return map[string]any{"test.read_only": true}, nil, nil
		},
	}
	actionToRun := registryTestAction("test.read_only", func(context.Context, any) (any, error) { return true, nil })
	cfg := registryTestConfig(t, compiler.Bundle{
		ID: "read-only-service-registry-test", Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{actionToRun}}},
		ServiceProviders: []contracts.ServiceProvider{provider}, RequiredServices: []string{"test.read_only"},
	})
	compiled, err := runner.Compile(t.Context(), cfg, "test.read_only", "read-only-registry.nflow")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if _, err := runner.ExecuteCompiled(t.Context(), cfg, compiled, "test.read_only", "read-only-registry.nflow", nil); err != nil {
		t.Fatalf("provider registry lookup: %v", err)
	}
}

func TestServiceRegistryRejectsNilUnsafePointer(t *testing.T) {
	registry := contracts.NewServiceRegistry()
	var value unsafe.Pointer
	if err := registry.Register("test.nil_pointer", value); err == nil {
		t.Fatal("Register accepted a nil unsafe.Pointer")
	}
}

func TestBuildConfigRejectsInvalidServiceProviderPlans(t *testing.T) {
	valid := func(id string, provides, requires []string) contracts.ServiceProvider {
		return contracts.ServiceProvider{
			ID: id, Provides: provides, Requires: requires,
			New: func(context.Context, contracts.ServiceLookup) (map[string]any, contracts.ServiceCleanupFunc, error) {
				return map[string]any{}, nil, nil
			},
		}
	}
	cases := []struct {
		name    string
		bundles []compiler.Bundle
		want    string
	}{
		{name: "invalid provider ID", bundles: []compiler.Bundle{{ID: "invalid-service-name", ServiceProviders: []contracts.ServiceProvider{valid("Bad.ID", []string{"test.slot"}, nil)}}}, want: "invalid service provider ID"},
		{name: "invalid slot", bundles: []compiler.Bundle{{ID: "invalid-service-slot", ServiceProviders: []contracts.ServiceProvider{valid("test.provider", []string{"Bad Slot"}, nil)}}}, want: "invalid provided service slot name"},
		{name: "nil factory", bundles: []compiler.Bundle{{ID: "nil-service-factory", ServiceProviders: []contracts.ServiceProvider{{ID: "test.provider", Provides: []string{"test.slot"}}}}}, want: "nil factory"},
		{name: "duplicate provider IDs", bundles: []compiler.Bundle{{ID: "duplicate-provider-a", ServiceProviders: []contracts.ServiceProvider{valid("test.provider", []string{"test.a"}, nil)}}, {ID: "duplicate-provider-b", ServiceProviders: []contracts.ServiceProvider{valid("test.provider", []string{"test.b"}, nil)}}}, want: "duplicate service provider ID"},
		{name: "ambiguous slot", bundles: []compiler.Bundle{{ID: "ambiguous-provider-a", ServiceProviders: []contracts.ServiceProvider{valid("test.provider.a", []string{"test.slot"}, nil)}}, {ID: "ambiguous-provider-b", ServiceProviders: []contracts.ServiceProvider{valid("test.provider.b", []string{"test.slot"}, nil)}}}, want: "ambiguous service slot"},
		{name: "missing dependency", bundles: []compiler.Bundle{{ID: "missing-service-dependency", ServiceProviders: []contracts.ServiceProvider{valid("test.provider", []string{"test.out"}, []string{"test.missing"})}}}, want: "requires missing service slot"},
		{name: "missing required slot", bundles: []compiler.Bundle{{ID: "missing-required-service", RequiredServices: []string{"test.missing"}}}, want: "has no provider"},
		{name: "duplicate dependency", bundles: []compiler.Bundle{{ID: "duplicate-service-dependency", ServiceProviders: []contracts.ServiceProvider{valid("test.provider.a", []string{"test.a"}, nil), valid("test.provider.b", []string{"test.b"}, []string{"test.a", "test.a"})}}}, want: "duplicate dependency service slot"},
		{name: "duplicate declared slot", bundles: []compiler.Bundle{{ID: "duplicate-declared-service", ServiceProviders: []contracts.ServiceProvider{valid("test.provider", []string{"test.slot", "test.slot"}, nil)}}}, want: "duplicate provided service slot"},
		{name: "duplicate required declaration", bundles: []compiler.Bundle{{ID: "duplicate-required-service", RequiredServices: []string{"test.slot", "test.slot"}, ServiceProviders: []contracts.ServiceProvider{valid("test.provider", []string{"test.slot"}, nil)}}}, want: "duplicate required service slot"},
		{name: "dependency cycle", bundles: []compiler.Bundle{{ID: "service-cycle", ServiceProviders: []contracts.ServiceProvider{valid("test.provider.a", []string{"test.a"}, []string{"test.b"}), valid("test.provider.b", []string{"test.b"}, []string{"test.a"})}}}, want: "dependency cycle"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runner.BuildConfig(append(native.Bundles(), tc.bundles...))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("BuildConfig error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestProviderStartupFailureCleansAlreadyCreatedResources(t *testing.T) {
	var cleanupOrder []string
	never := registryTestAction("test.never_run", func(context.Context, any) (any, error) {
		return nil, errors.New("action should not run")
	})
	bundle := compiler.Bundle{
		ID:        "service-provider-startup-failure-test",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{never}}},
		ServiceProviders: []contracts.ServiceProvider{
			{
				ID: "test.provider.first", Provides: []string{"test.first"},
				New: func(context.Context, contracts.ServiceLookup) (map[string]any, contracts.ServiceCleanupFunc, error) {
					return map[string]any{"test.first": "resource"}, func(context.Context) error {
						cleanupOrder = append(cleanupOrder, "first")
						return nil
					}, nil
				},
			},
			{
				ID: "test.provider.failing", Provides: []string{"test.second"}, Requires: []string{"test.first"},
				New: func(context.Context, contracts.ServiceLookup) (map[string]any, contracts.ServiceCleanupFunc, error) {
					return nil, func(context.Context) error {
						cleanupOrder = append(cleanupOrder, "failing")
						return nil
					}, errors.New("provider startup failed")
				},
			},
		},
	}
	cfg := registryTestConfig(t, bundle)
	compiled, err := runner.Compile(t.Context(), cfg, "test.never_run", "provider-failure.nflow")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	_, err = runner.ExecuteCompiled(t.Context(), cfg, compiled, "test.never_run", "provider-failure.nflow", nil)
	if err == nil || !strings.Contains(err.Error(), "provider startup failed") {
		t.Fatalf("ExecuteCompiled error = %v, want provider startup failure", err)
	}
	if !reflect.DeepEqual(cleanupOrder, []string{"failing", "first"}) {
		t.Fatalf("cleanup order = %v, want reverse initialization order [failing first]", cleanupOrder)
	}
}

func TestProviderCleanupRunsAfterCancellation(t *testing.T) {
	started := make(chan struct{})
	cleaned := make(chan struct{})
	wait := registryTestAction("test.registry_wait", func(ctx context.Context, _ any) (any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	bundle := compiler.Bundle{
		ID:        "service-provider-cancellation-test",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{wait}}},
		ServiceProviders: []contracts.ServiceProvider{{
			ID: "test.provider.cancel", Provides: []string{"test.cancel"},
			New: func(context.Context, contracts.ServiceLookup) (map[string]any, contracts.ServiceCleanupFunc, error) {
				return map[string]any{"test.cancel": true}, func(ctx context.Context) error {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					if _, ok := ctx.Deadline(); !ok {
						return errors.New("cleanup context has no deadline")
					}
					close(cleaned)
					return nil
				}, nil
			},
		}},
	}
	cfg := registryTestConfig(t, bundle)
	compiled, err := runner.Compile(t.Context(), cfg, "test.registry_wait", "provider-cancel.nflow")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, runErr := runner.ExecuteCompiled(ctx, cfg, compiled, "test.registry_wait", "provider-cancel.nflow", nil)
		done <- runErr
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("Flow action did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ExecuteCompiled error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("execution did not finish after cancellation")
	}
	select {
	case <-cleaned:
	default:
		t.Fatal("provider cleanup did not run")
	}
}

func TestBuildConfigHandlesMultipleSlotsFromOneDependency(t *testing.T) {
	provider := func(id string, provides, requires []string) contracts.ServiceProvider {
		return contracts.ServiceProvider{
			ID: id, Provides: provides, Requires: requires,
			New: func(context.Context, contracts.ServiceLookup) (map[string]any, contracts.ServiceCleanupFunc, error) {
				values := make(map[string]any, len(provides))
				for _, slot := range provides {
					values[slot] = slot
				}
				return values, nil, nil
			},
		}
	}
	bundle := compiler.Bundle{
		ID: "multi-slot-dependency-test",
		ServiceProviders: []contracts.ServiceProvider{
			provider("test.provider.base", []string{"test.base_a", "test.base_b"}, nil),
			provider("test.provider.consumer", []string{"test.consumer"}, []string{"test.base_a", "test.base_b"}),
		},
	}
	if _, err := runner.BuildConfig(append(native.Bundles(), bundle)); err != nil {
		t.Fatalf("BuildConfig rejected an acyclic multi-slot dependency: %v", err)
	}
}

func TestRequiredServicesAreUnionedAcrossBundles(t *testing.T) {
	provider := contracts.ServiceProvider{
		ID: "test.provider.shared", Provides: []string{"test.shared"},
		New: func(context.Context, contracts.ServiceLookup) (map[string]any, contracts.ServiceCleanupFunc, error) {
			return map[string]any{"test.shared": true}, nil, nil
		},
	}
	bundles := append(native.Bundles(),
		compiler.Bundle{ID: "consumer-one", RequiredServices: []string{"test.shared"}},
		compiler.Bundle{ID: "consumer-two", RequiredServices: []string{"test.shared"}},
		compiler.Bundle{ID: "shared-provider", ServiceProviders: []contracts.ServiceProvider{provider}},
	)
	if _, err := runner.BuildConfig(bundles); err != nil {
		t.Fatalf("BuildConfig rejected a service required by separate bundles: %v", err)
	}
}

func TestProviderInitializationStopsAndCleansUpOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var cleaned atomic.Bool
	never := registryTestAction("test.cancel_before_action", func(context.Context, any) (any, error) {
		t.Fatal("Flow action ran after provider initialization canceled")
		return nil, nil
	})
	bundle := compiler.Bundle{
		ID:        "provider-init-cancellation-test",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{never}}},
		ServiceProviders: []contracts.ServiceProvider{{
			ID: "test.provider.cancels", Provides: []string{"test.cancelled"},
			New: func(context.Context, contracts.ServiceLookup) (map[string]any, contracts.ServiceCleanupFunc, error) {
				cancel()
				return map[string]any{"test.cancelled": true}, func(context.Context) error {
					cleaned.Store(true)
					return nil
				}, nil
			},
		}},
	}
	cfg := registryTestConfig(t, bundle)
	compiled, err := runner.Compile(t.Context(), cfg, "test.cancel_before_action", "provider-init-cancel.nflow")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	_, err = runner.ExecuteCompiled(ctx, cfg, compiled, "test.cancel_before_action", "provider-init-cancel.nflow", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ExecuteCompiled error = %v, want context.Canceled", err)
	}
	if !cleaned.Load() {
		t.Fatal("provider cleanup did not run after initialization cancellation")
	}
}

func TestProviderCleanupErrorIsVisibleDuringPanicUnwind(t *testing.T) {
	cleanupErr := errors.New("provider cleanup failed")
	panicAction := registryTestAction("test.panic_with_provider", func(context.Context, any) (any, error) {
		panic("original provider consumer panic")
	})
	bundle := compiler.Bundle{
		ID:        "provider-cleanup-panic-test",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{panicAction}}},
		ServiceProviders: []contracts.ServiceProvider{{
			ID: "test.provider.panic_cleanup", Provides: []string{"test.panic_resource"},
			New: func(context.Context, contracts.ServiceLookup) (map[string]any, contracts.ServiceCleanupFunc, error) {
				return map[string]any{"test.panic_resource": true}, func(context.Context) error { return cleanupErr }, nil
			},
		}},
	}
	cfg := registryTestConfig(t, bundle)
	compiled, err := runner.Compile(t.Context(), cfg, "test.panic_with_provider", "provider-cleanup-panic.nflow")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	_, err = runner.ExecuteCompiled(t.Context(), cfg, compiled, "test.panic_with_provider", "provider-cleanup-panic.nflow", nil)
	if err == nil {
		t.Fatal("ExecuteCompiled error = nil, want action panic and provider cleanup error")
	}
	if !errors.Is(err, cleanupErr) {
		t.Fatalf("ExecuteCompiled error = %v, want errors.Is provider cleanup error", err)
	}
	if !strings.Contains(err.Error(), "original provider consumer panic") {
		t.Fatalf("ExecuteCompiled error = %v, want original action panic", err)
	}
}
