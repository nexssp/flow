package nodes_log

import (
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler/secret"
)

func TestLog_ScrubsCapturedSecretsFromMessageAndAttributes(t *testing.T) {
	const capturedText = "log-message-canary"
	scrubber := secret.NewScrubber()
	scrubber.Capture(secret.New(capturedText), nil)
	ctx := secret.WithScrubber(t.Context(), scrubber)
	input := map[string]any{
		"message": "upstream returned " + capturedText,
		"detail": map[string]any{
			"note":  "nested text " + capturedText,
			"items": []any{"slice text " + capturedText, 42},
		},
	}

	var output any
	logged := captureLogs(t, func() {
		var err error
		output, err = action.InvokeAny(ctx, LogInfo, input)
		ktest.RequireNoError(t, err)
	})

	ktest.RequireStringNotContains(t, logged, capturedText)
	ktest.RequireStringContains(t, logged, secret.Redacted)
	result, ok := output.(map[string]any)
	ktest.RequireCondition(t, ok, "output type = %T, want map[string]any", output)
	ktest.RequireEqual(t, result, input)
}
