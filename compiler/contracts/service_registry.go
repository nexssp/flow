package contracts

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"sync"

	"github.com/nexssp/kernel/xctx"
	"github.com/nexssp/kernel/xerr"
)

// ServiceCleanupFunc releases resources initialized by a service provider.
// The runner invokes it with a fresh bounded context during RunScope cleanup.
type ServiceCleanupFunc func(context.Context) error

// ServiceProvider declares runtime services and their dependencies. New is
// called once per Flow invocation, in dependency order, with the invocation
// context and the registry containing already-created services.
//
// SlotTypes optionally declares the Go type held by each provided slot, usually
// an interface such as reflect.TypeFor[MyStore](). A bundle that requires a
// slot with Bundle.RequiredServiceTypes needs the provider to declare it, and
// BuildConfig rejects incompatible providers before anything runs. Declared
// types are also enforced when the provider returns its values.
type ServiceProvider struct {
	ID        string
	Provides  []string
	Requires  []string
	SlotTypes map[string]reflect.Type
	New       func(context.Context, ServiceLookup) (map[string]any, ServiceCleanupFunc, error)
}

var serviceNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)

// ValidServiceName reports whether name is a stable, domain-neutral service
// slot or provider identifier. Names are lowercase ASCII segments separated
// by dots, underscores, or hyphens.
func ValidServiceName(name string) bool {
	return name == strings.TrimSpace(name) && serviceNamePattern.MatchString(name)
}

// ServiceLookup reads values created for one invocation. Implementations are
// safe for concurrent readers after construction. Consumers own typed conversion.
type ServiceLookup interface {
	Get(name string) (any, bool)
}

// ServiceRegistry contains values created for one invocation. Registration is
// runner-owned; consumers should use the read-only ServiceLookup from context.
type ServiceRegistry struct {
	mu       sync.RWMutex
	services map[string]any
}

// NewServiceRegistry creates an empty invocation-local registry.
func NewServiceRegistry() *ServiceRegistry {
	return &ServiceRegistry{services: make(map[string]any)}
}

// Get retrieves a service by its stable slot name.
func (r *ServiceRegistry) Get(name string) (any, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	value, ok := r.services[name]
	return value, ok
}

type serviceRegistryView struct {
	registry *ServiceRegistry
}

func (view serviceRegistryView) Get(name string) (any, bool) {
	return view.registry.Get(name)
}

// Register adds a service value. It rejects invalid names, nil values, and
// attempts to replace an existing slot.
func (r *ServiceRegistry) Register(name string, value any) error {
	if r == nil {
		return errors.New("contracts: cannot register service in a nil registry")
	}
	if !ValidServiceName(name) {
		return fmt.Errorf("contracts: invalid service slot name %q", name)
	}
	if isNilServiceValue(value) {
		return xerr.Internal(fmt.Sprintf("contracts: service slot %q has a nil value", name))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.services == nil {
		r.services = make(map[string]any)
	}
	if _, exists := r.services[name]; exists {
		return fmt.Errorf("contracts: service slot %q is already registered", name)
	}
	r.services[name] = value
	return nil
}

func isNilServiceValue(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice, reflect.UnsafePointer:
		return v.IsNil()
	case reflect.Invalid, reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128, reflect.Array, reflect.String, reflect.Struct:
		return false
	}
	return false
}

var serviceRegistryKey = xctx.NewKey[ServiceLookup]("flow.contracts.service_registry")

// WithServiceRegistry binds an invocation registry to ctx.
func WithServiceRegistry(ctx context.Context, registry *ServiceRegistry) context.Context {
	if ctx == nil || registry == nil {
		return ctx
	}
	return serviceRegistryKey.With(ctx, serviceRegistryView{registry: registry})
}

// ServiceRegistryFromContext returns a read-only view of the invocation
// registry bound to ctx.
func ServiceRegistryFromContext(ctx context.Context) (ServiceLookup, bool) {
	if ctx == nil {
		return nil, false
	}
	return serviceRegistryKey.From(ctx)
}

// LookupService returns the service in slot name as T. Missing registries,
// slots, nil values, and type mismatches are internal runtime wiring errors.
func LookupService[T any](lookup ServiceLookup, name string) (T, error) {
	var zero T
	if isNilServiceValue(lookup) {
		return zero, xerr.Internal(fmt.Sprintf("contracts: service slot %q requested without an active service registry", name))
	}
	value, ok := lookup.Get(name)
	if !ok {
		return zero, xerr.Internal(fmt.Sprintf("contracts: service slot %q is not registered", name))
	}
	if isNilServiceValue(value) {
		return zero, xerr.Internal(fmt.Sprintf("contracts: service slot %q has a nil value", name))
	}
	typed, ok := value.(T)
	if !ok {
		return zero, xerr.Internal(fmt.Sprintf("contracts: service slot %q holds %T, which is not %s", name, value, reflect.TypeFor[T]()))
	}
	return typed, nil
}

// GetService returns the service in slot name from the registry bound to ctx.
func GetService[T any](ctx context.Context, name string) (T, error) {
	lookup, _ := ServiceRegistryFromContext(ctx)
	return LookupService[T](lookup, name)
}
