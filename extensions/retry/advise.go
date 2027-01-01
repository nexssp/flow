package retry

import (
	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

// advise scans the atom's modifiers for `:retry=N`, installs retry
// middleware for positive values, and consumes zero as an explicit
// disable. It returns the modifier list without consumed entries. Called
// by the AtomAdvise hook before the modifier table runs, so consumed
// modifiers are never applied twice.
//
// Value parsing is delegated to the SSOT descriptor helpers in
// compiler (ParseModifierRetryCount), so the source advisor, the
// modifiers_core table entry, and the precompiled builder all accept
// and reject exactly the same :retry values.
func advise(cfg Config, atom *compiler.Atom, builder *action.Builder[any, any]) error {
	if atom == nil || builder == nil {
		return nil
	}
	remaining := make([]string, 0, len(atom.Modifiers))
	lastRetry := -1
	for i, raw := range atom.Modifiers {
		name, _ := compiler.SplitModifierValue(raw)
		if name == "retry" {
			lastRetry = i
		}
	}
	var remainingValues []compiler.ModifierValue
	if atom.ModifierValues != nil {
		remainingValues = make([]compiler.ModifierValue, 0, len(atom.ModifierValues))
	}
	var remainingSources []compiler.ModifierSource
	if atom.ModifierSources != nil {
		remainingSources = make([]compiler.ModifierSource, 0, len(atom.ModifierSources))
	}
	for i, raw := range atom.Modifiers {
		name, value := compiler.SplitModifierValue(raw)
		if name != "retry" {
			remaining = append(remaining, raw)
			if i < len(atom.ModifierValues) && remainingValues != nil {
				remainingValues = append(remainingValues, atom.ModifierValues[i])
			}
			if i < len(atom.ModifierSources) && remainingSources != nil {
				remainingSources = append(remainingSources, atom.ModifierSources[i])
			}
			continue
		}

		// Validate every :retry occurrence, including superseded
		// ones skipped below: an invalid parameter on an earlier
		// :retry must not be silently dropped just because a later
		// :retry wins.
		if err := validateRetryParams(atom, i); err != nil {
			return err
		}
		if i != lastRetry {
			continue
		}
		maxRetries := cfg.DefaultMax
		parsed, explicit, err := compiler.ParseModifierRetryCount(value)
		if err != nil {
			return err
		}
		if explicit {
			if parsed == 0 {
				continue
			}
			maxRetries = parsed
		}

		backoff := cfg.backoffFunc()
		switch {
		case cfg.RetryAll:
			builder.RetryAll(maxRetries, backoff)
		case cfg.RetryPredicate != nil:
			builder.RetryIf(maxRetries, backoff, cfg.RetryPredicate)
		default:
			builder.Retry(maxRetries, backoff)
		}
	}
	atom.Modifiers = remaining
	atom.ModifierValues = remainingValues
	atom.ModifierSources = remainingSources
	return nil
}

// validateRetryParams rejects parenthesized parameters (":retry(n=2)")
// through the same SSOT rule the modifier table applies. This advisor
// consumes :retry before the table runs, so the check must happen here
// instead of letting the parameters be silently dropped.
func validateRetryParams(atom *compiler.Atom, index int) error {
	if index < len(atom.ModifierValues) {
		return compiler.ValidateModifierParams("retry", atom.ModifierValues[index].Params)
	}
	return nil
}
