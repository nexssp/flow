package runner_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/contracts"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

// slotReader is the narrow contract a consumer needs; slotStore is the wider
// contract a provider offers, mirroring a small port versus a full repository.
type slotReader interface{ Read() string }

type slotStore interface {
	slotReader
	Write(string)
}

type memSlotStore struct{ value string }

func (s *memSlotStore) Read() string   { return s.value }
func (s *memSlotStore) Write(v string) { s.value = v }

type writeOnlyStore struct{}

func (writeOnlyStore) Write(string) {}

type singleServiceLookup struct {
	slot  string
	value any
}

func (lookup singleServiceLookup) Get(name string) (any, bool) {
	if name != lookup.slot {
		return nil, false
	}
	return lookup.value, true
}

func typedSlotProvider(slot string, declared reflect.Type, value any) contracts.ServiceProvider {
	provider := contracts.ServiceProvider{
		ID: "test.provider.typed", Provides: []string{slot},
		New: func(context.Context, contracts.ServiceLookup) (map[string]any, contracts.ServiceCleanupFunc, error) {
			return map[string]any{slot: value}, nil, nil
		},
	}
	if declared != nil {
		provider.SlotTypes = map[string]reflect.Type{slot: declared}
	}
	return provider
}

func typedSlotConsumer(id, slot string, want reflect.Type) compiler.Bundle {
	return compiler.Bundle{ID: id, RequiredServiceTypes: map[string]reflect.Type{slot: want}}
}

func buildSlotConfig(bundles ...compiler.Bundle) (runner.Config, error) {
	return runner.BuildConfig(append(native.Bundles(), bundles...))
}

func TestTypedServiceSlotsAcceptCompatibleProviderAndResolve(t *testing.T) {
	read := registryTestAction("test.typed_read", func(ctx context.Context, _ any) (any, error) {
		store, err := contracts.GetService[slotReader](ctx, "test.store")
		if err != nil {
			return nil, err
		}
		return store.Read(), nil
	})
	provider := compiler.Bundle{
		ID:        "typed-slot-provider",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{read}}},
		ServiceProviders: []contracts.ServiceProvider{
			// Wide interface declared; the consumer needs only the narrow one.
			typedSlotProvider("test.store", reflect.TypeFor[slotStore](), slotStore(&memSlotStore{value: "from-slot"})),
		},
	}
	consumer := typedSlotConsumer("typed-slot-consumer", "test.store", reflect.TypeFor[slotReader]())
	cfg, err := buildSlotConfig(provider, consumer)
	ktest.RequireNoError(t, err)
	compiled, err := runner.Compile(t.Context(), cfg, "test.typed_read", "typed.nflow")
	ktest.RequireNoError(t, err)
	result, err := runner.ExecuteCompiled(t.Context(), cfg, compiled, "test.typed_read", "typed.nflow", nil)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, result.Output, "from-slot")
}

func TestTypedServiceSlotsRejectUnsafeCompositions(t *testing.T) {
	store := &memSlotStore{}
	tests := []struct {
		name    string
		bundles []compiler.Bundle
		want    string
		kind    xerr.Kind
	}{
		{
			name: "incompatible declared type",
			bundles: []compiler.Bundle{
				{ID: "p", ServiceProviders: []contracts.ServiceProvider{typedSlotProvider("test.store", reflect.TypeFor[writeOnlyStore](), writeOnlyStore{})}},
				typedSlotConsumer("c", "test.store", reflect.TypeFor[slotReader]()),
			},
			want: `bundle "c" requires service slot "test.store"`,
			kind: xerr.KindValidation,
		},
		{
			name: "provider omits its type declaration",
			bundles: []compiler.Bundle{
				{ID: "p", ServiceProviders: []contracts.ServiceProvider{typedSlotProvider("test.store", nil, store)}},
				typedSlotConsumer("c", "test.store", reflect.TypeFor[slotReader]()),
			},
			want: "does not declare the slot's Go type",
			kind: xerr.KindValidation,
		},
		{
			name:    "no provider",
			bundles: []compiler.Bundle{typedSlotConsumer("c", "test.store", reflect.TypeFor[slotReader]())},
			want:    `required service slot "test.store" has no provider`,
			kind:    xerr.KindValidation,
		},
		{
			name: "type declared for a slot the provider does not provide",
			bundles: []compiler.Bundle{{ID: "p", ServiceProviders: []contracts.ServiceProvider{{
				ID: "test.provider.typed", Provides: []string{"test.store"},
				SlotTypes: map[string]reflect.Type{"test.other": reflect.TypeFor[slotReader]()},
				New: func(context.Context, contracts.ServiceLookup) (map[string]any, contracts.ServiceCleanupFunc, error) {
					return map[string]any{"test.store": store}, nil, nil
				},
			}}}},
			want: "does not provide",
			kind: xerr.KindValidation,
		},
		{
			name: "nil required type",
			bundles: []compiler.Bundle{
				{ID: "p", ServiceProviders: []contracts.ServiceProvider{typedSlotProvider("test.store", reflect.TypeFor[slotStore](), store)}},
				typedSlotConsumer("c", "test.store", nil),
			},
			want: "nil Go type",
			kind: xerr.KindValidation,
		},
		{
			name: "second consumer is the unsatisfied one",
			bundles: []compiler.Bundle{
				{ID: "p", ServiceProviders: []contracts.ServiceProvider{typedSlotProvider("test.store", reflect.TypeFor[slotReader](), store)}},
				typedSlotConsumer("ok-consumer", "test.store", reflect.TypeFor[slotReader]()),
				typedSlotConsumer("needs-write", "test.store", reflect.TypeFor[slotStore]()),
			},
			want: `bundle "needs-write"`,
			kind: xerr.KindValidation,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := buildSlotConfig(tt.bundles...)
			ktest.RequireErrorContains(t, err, tt.want)
			ktest.RequireErrorKind(t, err, tt.kind)
		})
	}
}

