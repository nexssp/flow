package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/internal/requestkey"
)

// GeneratedModifier carries one compile-time-resolved modifier for a
// precompiled action. Values are parsed by the builder so generated code never
// needs Flow's modifier registry or parser.
type GeneratedModifier struct {
	Name                     string
	StringValue              string
	StringValues             []string
	IntValue                 int
	Int32Value               int32
	DurationNanos            int64
	RetryBackoff             string
	RetryMinBackoffNanos     int64
	RetryMaxBackoffNanos     int64
	RetryAll                 bool
	CircuitFailureThreshold  int
	CircuitResetTimeoutNanos int64
}

// NewGeneratedModifierAction applies a precompiled action's Kernel modifiers
// through the same Builder methods as the source bundles.
func NewGeneratedModifierAction(target action.AnyAction, modifiers []GeneratedModifier) action.AnyAction {
	return NewGeneratedModifierActionWithRegistry(target, modifiers, action.NewCircuitBreakerRegistry())
}

// NewGeneratedModifierActionWithRegistry applies modifiers while sharing breaker state
// only with actions in the same generated program graph.
//
//nolint:gocyclo // Flat dispatch over the supported Kernel modifier vocabulary.
func NewGeneratedModifierActionWithRegistry(target action.AnyAction, modifiers []GeneratedModifier, breakers *action.CircuitBreakerRegistry) action.AnyAction {
	if target == nil {
		return generatedModifierErrorAction("generated modifier target is nil")
	}
	if len(modifiers) == 0 {
		return target
	}
	if breakers == nil {
		return generatedModifierErrorAction("generated circuit-breaker registry is nil")
	}
	builder := action.Dynamic(target)
	for i := range modifiers {
		modifier := &modifiers[i]
		switch modifier.Name {
		case "timeout":
			builder = builder.Timeout(time.Duration(modifier.DurationNanos))
		case "retry":
			backoff := generatedRetryBackoff(modifier)
			if modifier.RetryAll {
				builder = builder.RetryIf(modifier.IntValue, backoff, action.AlwaysRetryPredicate)
			} else {
				builder = builder.Retry(modifier.IntValue, backoff)
			}
		case "concurrency":
			builder = builder.ConcurrencyLimit(modifier.Int32Value)
		case "circuit_breaker":
			key := strings.TrimSpace(modifier.StringValue)
			if key == "" {
				meta := builder.Describe()
				if meta == nil || strings.TrimSpace(meta.Name) == "" {
					return generatedModifierErrorAction("generated :circuit_breaker requires an action name when no key is supplied")
				}
				key = strings.TrimSpace(meta.Name)
			}
			config := action.CircuitBreakerConfig{
				FailureThreshold: modifier.CircuitFailureThreshold,
				ResetTimeout:     time.Duration(modifier.CircuitResetTimeoutNanos),
			}.Normalized()
			state, err := breakers.GetOrCreate(key, config)
			if err != nil {
				return generatedModifierErrorAction(fmt.Sprintf("generated :circuit_breaker %q: %v", key, err))
			}
			if err := builder.ApplyResilience(action.ResilienceConfig{CircuitBreaker: state}); err != nil {
				return generatedModifierErrorAction(fmt.Sprintf("generated :circuit_breaker: %v", err))
			}
		case "cache":
			builder = builder.Cache(time.Duration(modifier.DurationNanos), requestkey.Default)
		case "coalesce":
			builder = builder.Coalesce(action.NewCoalescer(), requestkey.Default)
		case "dedup":
			builder = builder.Dedup(requestkey.Default)
		case "idempotent":
			builder = builder.IdempotentWithStore(newGeneratedIdempotencyStore())
		case "rate_limit":
			builder = builder.RateLimit(float64(modifier.IntValue), modifier.IntValue)
		case "name":
			builder = builder.Name(modifier.StringValue)
		case "desc", "description":
			builder = builder.Description(modifier.StringValue)
		case "example":
			var example any
			if err := json.Unmarshal([]byte(modifier.StringValue), &example); err != nil {
				return generatedModifierErrorAction(fmt.Sprintf("generated modifier :example: %v", err))
			}
			builder = builder.Example(example)
		case "status":
			builder = builder.SuccessStatus(modifier.IntValue)
		case "tag":
			builder = builder.Tag(modifier.StringValues...)
		case "scope":
			switch strings.ToLower(modifier.StringValue) {
			case "public":
				builder = builder.Public()
			case "internal":
				builder = builder.Internal()
			case "system":
				builder = builder.System()
			default:
				return generatedModifierErrorAction(fmt.Sprintf("generated modifier :scope: invalid scope %q", modifier.StringValue))
			}
		case "read_only":
			builder = builder.Tag("read_only")
		case "audit":
			builder = builder.Tag("audit")
		case "debug":
			builder = builder.Tag("debug")
		case "deprecated":
			builder = builder.Tag("deprecated")
		case "strict", "lenient":
			// :strict is recognized by compiler strict-mode configuration;
			// :lenient suppresses it. Neither changes an action's metadata.
		case "auth":
			builder = builder.RequireAuth()
		case "role":
			for _, role := range modifier.StringValues {
				builder = builder.RequireRole(role)
			}
		case "perm":
			for _, permission := range modifier.StringValues {
				builder = builder.RequirePermission(permission)
			}
		case "feature":
			for _, feature := range modifier.StringValues {
				builder = builder.RequireFeature(feature)
			}
		default:
			return generatedModifierErrorAction(fmt.Sprintf("generated modifier :%s is not supported", modifier.Name))
		}
	}
	return builder.Build()
}

func generatedRetryBackoff(modifier *GeneratedModifier) func(attempt int) time.Duration {
	if modifier.RetryBackoff == "" {
		return action.ExponentialJitter(10*time.Millisecond, 2*time.Second)
	}
	minimum := time.Duration(modifier.RetryMinBackoffNanos)
	maximum := time.Duration(modifier.RetryMaxBackoffNanos)
	switch modifier.RetryBackoff {
	case "constant":
		return action.ConstantBackoff(minimum)
	case "exponential":
		return action.ExponentialBackoff(minimum, maximum)
	default:
		return action.ExponentialJitter(minimum, maximum)
	}
}

func generatedModifierErrorAction(message string) action.AnyAction {
	return action.New("generated.modifier", func(context.Context, any) (any, error) {
		return nil, fmt.Errorf("%s", message)
	}).Build()
}
