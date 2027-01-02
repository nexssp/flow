package compiler

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ModifierDescriptor is the single source of truth for one built-in
// modifier name: its value kind, ownership, uniqueness, scope
// inheritance, source-side validation, and precompiled (generated)
// parsing. The modifiers_core / modifiers_auth / modifiers_meta /
// resilience bundles derive their compiler.Modifier registrations from
// this table, the precompiled builder derives its parse switch from
// it, the generated runner derives its value validation from it, and
// the reserved-name sets are derived from it. Adding or changing a
// built-in modifier is one entry here, not edits in four places.
type ModifierDescriptor struct {
	Name        string
	Kind        ModifierKind
	Owner       ModifierOwner
	Unique      bool
	Inheritable bool
	// Example is the documentation example carried by the registered
	// modifier, when one is shown in catalogs.
	Example string
	// GeneratedRetry marks the descriptor whose precompiled form also
	// carries the host-configured retry policy (backoff kind, bounds,
	// retry-all) filled from @require options at build time.
	GeneratedRetry bool
	// GeneratedCircuit marks the descriptor whose precompiled form
	// carries the host-configured breaker policy (failure threshold,
	// reset timeout) filled from @require options at build time.
	GeneratedCircuit bool
}

// Built-in lock modifier names (Step 7). Single source for the
// string literals the runner and builder switch on.
const (
	ModifierExclusive = "exclusive"
	ModifierLeader    = "leader"
)

// ModifierDescriptors returns a copy of the canonical built-in
// modifier vocabulary in declaration order. Callers may mutate the
// returned slice freely; package state is never exposed.
func ModifierDescriptors() []ModifierDescriptor {
	return slices.Clone(modifierDescriptors)
}

