package runner

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/secret"
)

type executionResolver struct {
	base  compiler.CapabilityResolver
	hooks []action.AnyHook

	mu sync.RWMutex

	mountedActions   map[string]action.AnyAction
	mountedStreams   map[string]action.AnyStreamAction
	mountedOperators map[string]action.NamedOperator
	owners           map[string]executionOwner
	mounts           map[string]string
	contracts        map[string]compiler.CapabilityContract
	secretScrubber   *secret.Scrubber

	actionsSnapshot   []action.AnyAction
	streamsSnapshot   []action.AnyStreamAction
	operatorsSnapshot []action.NamedOperator
}

type executionOwner struct {
	kind      string
	library   string
	localOnly bool
}

const baseResolverOwner = "base resolver"

func (r *executionResolver) baseOwner(name string) (executionOwner, bool) {
	if _, ok := r.base.Action(name); ok {
		return executionOwner{kind: "action", library: baseResolverOwner}, true
	}
	if _, ok := r.base.Stream(name); ok {
		return executionOwner{kind: "source", library: baseResolverOwner}, true
	}
	if _, ok := r.base.Operator(name); ok {
		return executionOwner{kind: "operator", library: baseResolverOwner}, true
	}
	return executionOwner{}, false
}

func newExecutionResolver(base compiler.CapabilityResolver, hooks []action.AnyHook) (compiler.CapabilityResolver, error) {
	return newExecutionResolverWithScrubber(base, hooks, nil)
}

func newExecutionResolverWithScrubber(base compiler.CapabilityResolver, hooks []action.AnyHook, scrubber *secret.Scrubber) (compiler.CapabilityResolver, error) {
	if base == nil {
		return nil, errors.New("executionResolver: base resolver is nil")
	}
	safeHooks := append([]action.AnyHook(nil), hooks...)
	safeHooks = append(safeHooks, executionStartHook())
	// Materializers mount declarations into the resolver, so each execution
	// needs an overlay even when no hooks are configured.
	r := &executionResolver{
		base:             base,
		hooks:            safeHooks,
		mountedActions:   make(map[string]action.AnyAction),
		mountedStreams:   make(map[string]action.AnyStreamAction),
		mountedOperators: make(map[string]action.NamedOperator),
		owners:           make(map[string]executionOwner),
		mounts:           make(map[string]string),
		contracts:        make(map[string]compiler.CapabilityContract),
		secretScrubber:   scrubber,
	}
	// Base capability collisions are checked by name during each mount. Avoid
	// enumerating and describing the entire base resolver for every compilation.
	return r, nil
}

func (r *executionResolver) Contract(name string) (compiler.CapabilityContract, bool) {
	r.mu.Lock()
	if contract, ok := r.contracts[name]; ok {
		r.mu.Unlock()
		return contract, true
	}
	act, actionFound := r.actionLocked(name)
	base := r.base
	r.mu.Unlock()
	if provider, ok := base.(compiler.ContractProvider); ok {
		if contract, found := provider.Contract(name); found {
			return contract, true
		}
	}
	if actionFound {
		return compiler.ActionContract(name, act), true
	}
	return compiler.CapabilityContract{}, false
}

func (r *executionResolver) RegisterContract(name string, contract compiler.CapabilityContract) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.actionLocked(name); !ok {
		return fmt.Errorf("executionResolver: cannot register a contract for unknown action %q", name)
	}
	contract.Name = name
	if previous, exists := r.contracts[name]; exists {
		if !reflect.DeepEqual(previous, contract) {
			return fmt.Errorf("executionResolver: action %q already has a conflicting contract", name)
		}
		return nil
	}
	r.contracts[name] = contract
	if secret.TypeContains(contract.Input.Type) || secret.TypeContains(contract.Output.Type) {
		if mounted, exists := r.mountedActions[name]; exists {
			r.mountedActions[name] = mounted.CloneWithHooks(secretCaptureHook(r.secretScrubber, contract.Input.Type, contract.Output.Type))
			r.actionsSnapshot = nil
		}
	}
	return nil
}

var (
	_ compiler.ContractProvider  = (*executionResolver)(nil)
	_ compiler.ContractRegistrar = (*executionResolver)(nil)
)

func executionStartHook() action.AnyHook {
	return action.AnyHook{
		Before: func(ctx context.Context, _ any, _ *action.Meta) (context.Context, error) {
			return action.RecordExecutionStart(ctx), nil
		},
		// Kernel allocates execution state per invocation when an OnSuccess hook
		// exists. Keep this hook even though it has no work: fan-out children can
		// otherwise inherit and concurrently mutate their parent's state.
		OnSuccess: func(context.Context, any, any, *action.Meta) {},
	}
}

