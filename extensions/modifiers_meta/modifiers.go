package modifiers_meta

import (
	"fmt"
	"strings"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

func Modifiers() []compiler.Modifier {
	return []compiler.Modifier{
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_meta", "name"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.String(d.Name, (*action.Builder[any, any]).Name)
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_meta", "desc"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.String(d.Name, (*action.Builder[any, any]).Description)
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_meta", "description"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.String(d.Name, (*action.Builder[any, any]).Description)
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_meta", "example"), func(_ compiler.ModifierDescriptor) compiler.Modifier {
			return exampleModifier()
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_meta", "status"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Int(d.Name, (*action.Builder[any, any]).SuccessStatus)
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_meta", "tag"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.StringList(d.Name, func(b *action.Builder[any, any], tags []string) *action.Builder[any, any] {
				return b.Tag(tags...)
			})
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_meta", "scope"), func(_ compiler.ModifierDescriptor) compiler.Modifier {
			return scopeModifier()
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_meta", "read_only"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Flag(d.Name, func(b *action.Builder[any, any]) *action.Builder[any, any] {
				return b.Tag("read_only")
			})
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_meta", "audit"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Flag(d.Name, func(b *action.Builder[any, any]) *action.Builder[any, any] {
				return b.Tag("audit")
			})
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_meta", "debug"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Flag(d.Name, func(b *action.Builder[any, any]) *action.Builder[any, any] {
				return b.Tag("debug")
			})
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_meta", "deprecated"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Flag(d.Name, func(b *action.Builder[any, any]) *action.Builder[any, any] {
				return b.Tag("deprecated")
			})
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_meta", "strict"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Flag(d.Name, func(b *action.Builder[any, any]) *action.Builder[any, any] { return b })
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_meta", "lenient"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Flag(d.Name, func(b *action.Builder[any, any]) *action.Builder[any, any] { return b })
		}),
	}
}

func scopeModifier() compiler.Modifier {
	apply := func(b *action.Builder[any, any], value string) error {
		if err := compiler.ValidateModifierDescriptorValue("scope", value); err != nil {
			return err
		}
		switch strings.ToLower(value) {
		case "public":
			b.Public()
		case "internal":
			b.Internal()
		case "system":
			b.System()
		}
		return nil
	}
	return compiler.Modifier{
		Name:      "scope",
		ValueKind: compiler.ModifierKindString,
		Apply:     apply,
		ApplyNative: func(b *action.Builder[any, any], value any) error {
			s, ok := value.(string)
			if !ok {
				return fmt.Errorf("expected string scope, got %T", value)
			}
			return apply(b, s)
		},
	}
}
