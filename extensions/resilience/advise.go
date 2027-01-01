package resilience

import (
	"fmt"
	"strings"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
)

type atomPolicy struct {
	remaining        []string
	remainingValues  []compiler.ModifierValue
	remainingSources []compiler.ModifierSource
	retries          int
	hasRetry         bool
	timeout          time.Duration
	hasTimeout       bool
	concurrency      int32
	hasConcurrent    bool
	breakerKey       string
	hasBreaker       bool
}

func advise(cfg Config, atom *compiler.Atom, builder *action.Builder[any, any]) error {
	if atom == nil || builder == nil {
		return nil
	}
	cfg = cfg.normalized()
	if err := cfg.validate(); err != nil {
		return err
	}
	policy, err := parseAtomPolicy(atom.Modifiers, atom.ModifierValues, atom.ModifierSources, cfg.Retry.DefaultMax)
	if err != nil {
		return err
	}
	if !policy.applies() {
		return nil
	}
	resilienceConfig, err := policy.kernelConfig(cfg, builder)
	if err != nil {
		return err
	}
	if err := builder.ApplyResilience(resilienceConfig); err != nil {
		return fmt.Errorf("apply resilience: %w", err)
	}
	atom.Modifiers = policy.remaining
	atom.ModifierValues = policy.remainingValues
	atom.ModifierSources = policy.remainingSources
	return nil
}

func parseAtomPolicy(modifiers []string, modifierValues []compiler.ModifierValue, modifierSources []compiler.ModifierSource, defaultRetries int) (atomPolicy, error) {
	policy := atomPolicy{remaining: make([]string, 0, len(modifiers)), retries: defaultRetries}
	if len(modifierValues) > 0 {
		policy.remainingValues = make([]compiler.ModifierValue, 0, len(modifierValues))
	}
	if len(modifierSources) > 0 {
		policy.remainingSources = make([]compiler.ModifierSource, 0, len(modifierSources))
	}
	for i, raw := range modifiers {
		name, value := compiler.SplitModifierValue(raw)
		var err error
		switch name {
		case "retry":
			err = applyRetryPolicy(&policy, value)
		case "timeout":
			err = applyTimeoutPolicy(&policy, name, value, i, modifierValues)
		case "concurrency":
			err = applyConcurrencyPolicy(&policy, value)
		case "circuit_breaker":
			err = applyCircuitBreakerPolicy(&policy, value)
		default:
			appendRemainingPolicy(&policy, raw, i, modifierValues, modifierSources)
		}
		if err != nil {
			return atomPolicy{}, err
		}
	}
	return policy, nil
}

func applyRetryPolicy(policy *atomPolicy, value string) error {
	policy.hasRetry = true
	retries, explicit, err := compiler.ParseModifierRetryCount(value)
	if err != nil {
		return xerr.Validation(err.Error(), err)
	}
	if explicit {
		policy.retries = retries
	}
	return nil
}

func applyTimeoutPolicy(policy *atomPolicy, name, value string, index int, modifierValues []compiler.ModifierValue) error {
	if policy.hasTimeout {
		return errorsForDuplicate(name)
	}
	if index < len(modifierValues) && modifierValues[index].Typed {
		typedTimeout, ok := modifierValues[index].Value.(time.Duration)
		if !ok || typedTimeout <= 0 {
			return xerr.Validation(fmt.Sprintf("%s expects a positive duration, got %q", name, modifierValues[index].Value))
		}
		policy.timeout = typedTimeout
	} else {
		timeout, err := compiler.ParseModifierDuration(name, value)
		if err != nil {
			return xerr.Validation(err.Error(), err)
		}
		policy.timeout = timeout
	}
	policy.hasTimeout = true
	return nil
}

func applyConcurrencyPolicy(policy *atomPolicy, value string) error {
	if policy.hasConcurrent {
		return errorsForDuplicate("concurrency")
	}
	limit, err := compiler.ParseModifierConcurrency(value)
	if err != nil {
		return xerr.Validation(err.Error(), err)
	}
	policy.hasConcurrent = true
	policy.concurrency = limit
	return nil
}

func applyCircuitBreakerPolicy(policy *atomPolicy, value string) error {
	if policy.hasBreaker {
		return errorsForDuplicate("circuit_breaker")
	}
	policy.hasBreaker = true
	policy.breakerKey = strings.TrimSpace(value)
	return nil
}

func appendRemainingPolicy(policy *atomPolicy, raw string, index int, modifierValues []compiler.ModifierValue, modifierSources []compiler.ModifierSource) {
	policy.remaining = append(policy.remaining, raw)
	if len(modifierValues) > 0 {
		if index < len(modifierValues) {
			policy.remainingValues = append(policy.remainingValues, modifierValues[index])
		} else {
			policy.remainingValues = append(policy.remainingValues, compiler.ModifierValue{Raw: raw})
		}
	}
	if len(modifierSources) > 0 {
		if index < len(modifierSources) {
			policy.remainingSources = append(policy.remainingSources, modifierSources[index])
		} else {
			policy.remainingSources = append(policy.remainingSources, compiler.ModifierSource{Kind: "atom"})
		}
	}
}

func errorsForDuplicate(name string) error {
	return xerr.Validation(fmt.Sprintf("modifier :%s is not repeatable", name))
}

func (policy atomPolicy) applies() bool {
	return policy.hasRetry || policy.hasTimeout || policy.hasConcurrent || policy.hasBreaker
}

func (policy atomPolicy) kernelConfig(cfg Config, builder *action.Builder[any, any]) (action.ResilienceConfig, error) {
	resilienceConfig := action.ResilienceConfig{}
	if policy.hasRetry {
		resilienceConfig.MaxRetries = policy.retries
		resilienceConfig.Backoff = cfg.Retry.BackoffFunc()
		switch {
		case cfg.Retry.RetryAll:
			resilienceConfig.Predicate = action.AlwaysRetryPredicate
		case cfg.Retry.RetryPredicate != nil:
			resilienceConfig.Predicate = cfg.Retry.RetryPredicate
		}
	}
	if policy.hasTimeout {
		resilienceConfig.Timeout = policy.timeout
	}
	if policy.hasConcurrent {
		resilienceConfig.MaxConcurrent = policy.concurrency
	}
	if policy.hasBreaker {
		key, err := resolvedBreakerKey(policy.breakerKey, builder)
		if err != nil {
			return action.ResilienceConfig{}, err
		}
		if cfg.Backend != nil {
			resilienceConfig.CircuitBreakerBackend = &action.CircuitBreakerBackendConfig{
				Backend: cfg.Backend, Key: key, Config: cfg.CircuitBreaker,
			}
		} else {
			state, err := breakerState(cfg, key, builder)
			if err != nil {
				return action.ResilienceConfig{}, err
			}
			resilienceConfig.CircuitBreaker = state
		}
	}
	return resilienceConfig, nil
}

func resolvedBreakerKey(key string, builder *action.Builder[any, any]) (string, error) {
	if key != "" {
		return key, nil
	}
	meta := builder.Describe()
	if meta == nil || strings.TrimSpace(meta.Name) == "" {
		return "", errMissingActionName
	}
	return strings.TrimSpace(meta.Name), nil
}

func breakerState(cfg Config, key string, builder *action.Builder[any, any]) (*action.CircuitBreakerState, error) {
	key, err := resolvedBreakerKey(key, builder)
	if err != nil {
		return nil, err
	}
	state, err := cfg.registry().GetOrCreate(key, cfg.CircuitBreaker)
	if err != nil {
		return nil, fmt.Errorf("circuit breaker %q: %w", key, err)
	}
	return state, nil
}