// secretCaptureHook is installed only on actions whose declared request or
// response contract contains Secret fields. It captures those schema paths for
// one final output scrub and never inspects ordinary payloads.
func secretCaptureHook(scrubber *secret.Scrubber, requestType, responseType reflect.Type) action.AnyHook {
	capture := func(ctx context.Context, value any, target reflect.Type) {
		active := activeSecretScrubber(ctx, scrubber)
		if active == nil || !secret.TypeContains(target) {
			return
		}
		active.Capture(value, target)
	}
	return action.AnyHook{
		Before: func(ctx context.Context, request any, _ *action.Meta) (context.Context, error) {
			capture(ctx, request, requestType)
			return ctx, nil
		},
		OnSuccess: func(ctx context.Context, _, response any, _ *action.Meta) {
			capture(ctx, response, responseType)
		},
		OnCacheHit: func(ctx context.Context, _, response any, _ *action.Meta) {
			capture(ctx, response, responseType)
		},
	}
}

func (r *executionResolver) Action(name string) (action.AnyAction, bool) {
	r.mu.RLock()
	if act, ok := r.mountedActions[name]; ok {
		r.mu.RUnlock()
		return act, true
	}
	r.mu.RUnlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.actionLocked(name)
}

func (r *executionResolver) actionLocked(name string) (action.AnyAction, bool) {
	if act, ok := r.mountedActions[name]; ok {
		return act, true
	}
	base, ok := r.base.Action(name)
	if !ok {
		return nil, false
	}
	clone := base.CloneWithHooks(r.hooks...)
	contract, hasContract := r.contracts[name]
	if !hasContract {
		if provider, ok := r.base.(compiler.ContractProvider); ok {
			contract, hasContract = provider.Contract(name)
		}
	}
	if hasContract && (secret.TypeContains(contract.Input.Type) || secret.TypeContains(contract.Output.Type)) {
		clone = clone.CloneWithHooks(secretCaptureHook(r.secretScrubber, contract.Input.Type, contract.Output.Type))
	}
	r.mountedActions[name] = clone
	r.actionsSnapshot = nil
	return clone, true
}

func (r *executionResolver) Actions() []action.AnyAction {
	return cachedResolverSnapshot(&r.mu, &r.actionsSnapshot, func() []action.AnyAction {
		var baseNames []string
		if lister, ok := r.base.(interface{ Actions() []action.AnyAction }); ok {
			actions := lister.Actions()
			baseNames = make([]string, len(actions))
			for i := range actions {
				baseNames[i] = actions[i].Describe().Name
			}
		}
		return buildSnapshot(baseNames, r.mountedActions, r.actionLocked)
	})
}

func (r *executionResolver) Stream(name string) (action.AnyStreamAction, bool) {
	r.mu.RLock()
	if stream, ok := r.mountedStreams[name]; ok {
		r.mu.RUnlock()
		return stream, true
	}
	r.mu.RUnlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.streamLocked(name)
}

func (r *executionResolver) streamLocked(name string) (action.AnyStreamAction, bool) {
	if s, ok := r.mountedStreams[name]; ok {
		return s, true
	}
	base, ok := r.base.Stream(name)
	if !ok {
		return nil, false
	}
	clone := base.CloneWithHooks(r.hooks...)
	r.mountedStreams[name] = clone
	r.streamsSnapshot = nil
	return clone, true
}

func (r *executionResolver) Streams() []action.AnyStreamAction {
	return cachedResolverSnapshot(&r.mu, &r.streamsSnapshot, func() []action.AnyStreamAction {
		var baseNames []string
		if lister, ok := r.base.(interface {
			Streams() []action.AnyStreamAction
		}); ok {
			streams := lister.Streams()
			baseNames = make([]string, len(streams))
			for i := range streams {
				baseNames[i] = streams[i].Describe().Name
			}
		}
		return buildSnapshot(baseNames, r.mountedStreams, r.streamLocked)
	})
}

func (r *executionResolver) Operator(name string) (action.NamedOperator, bool) {
	r.mu.RLock()
	if operator, ok := r.mountedOperators[name]; ok {
		r.mu.RUnlock()
		return operator, true
	}
	r.mu.RUnlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.operatorLocked(name)
}

func (r *executionResolver) operatorLocked(name string) (action.NamedOperator, bool) {
	if op, ok := r.mountedOperators[name]; ok {
		return op, true
	}
	base, ok := r.base.Operator(name)
	if !ok {
		return action.NamedOperator{}, false
	}
	clone := base.Clone()
	r.mountedOperators[name] = clone
	r.operatorsSnapshot = nil
	return clone, true
}

func (r *executionResolver) Operators() []action.NamedOperator {
	return cachedResolverSnapshot(&r.mu, &r.operatorsSnapshot, func() []action.NamedOperator {
		var baseNames []string
		if lister, ok := r.base.(interface{ Operators() []action.NamedOperator }); ok {
			ops := lister.Operators()
			baseNames = make([]string, len(ops))
			for i := range ops {
				baseNames[i] = ops[i].Name
			}
		}
		return buildSnapshot(baseNames, r.mountedOperators, r.operatorLocked)
	})
}

func cachedResolverSnapshot[T any](mu *sync.RWMutex, snapshot *[]T, build func() []T) []T {
	mu.RLock()
	if *snapshot != nil {
		value := *snapshot
		mu.RUnlock()
		return value
	}
	mu.RUnlock()
	mu.Lock()
	defer mu.Unlock()
	if *snapshot != nil {
		return *snapshot
	}
	*snapshot = build()
	return *snapshot
}

