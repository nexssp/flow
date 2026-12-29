package pool

import (
	"fmt"
	"strings"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	compiler "github.com/nexssp/flow/compiler"
)

// buildPoolAction produces the runtime action for one declaration.
func buildPoolAction(declaration Declaration, resolver compiler.CapabilityResolver) (action.AnyAction, error) {
	members := make([]action.AnyAction, 0, len(declaration.Members))
	for _, ref := range declaration.Members {
		member, ok := resolver.Action(ref.Canonical)
		if !ok {
			return nil, xerr.NotFound(
				fmt.Sprintf("pool %q: member %q is not registered (declared as %q); check the member name and ensure its bundle is loaded", declaration.Name, ref.Canonical, ref.Raw))
		}
		members = append(members, member)
	}

	canonical := "pool." + declaration.Name

	switch declaration.Strategy {
	case "", "round_robin":
		return action.RoundRobinAny(canonical, members...).Build(), nil

	case "failover":
		return action.FirstSuccessAny(canonical, members...).Build(), nil

	case "hash":
		keyPath := declaration.Options["key"]
		if keyPath == "" {
			return nil, xerr.BadRequest(fmt.Sprintf(`pool %q: strategy hash requires option key=".field.path" (got %q)`, declaration.Name, keyPath))
		}
		extractor := makeStringPathExtractor(keyPath)
		return action.HashRouterAny(canonical, extractor, members...).Build(), nil

	default:
		return nil, xerr.BadRequest(
			fmt.Sprintf("pool %q: unknown strategy %q (known: round_robin, failover, hash)", declaration.Name, declaration.Strategy))
	}
}

// BuildAction builds one declared pool against an execution resolver.
func BuildAction(declaration Declaration, resolver compiler.CapabilityResolver) (action.AnyAction, error) {
	return buildPoolAction(declaration, resolver)
}

// makeStringPathExtractor returns a key function that reads a dotted
// path from a nested map. Missing keys yield the empty string.
func makeStringPathExtractor(path string) func(any) string {
	clean := strings.TrimPrefix(path, ".")
	return func(input any) string {
		current := input
		for segment := range strings.SplitSeq(clean, ".") {
			m, ok := current.(map[string]any)
			if !ok {
				return ""
			}
			current, ok = m[segment]
			if !ok {
				return ""
			}
		}
		return fmt.Sprint(current)
	}
}
