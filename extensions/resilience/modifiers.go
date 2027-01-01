package resilience

import (
	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
)

// Modifiers exposes only the standalone breaker selector. Existing retry,
// timeout, and concurrency modifiers remain Kernel-owned and are consumed by
// the single resilience adviser when this bundle is loaded. Name, kind,
// owner, uniqueness, inheritance, and example all come from the SSOT
// descriptor table in compiler; circuit_breaker is Kernel-owned there,
// so this registration must declare OwnerKernel to pass the table check.
func Modifiers() []compiler.Modifier {
	descriptor, ok := compiler.ModifierDescriptorByName("circuit_breaker")
	if !ok {
		panic("resilience: missing descriptor for circuit_breaker")
	}
	return []compiler.Modifier{
		{
			Name:        descriptor.Name,
			Owner:       descriptor.Owner,
			ValueKind:   descriptor.Kind,
			Unique:      descriptor.Unique,
			Inheritable: descriptor.Inheritable,
			Example:     descriptor.Example,
			Apply: func(*action.Builder[any, any], string) error {
				// The AtomAdvise hook consumes this modifier and installs the
				// validated Kernel middleware before ModifierTable.ApplyAll.
				return nil
			},
		},
	}
}
