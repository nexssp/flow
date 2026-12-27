package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/nexssp/kernel/action"
)

// GeneratedModifier carries one compile-time-resolved modifier for a
// precompiled action. Values are parsed by the builder so generated code never
// needs Flow's modifier registry or parser.
type GeneratedModifier struct {
	Name          string
	StringValue   string
	StringValues  []string
	IntValue      int
	Int32Value    int32
	DurationNanos int64
}

// NewGeneratedModifierAction applies a precompiled action's Kernel modifiers
// through the same Builder methods as the source bundles.
//
//nolint:gocyclo // Flat dispatch over the supported Kernel modifier vocabulary.
func NewGeneratedModifierAction(target action.AnyAction, modifiers []GeneratedModifier) action.AnyAction {
	if target == nil {
		return generatedModifierErrorAction("generated modifier target is nil")
	}
	if len(modifiers) == 0 {
		return target
	}
	builder := action.Dynamic(target)
	for _, modifier := range modifiers {
		switch modifier.Name {
		case "timeout":
			builder = builder.Timeout(time.Duration(modifier.DurationNanos))
		case "retry":
			builder = builder.Retry(modifier.IntValue, action.ExponentialJitter(10*time.Millisecond, 2*time.Second))
		case "concurrency":
			builder = builder.ConcurrencyLimit(modifier.Int32Value)
		case "cache":
			builder = builder.Cache(time.Duration(modifier.DurationNanos), generatedModifierDefaultKey)
		case "coalesce":
			builder = builder.Coalesce(action.NewCoalescer(), generatedModifierDefaultKey)
		case "dedup":
			builder = builder.Dedup(generatedModifierDefaultKey)
		case "idempotent":
			builder = builder.Idempotent()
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

func generatedModifierErrorAction(message string) action.AnyAction {
	return action.New("generated.modifier", func(context.Context, any) (any, error) {
		return nil, fmt.Errorf("%s", message)
	}).Build()
}

func generatedModifierDefaultKey(request any) string {
	if request == nil {
		return ""
	}
	data, err := json.Marshal(request)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}
