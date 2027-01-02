package modifiers_auth

import (
	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

// Modifiers returns the identity guards exposed by this bundle. Each
// delegates to the matching Builder method; none is metadata-only.
func Modifiers() []compiler.Modifier {
	return []compiler.Modifier{
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_auth", "auth"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Flag(d.Name, (*action.Builder[any, any]).RequireAuth)
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_auth", "role"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.StringList(d.Name, func(b *action.Builder[any, any], roles []string) *action.Builder[any, any] {
				for _, role := range roles {
					b = b.RequireRole(role)
				}
				return b
			})
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_auth", "perm"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.StringList(d.Name, func(b *action.Builder[any, any], perms []string) *action.Builder[any, any] {
				for _, perm := range perms {
					b = b.RequirePermission(perm)
				}
				return b
			})
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_auth", "feature"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.StringList(d.Name, func(b *action.Builder[any, any], features []string) *action.Builder[any, any] {
				for _, feature := range features {
					b = b.RequireFeature(feature)
				}
				return b
			})
		}),
		// Step 7 (B8): the ANY guards get their own names so the
		// legacy :role/:feature AND semantics never change meaning.
		// ":role-any=admin,auditor" passes when the caller holds at
		// least one listed role; ":tenant" requires a tenant in the
		// execution context (kernel RequireTenant, 401 otherwise).
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_auth", "tenant"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Flag(d.Name, (*action.Builder[any, any]).RequireTenant)
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_auth", "role-any"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.StringList(d.Name, func(b *action.Builder[any, any], roles []string) *action.Builder[any, any] {
				return b.RequireAnyRole(roles...)
			})
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_auth", "feature-any"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.StringList(d.Name, func(b *action.Builder[any, any], features []string) *action.Builder[any, any] {
				return b.RequireAnyFeature(features...)
			})
		}),
	}
}