var modifierDescriptors = []ModifierDescriptor{
	// Kernel policy modifiers (modifiers_core + resilience breaker).
	{Name: "timeout", Kind: ModifierKindDuration, Owner: OwnerKernel, Unique: true, Inheritable: true},
	{Name: "retry", Kind: ModifierKindInt, Owner: OwnerKernel, Inheritable: true, GeneratedRetry: true},
	{Name: "concurrency", Kind: ModifierKindInt32, Owner: OwnerKernel, Unique: true, Inheritable: true},
	{Name: "cache", Kind: ModifierKindDuration, Owner: OwnerKernel, Unique: true, Inheritable: true},
	{Name: "coalesce", Kind: ModifierKindFlag, Owner: OwnerKernel, Inheritable: true},
	{Name: "dedup", Kind: ModifierKindFlag, Owner: OwnerKernel, Inheritable: true},
	{Name: "once", Kind: ModifierKindFlag, Owner: OwnerKernel, Unique: true, Inheritable: true, Example: ":once"},
	{Name: "hedge", Kind: ModifierKindDuration, Owner: OwnerKernel, Unique: true, Inheritable: true, Example: ":hedge=200ms"},
	{Name: "idempotent", Kind: ModifierKindFlag, Owner: OwnerKernel, Inheritable: true},
	{Name: "rate_limit", Kind: ModifierKindInt, Owner: OwnerKernel, Unique: true, Inheritable: true},
	{Name: "circuit_breaker", Kind: ModifierKindString, Owner: OwnerKernel, Unique: true, Inheritable: true, Example: ":circuit_breaker=payments", GeneratedCircuit: true},
	// Host-slot coordination modifiers (Step 7): the lock and
	// transaction backends come from PolicyServices.Mutex /
	// FencedMutex / TxRunner. Consumed by the runner's
	// compile-policy advisor on the source path (never by a
	// bundle table), so they are registered as kernel-owned
	// vocabulary without a modifiers_core table entry.
	{Name: "exclusive", Kind: ModifierKindFlag, Owner: OwnerKernel, Unique: true, Inheritable: true, Example: ":exclusive"},
	{Name: "leader", Kind: ModifierKindFlag, Owner: OwnerKernel, Unique: true, Inheritable: true, Example: ":leader"},
	{Name: "transactional", Kind: ModifierKindFlag, Owner: OwnerKernel, Unique: true, Inheritable: true, Example: ":transactional"},

	// Metadata modifiers (modifiers_meta). None are inheritable:
	// they describe the wrapper they were declared on.
	{Name: "name", Kind: ModifierKindString, Owner: OwnerBundle},
	{Name: "desc", Kind: ModifierKindString, Owner: OwnerBundle},
	{Name: "description", Kind: ModifierKindString, Owner: OwnerBundle},
	{Name: "example", Kind: ModifierKindJSON, Owner: OwnerBundle, Unique: true, Example: `:example='{"account_id":"acct-demo"}'`},
	{Name: "status", Kind: ModifierKindInt, Owner: OwnerBundle},
	{Name: "tag", Kind: ModifierKindStringList, Owner: OwnerBundle},
	{Name: "scope", Kind: ModifierKindString, Owner: OwnerBundle},
	{Name: "read_only", Kind: ModifierKindFlag, Owner: OwnerBundle},
	{Name: "audit", Kind: ModifierKindFlag, Owner: OwnerBundle},
	{Name: "debug", Kind: ModifierKindFlag, Owner: OwnerBundle},
	{Name: "deprecated", Kind: ModifierKindFlag, Owner: OwnerBundle},
	{Name: "strict", Kind: ModifierKindFlag, Owner: OwnerBundle},
	{Name: "lenient", Kind: ModifierKindFlag, Owner: OwnerBundle},

	// Identity guards (modifiers_auth).
	{Name: "auth", Kind: ModifierKindFlag, Owner: OwnerBundle},
	{Name: "tenant", Kind: ModifierKindFlag, Owner: OwnerBundle, Example: ":tenant"},
	{Name: "role", Kind: ModifierKindStringList, Owner: OwnerBundle},
	{Name: "role-any", Kind: ModifierKindStringList, Owner: OwnerBundle, Example: ":role-any=admin,auditor"},
	{Name: "perm", Kind: ModifierKindStringList, Owner: OwnerBundle},
	{Name: "feature", Kind: ModifierKindStringList, Owner: OwnerBundle},
	{Name: "feature-any", Kind: ModifierKindStringList, Owner: OwnerBundle, Example: ":feature-any=beta,premium"},

	// Saga compensation (Step 8): written only inside a saga block
	// as ":compensate <action>", where the value is a full action
	// expression parsed by the saga keyword primary in the syntax
	// extension — never a plain modifier value. The descriptor
	// reserves the name and documents the vocabulary; the saga
	// builder consumes the parsed compensation directly.
	{Name: "compensate", Kind: ModifierKindString, Owner: OwnerKernel, Unique: true, Example: ":compensate refund(id: .)"},

	// Payload merge (F1a): ":as=name" stores the step result in the
	// flowing payload under name instead of replacing the payload.
	// Per-step only (never inheritable): merging is a local decision
	// at one step, not a pipeline-wide policy.
	{Name: "as", Kind: ModifierKindString, Owner: OwnerKernel, Unique: true, Example: ":as=decision"},
}

var modifierDescriptorByName = func() map[string]ModifierDescriptor {
	index := make(map[string]ModifierDescriptor, len(modifierDescriptors))
	for _, descriptor := range modifierDescriptors {
		index[descriptor.Name] = descriptor
	}
	return index
}()

// ModifierDescriptorByName returns the descriptor for a built-in
// modifier name.
func ModifierDescriptorByName(name string) (ModifierDescriptor, bool) {
	descriptor, ok := modifierDescriptorByName[name]
	return descriptor, ok
}

