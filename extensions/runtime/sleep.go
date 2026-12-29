package runtime

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

const maxSleepMilliseconds = int64(math.MaxInt64) / int64(time.Millisecond)

// Sleep pauses execution for the specified milliseconds.
// It respects context cancellation, so if a pipeline times out or
// is canceled, the sleep aborts immediately instead of holding the goroutine.
var Sleep = action.New("runtime.sleep", func(ctx context.Context, in any) (any, error) {
	ms, err := sleepMilliseconds(in)
	if err != nil {
		return nil, err
	}
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	return in, nil
}).Description("Pause execution for duration_ms (default 1000ms) and return input").
	Tag("base", "simulate").
	Build()

func sleepMilliseconds(in any) (int64, error) {
	fields, ok := in.(map[string]any)
	if !ok {
		return 1000, nil
	}
	value, exists := fields["duration_ms"]
	if !exists || value == nil {
		return 1000, nil
	}
	const name = "runtime.sleep: duration_ms"
	var ms int64
	switch typed := value.(type) {
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed > float64(maxSleepMilliseconds) || typed < 0 {
			return 0, xerr.Validation(fmt.Sprintf("%s must be between 0 and %d (got %v)", name, maxSleepMilliseconds, typed))
		}
		ms = int64(typed)
	case int:
		ms = int64(typed)
	case int64:
		ms = typed
	default:
		return 0, xerr.Validation(fmt.Sprintf("%s must be a non-negative integer number of milliseconds (got %T %v)", name, typed, typed))
	}
	if ms < 0 || ms > maxSleepMilliseconds {
		return 0, xerr.Validation(fmt.Sprintf("%s must be between 0 and %d (got %d)", name, maxSleepMilliseconds, ms))
	}
	return ms, nil
}
