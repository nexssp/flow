package runner

import (
	"context"
	"errors"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/contracts"
	flowpool "github.com/nexssp/flow/extensions/pool"
)

// NewGeneratedPoolAction builds a declared Flow pool at execution time from
// the runtime resolver's action registry.
func NewGeneratedPoolAction(
	position GeneratedPosition,
	name, strategy, keyPath string,
	memberNames []string,
) action.AnyAction {
	return action.New("pool."+name, func(ctx context.Context, input any) (any, error) {
		baseResolver := contracts.ActionResolverFromContext(ctx)
		resolver, ok := baseResolver.(compiler.CapabilityResolver)
		if !ok || resolver == nil {
			return nil, newGeneratedActionError(position, errors.New("generated pool has no execution resolver"))
		}
		declaration := flowpool.Declaration{
			Name:     name,
			Strategy: strategy,
			Options:  make(map[string]string),
		}
		if keyPath != "" {
			declaration.Options["key"] = keyPath
		}
		for _, member := range memberNames {
			declaration.Members = append(declaration.Members, compiler.CapabilityRef{Raw: member, Canonical: member})
		}
		target, err := flowpool.BuildAction(declaration, resolver)
		if err != nil {
			return nil, newGeneratedActionError(position, err)
		}
		return action.InvokeAny(ctx, target, input)
	}).Build()
}