// DescriptorModifier builds one registered modifier from its SSOT
// descriptor plus a bundle-local build callback. Owner, uniqueness,
// inheritance, and example are copied from the descriptor so bundle
// registrations cannot drift from the table. Name and ValueKind come
// from the callback's typed constructor (compiler.Duration, String,
// Flag, ...), which derives them from the descriptor the caller
// passes in via MustModifierDescriptor.
func DescriptorModifier(d ModifierDescriptor, build func(ModifierDescriptor) Modifier) Modifier {
	modifier := build(d)
	modifier.Owner = d.Owner
	modifier.Unique = d.Unique
	modifier.Inheritable = d.Inheritable
	modifier.Example = d.Example
	return modifier
}

// MustModifierDescriptor returns the descriptor for name or panics.
// Bundle registration code uses it so a typo'd modifier name fails at
// construction with the bundle name in the message.
func MustModifierDescriptor(bundle, name string) ModifierDescriptor {
	descriptor, ok := ModifierDescriptorByName(name)
	if !ok {
		panic(bundle + ": missing descriptor for " + name)
	}
	return descriptor
}

// Default retry policy shared by every modifier path when the host
// did not configure one through @require retry/resilience options.
// extensions/retry.Config.normalized mirrors these values; the parity
// test in this package pins them together.
const (
	DefaultRetryMax        = 3
	DefaultRetryMinBackoff = 10 * time.Millisecond
	DefaultRetryMaxBackoff = 2 * time.Second
)

// DefaultLockTTL is the lease TTL both lock modifiers hand to the
// host mutex when the DSL declares no parenthesized ttl parameter
// (":exclusive(ttl=10s)"). It is above the kernel fenced lock's
// 300ms minimum and matches the order of a typical request-scoped
// critical section; hosts whose sections run longer override it
// per modifier occurrence in the DSL.
const DefaultLockTTL = 30 * time.Second

// ParseModifierLockTTL resolves the optional ttl parameter of
// :exclusive/:leader through the shared positive-duration rule.
// An empty parameter map yields DefaultLockTTL, so the bare flag
// and ":exclusive(ttl=10s)" share one code path on every runner.
func ParseModifierLockTTL(params map[string]string) (time.Duration, error) {
	if len(params) == 0 {
		return DefaultLockTTL, nil
	}
	// Every key is checked before returning: returning on the
	// "ttl" hit would let map iteration order silently ignore an
	// unknown sibling key such as "bogus".
	ttl := DefaultLockTTL
	for key, raw := range params {
		if key != "ttl" {
			return 0, fmt.Errorf("unknown lock parameter %q (allowed: ttl)", key)
		}
		parsed, err := ParseModifierDuration("ttl", raw)
		if err != nil {
			return 0, err
		}
		ttl = parsed
	}
	return ttl, nil
}

// ValidateModifierDescriptorValue applies the value rules that are
// specific to one built-in modifier on top of the kind check in
// ValidateModifierValue. Both the source path (modifier Apply) and
// the precompiled builder (parse) call it, so a value rejected on one
// path is rejected on the other with the same message. It returns nil
// for names without descriptor-specific rules; callers validate the
// kind separately where the kind alone is not already enforced.
func ValidateModifierDescriptorValue(name, value string) error {
	switch name {
	case "compensate":
		// :compensate is saga syntax, consumed by the saga keyword
		// primary together with the following action expression
		// before modifier application ever runs. A compensate that
		// reaches validation was written outside a saga block (or in
		// a :compensate=value form) — reject loudly on every path
		// instead of silently dropping the compensation.
		return errors.New(":compensate is only valid inside a saga { ... } block as :compensate <action>")
	case "timeout", "cache", "hedge":
		_, err := ParseModifierDuration(name, value)
		return err
	case "retry":
		_, _, err := ParseModifierRetryCount(value)
		return err
	case "concurrency":
		_, err := ParseModifierConcurrency(value)
		return err
	case "rate_limit":
		_, err := ParseModifierRateLimit(value)
		return err
	case "scope":
		switch strings.ToLower(value) {
		case "public", "internal", "system":
		default:
			return fmt.Errorf("invalid scope %q (want public, internal, or system)", value)
		}
	}
	return nil
}

