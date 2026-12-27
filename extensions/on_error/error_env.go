package on_error

import (
	"context"

	"github.com/nexssp/flow/extensions/match"
	onerruntime "github.com/nexssp/flow/extensions/on_error/runtime"
)

func terminalRecoveryError(ctx context.Context, err error) error {
	return onerruntime.TerminalRecoveryError(ctx, err)
}

func recoveryEnvironment(ctx context.Context, input any, err error) map[string]any {
	return match.WithSymbolEnvironment(ctx, recoveryActionEnvironment(input, err))
}

func recoveryActionEnvironment(input any, err error) map[string]any {
	return onerruntime.RecoveryActionEnvironment(input, err)
}

func pipelineErrorEnvironment(ctx context.Context, input any, err error) map[string]any {
	return onerruntime.PipelineErrorEnvironment(ctx, input, err)
}