func buildSnapshot[T any](baseNames []string, mounted map[string]T, getLocked func(string) (T, bool)) []T {
	names := append([]string(nil), baseNames...)
	for name := range mounted {
		names = append(names, name)
	}

	seen := make(map[string]bool, len(names))
	out := make([]T, 0, len(names))
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if item, ok := getLocked(name); ok {
			out = append(out, item)
		}
	}
	return out
}

func (r *executionResolver) Mount(lib action.Library) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.mountLocked(lib, "", r.hooks); err != nil {
		return err
	}
	r.invalidateAllSnapshotsLocked()
	return nil
}

func (r *executionResolver) MountWithAlias(lib action.Library, alias string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.mountLocked(lib, alias, r.hooks); err != nil {
		return err
	}
	r.invalidateAllSnapshotsLocked()
	return nil
}

// MountLocalActionAlias installs an action alias only in this resolver. The
// aliased action already carries this resolver's hooks, so do not append them
// again. A local alias may shadow a base action in this source-module scope,
// but it cannot replace another mounted declaration or a base source/operator.
func (r *executionResolver) MountLocalActionAlias(act action.AnyAction) error {
	if act == nil {
		return errors.New("executionResolver: local action alias has no name")
	}
	meta := act.Describe()
	if meta == nil || meta.Name == "" {
		return errors.New("executionResolver: local action alias has no name")
	}
	name := meta.Name

	r.mu.Lock()
	defer r.mu.Unlock()
	if previous, exists := r.owners[name]; exists {
		return fmt.Errorf("canonical collision: local action alias %q conflicts with kind %s owner %q", name, previous.kind, previous.library)
	}
	if previous, exists := r.baseOwner(name); exists && previous.kind != "action" {
		return fmt.Errorf("canonical collision: local action alias %q conflicts with kind %s owner %q", name, previous.kind, previous.library)
	}

	r.mountedActions[name] = act.CloneWithHooks()
	r.owners[name] = executionOwner{
		kind:      "action",
		library:   fmt.Sprintf("local action alias %q", name),
		localOnly: true,
	}
	r.actionsSnapshot = nil
	return nil
}

func (r *executionResolver) mountLocked(lib action.Library, alias string, hooks []action.AnyHook) error {
	stage, err := compiler.NewDynamicResolver()
	if err != nil {
		return err
	}
	if alias == "" {
		err = stage.Mount(lib)
	} else {
		err = stage.MountWithAlias(lib, alias)
	}
	if err != nil {
		return err
	}
	mountKey := lib.Name
	owner := lib.Name
	if alias != "" {
		mountKey += "\x00" + alias
		owner = fmt.Sprintf("%s as %s", lib.Name, alias)
	}
	if previous, exists := r.mounts[mountKey]; exists {
		return fmt.Errorf("duplicate mount of library %q with qualifier %q (previous owner %q)", lib.Name, alias, previous)
	}

	pending := make(map[string]executionOwner)
	check := func(name, kind string) error {
		previous, exists := r.owners[name]
		if !exists {
			previous, exists = r.baseOwner(name)
		}
		if exists {
			return fmt.Errorf("canonical collision: name %q kind %s owner %q conflicts with kind %s owner %q",
				name, kind, owner, previous.kind, previous.library)
		}
		if previous, exists := pending[name]; exists {
			return fmt.Errorf("canonical collision: name %q kind %s owner %q conflicts with kind %s owner %q in the same library mount",
				name, kind, owner, previous.kind, previous.library)
		}
		pending[name] = executionOwner{kind: kind, library: owner}
		return nil
	}
	for _, act := range stage.Actions() {
		name := act.Describe().Name
		if err := check(name, "action"); err != nil {
			return err
		}
	}
	for _, src := range stage.Streams() {
		name := src.Describe().Name
		if err := check(name, "source"); err != nil {
			return err
		}
	}
	for _, op := range stage.Operators() {
		if err := check(op.Name, "operator"); err != nil {
			return err
		}
	}

	for _, act := range stage.Actions() {
		name := act.Describe().Name
		r.mountedActions[name] = act.CloneWithHooks(hooks...)
		r.owners[name] = pending[name]
	}
	for _, src := range stage.Streams() {
		name := src.Describe().Name
		r.mountedStreams[name] = src.CloneWithHooks(hooks...)
		r.owners[name] = pending[name]
	}
	for _, op := range stage.Operators() {
		r.mountedOperators[op.Name] = op.Clone()
		r.owners[op.Name] = pending[op.Name]
	}
	r.mounts[mountKey] = owner
	return nil
}

func (r *executionResolver) invalidateAllSnapshotsLocked() {
	r.actionsSnapshot = nil
	r.streamsSnapshot = nil
	r.operatorsSnapshot = nil
}

var _ compiler.CapabilityResolver = (*executionResolver)(nil)