// ParseModifierDuration parses a duration modifier value with the
// descriptor rule (must be positive). It is the shared implementation
// behind ValidateModifierDescriptorValue for duration modifiers.
func ParseModifierDuration(name, value string) (time.Duration, error) {
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("expected duration (e.g. 5s, 1m), got %q", value)
	}
	if duration <= 0 {
		return 0, fmt.Errorf("%s expects a positive duration, got %q", name, value)
	}
	return duration, nil
}

// ParseModifierRetryCount parses a :retry value. An empty value means
// "use the host-configured default" and reports ok=false; zero is an
// explicit disable and reports (0, true, nil).
func ParseModifierRetryCount(value string) (retries int, explicit bool, err error) {
	if value == "" {
		return 0, false, nil
	}
	retries, convErr := strconv.Atoi(value)
	if convErr != nil || retries < 0 {
		return 0, false, fmt.Errorf("retry expects a non-negative retry count (0 or greater), got %q", value)
	}
	return retries, true, nil
}

// ParseModifierConcurrency parses a :concurrency value; the limit
// must be positive because a zero limit rejects every call.
func ParseModifierConcurrency(value string) (int32, error) {
	limit, err := strconv.ParseInt(value, 10, 32)
	if err != nil || limit <= 0 {
		return 0, fmt.Errorf("concurrency expects a positive limit, got %q", value)
	}
	return int32(limit), nil
}

// ParseModifierRateLimit parses a :rate_limit value; the rate must be
// positive.
func ParseModifierRateLimit(value string) (int, error) {
	n, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("expected integer, got %q", value)
	}
	if n <= 0 {
		return 0, fmt.Errorf("must be positive, got %d", n)
	}
	return n, nil
}

// IdempotencyKnobs carries the optional per-action :idempotent
// parameters (written ":idempotent(ttl=24h, lease=30s, flight=30s,
// flights=128)"). Every field is optional: a zero value means "use
// the kernel default" (TTL 24h, lease 2m, flight timeout 2m, 256
// concurrent flights — see action.DefaultIdempotency*), so a bare
// :idempotent parses to the zero knobs and behaves exactly as it did
// before parameters existed. Defaults live in the kernel, not here:
// Flow only forwards explicit values into action.IdempotencyConfig,
// whose Effective* helpers and store setup apply the defaults.
type IdempotencyKnobs struct {
	TTL                  time.Duration
	LeaseTTL             time.Duration
	FlightTimeout        time.Duration
	MaxConcurrentFlights int
}

// ParseModifierIdempotencyKnobs parses :idempotent parenthesized
// parameters. Accepted keys: ttl (stored-entry lifetime), lease
// (in-flight lease TTL), flight (single-flight wait timeout), and
// flights (max concurrent flights). Durations must be positive and
// flights a positive count, mirroring the other duration/count
// descriptor rules. An unknown key is an error naming the accepted
// keys, so a typo fails at compile time instead of being ignored.
func ParseModifierIdempotencyKnobs(params map[string]string) (IdempotencyKnobs, error) {
	var knobs IdempotencyKnobs
	for key, value := range params {
		switch key {
		case "ttl", "lease", "flight":
			duration, err := ParseModifierDuration("idempotent "+key, value)
			if err != nil {
				return IdempotencyKnobs{}, err
			}
			switch key {
			case "ttl":
				knobs.TTL = duration
			case "lease":
				knobs.LeaseTTL = duration
			case "flight":
				knobs.FlightTimeout = duration
			}
		case "flights":
			flights, err := strconv.Atoi(value)
			if err != nil || flights <= 0 {
				return IdempotencyKnobs{}, fmt.Errorf("idempotent flights expects a positive count, got %q", value)
			}
			knobs.MaxConcurrentFlights = flights
		default:
			return IdempotencyKnobs{}, fmt.Errorf("unknown idempotent parameter %q (want ttl, lease, flight, or flights)", key)
		}
	}
	return knobs, nil
}