func TestTypedServiceSlotInBothRequirementListsIsDeduplicated(t *testing.T) {
	provider := compiler.Bundle{
		ID: "typed-slot-provider",
		ServiceProviders: []contracts.ServiceProvider{
			typedSlotProvider("test.store", reflect.TypeFor[slotStore](), &memSlotStore{}),
		},
	}
	consumer := typedSlotConsumer("typed-slot-consumer", "test.store", reflect.TypeFor[slotReader]())
	consumer.RequiredServices = []string{"test.store"}

	_, err := buildSlotConfig(provider, consumer)
	ktest.RequireNoError(t, err)
}

func TestTypedServiceSlotsEnforceDeclaredTypeAtRuntime(t *testing.T) {
	probe := registryTestAction("test.typed_probe", func(context.Context, any) (any, error) { return true, nil })
	// The provider declares slotStore but returns a value that lacks Write.
	bundle := compiler.Bundle{
		ID:        "lying-provider",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{probe}}},
		ServiceProviders: []contracts.ServiceProvider{
			typedSlotProvider("test.store", reflect.TypeFor[slotStore](), struct{ slotReader }{}),
		},
		RequiredServices: []string{"test.store"},
	}
	cfg := registryTestConfig(t, bundle)
	compiled, err := runner.Compile(t.Context(), cfg, "test.typed_probe", "lying.nflow")
	ktest.RequireNoError(t, err)
	_, err = runner.ExecuteCompiled(t.Context(), cfg, compiled, "test.typed_probe", "lying.nflow", nil)
	ktest.RequireErrorContains(t, err, "does not satisfy its declared type")
	ktest.RequireErrorKind(t, err, xerr.KindInternal)
	public := xerr.From(err).Public("")
	ktest.RequireEqual(t, public.Message, "internal server error")
}

func TestTypedServiceSlotsRejectTypedNilProviderValue(t *testing.T) {
	var store *memSlotStore
	actionRan := false
	probe := registryTestAction("test.typed_nil_probe", func(context.Context, any) (any, error) {
		actionRan = true
		return true, nil
	})
	bundle := compiler.Bundle{
		ID:        "typed-nil-provider",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{probe}}},
		ServiceProviders: []contracts.ServiceProvider{
			typedSlotProvider("test.store", reflect.TypeFor[*memSlotStore](), store),
		},
		RequiredServices: []string{"test.store"},
	}
	cfg := registryTestConfig(t, bundle)
	compiled, err := runner.Compile(t.Context(), cfg, "test.typed_nil_probe", "typed-nil.nflow")
	ktest.RequireNoError(t, err)
	_, err = runner.ExecuteCompiled(t.Context(), cfg, compiled, "test.typed_nil_probe", "typed-nil.nflow", nil)
	ktest.RequireErrorContains(t, err, "has a nil value")
	ktest.RequireErrorKind(t, err, xerr.KindInternal)
	ktest.RequireCondition(t, !actionRan, "Flow action ran after a typed-nil provider value")
}

func TestServiceRegistryRejectsTypedNilAsInternal(t *testing.T) {
	var store *memSlotStore
	err := contracts.NewServiceRegistry().Register("test.store", store)
	ktest.RequireErrorContains(t, err, "has a nil value")
	ktest.RequireErrorKind(t, err, xerr.KindInternal)
}

func TestLookupServiceReportsDistinctInternalErrors(t *testing.T) {
	registry := contracts.NewServiceRegistry()
	ktest.RequireNoError(t, registry.Register("test.store", &memSlotStore{}))
	ctx := contracts.WithServiceRegistry(context.Background(), registry)

	_, err := contracts.GetService[slotStore](ctx, "test.store")
	ktest.RequireNoError(t, err)

	_, err = contracts.GetService[slotReader](context.Background(), "test.store")
	ktest.RequireErrorContains(t, err, "without an active service registry")
	ktest.RequireErrorKind(t, err, xerr.KindInternal)

	_, err = contracts.GetService[slotReader](ctx, "test.missing")
	ktest.RequireErrorContains(t, err, "not registered")
	ktest.RequireErrorKind(t, err, xerr.KindInternal)

	_, err = contracts.GetService[writeOnlyStore](ctx, "test.store")
	ktest.RequireErrorContains(t, err, "which is not")
	ktest.RequireErrorKind(t, err, xerr.KindInternal)
	ktest.RequireEqual(t, xerr.From(err).Public("").Message, "internal server error")
}

func TestLookupServiceRejectsTypedNilLookupAndValue(t *testing.T) {
	var nilLookup *singleServiceLookup
	_, err := contracts.LookupService[slotReader](nilLookup, "test.store")
	ktest.RequireErrorContains(t, err, "without an active service registry")
	ktest.RequireErrorKind(t, err, xerr.KindInternal)

	var nilStore *memSlotStore
	lookup := singleServiceLookup{slot: "test.store", value: nilStore}
	_, err = contracts.LookupService[slotReader](lookup, "test.store")
	ktest.RequireErrorContains(t, err, "has a nil value")
	ktest.RequireErrorKind(t, err, xerr.KindInternal)
}
