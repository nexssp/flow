package nodes_dispatch

import (
	"context"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler/contracts"
)

type DispatchReq struct {
	Members []string `json:"members"`
	Payload any      `json:"payload"`
}

var Dispatch = action.New("dispatch.run", func(ctx context.Context, req DispatchReq) (any, error) {
	resolver := contracts.ActionResolverFromContext(ctx)
	if resolver == nil {
		return nil, xerr.Internal("dispatch: no action resolver in context")
	}
	if len(req.Members) == 0 {
		return nil, xerr.NotFound("dispatch: no member succeeded")
	}

	var lastErr error
	for _, name := range req.Members {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		target, ok := resolver.Action(name)
		if !ok {
			lastErr = xerr.NotFound("dispatch: member not registered: " + name)
			continue
		}
		output, err := action.InvokeAny(ctx, target, req.Payload)
		if err == nil {
			return output, nil
		}
		lastErr = err
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, xerr.NotFound("dispatch: no member succeeded")
}).Description("Tries each explicitly listed action in order until one succeeds").
	Tag("dispatch", "routing").
	Build()