// CircuitBreakerParams carries the optional per-action
// :circuit_breaker parameters (written
// ":circuit_breaker(threshold=3, reset=10s)" or after a legacy key,
// ":circuit_breaker=payments(threshold=3)"). The explicit flags
// distinguish "parameter omitted" (the host/@require configuration
// or the kernel Normalized defaults apply) from a parameter that
// happens to equal a default. The breaker key is NOT a parameter:
// it keeps its legacy spelling (the :circuit_breaker value, or the
// action name when bare), so existing programs cannot change meaning.
type CircuitBreakerParams struct {
	Threshold         int
	ResetTimeout      time.Duration
	ThresholdExplicit bool
	ResetExplicit     bool
}

// ParseModifierCircuitBreakerParams parses :circuit_breaker
// parenthesized parameters. Accepted keys: threshold (consecutive
// failures before the breaker opens; positive) and reset (open-state
// wait before a trial call; positive duration). An unknown key is an
// error naming the accepted keys.
func ParseModifierCircuitBreakerParams(params map[string]string) (CircuitBreakerParams, error) {
	var parsed CircuitBreakerParams
	for key, value := range params {
		switch key {
		case "threshold":
			threshold, err := strconv.Atoi(value)
			if err != nil || threshold <= 0 {
				return CircuitBreakerParams{}, fmt.Errorf("circuit_breaker threshold expects a positive count, got %q", value)
			}
			parsed.Threshold = threshold
			parsed.ThresholdExplicit = true
		case "reset":
			reset, err := ParseModifierDuration("circuit_breaker reset", value)
			if err != nil {
				return CircuitBreakerParams{}, err
			}
			parsed.ResetTimeout = reset
			parsed.ResetExplicit = true
		default:
			return CircuitBreakerParams{}, fmt.Errorf("unknown circuit_breaker parameter %q (want threshold or reset)", key)
		}
	}
	return parsed, nil
}

// ValidateModifierParams validates parenthesized modifier
// parameters for name through the same SSOT parsers every consumer
// uses, so an unknown key or a bad value is rejected identically on
// the source, advisor, and precompiled paths. A modifier that does
// not accept parameters rejects any params instead of silently
// dropping them: params are consumed by the parser before the atom's
// argument map is built, so ignoring them would hide authoring
// mistakes. Empty params always pass.
func ValidateModifierParams(name string, params map[string]string) error {
	if len(params) == 0 {
		return nil
	}
	switch name {
	case "idempotent":
		_, err := ParseModifierIdempotencyKnobs(params)
		return err
	case "circuit_breaker":
		_, err := ParseModifierCircuitBreakerParams(params)
		return err
	case "exclusive", "leader":
		_, err := ParseModifierLockTTL(params)
		return err
	default:
		return fmt.Errorf("modifier :%s does not accept parameters (%s)", name, describeModifierParams(params))
	}
}

// describeModifierParams renders a parameter map compactly for error
// messages ("ttl=24h, lease=30s", keys sorted). Values are echoed
// because they are the author's own DSL text, never runtime data.
func describeModifierParams(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+params[key])
	}
	return strings.Join(parts, ", ")
}

// SplitModifierValue splits a raw ":name=value" modifier string.
// Exported counterpart of the internal split used by the modifier
// table so advisors and the precompiled builder share one rule.
func SplitModifierValue(raw string) (name, value string) {
	name, value, _ = strings.Cut(raw, "=")
	return name, value
}

// SplitListModifierValue splits a comma-separated list modifier
// value, trimming spaces and dropping empty items. It is the shared
// implementation behind the StringList constructors and the
// precompiled builder.
func SplitListModifierValue(raw string) []string {
	parts := strings.Split(raw, ",")
	items := make([]string, 0, len(parts))
	for _, part := range parts {
		if item := strings.TrimSpace(part); item != "" {
			items = append(items, item)
		}
	}
	return items
}
