package secret

import (
	"context"

	"github.com/nexssp/kernel/xctx"
)

var scrubberContextKey = xctx.NewKey[*Scrubber]("flow.secret.scrubber")

// WithScrubber attaches an execution-scoped scrubber to ctx for sinks that
// need to redact captured secrets before emitting user-controlled text.
func WithScrubber(ctx context.Context, scrubber *Scrubber) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if scrubber == nil {
		return ctx
	}
	return scrubberContextKey.With(ctx, scrubber)
}

// ScrubberFromContext returns the execution-scoped scrubber, if present.
func ScrubberFromContext(ctx context.Context) *Scrubber {
	if ctx == nil {
		return nil
	}
	scrubber, _ := scrubberContextKey.From(ctx)
	return scrubber
}

// SanitizeText removes captured secret values from text before it is emitted.
func SanitizeText(ctx context.Context, text string) string {
	scrubber := ScrubberFromContext(ctx)
	if scrubber == nil {
		return text
	}
	sanitized, ok := scrubber.Sanitize(text).(string)
	if !ok {
		return Redacted
	}
	return sanitized
}
