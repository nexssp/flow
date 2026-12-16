package compiler

import (
	"reflect"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler/contracts"
)

func TestValidateBundleRequiresIdentityAndLibraries(t *testing.T) {
	t.Parallel()

	if err := ValidateBundle(Bundle{}); err == nil {
		t.Fatal("expected missing bundle ID error")
	}
	if err := ValidateBundle(Bundle{ID: "example"}); err != nil {
		t.Fatalf("syntax-only bundle should be valid: %v", err)
	}
	if err := ValidateBundle(Bundle{ID: "example", Libraries: []action.Library{{Name: "x"}, {Name: "x"}}}); err == nil {
		t.Fatal("expected duplicate library error")
	}
}

func TestValidateBundleAllowsMultipleLibraries(t *testing.T) {
	t.Parallel()

	err := ValidateBundle(Bundle{
		ID: "nexss.ai",
		Libraries: []action.Library{
			{Name: "ai.prompt"},
			{Name: "ai.agent"},
		},
	})
	if err != nil {
		t.Fatalf("multiple libraries should be valid: %v", err)
	}
}

func TestValidateBundleValidatesTypedServiceSlotDeclarations(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		bundle Bundle
		want   string
	}{
		{
			name:   "invalid required slot name",
			bundle: Bundle{ID: "example", RequiredServiceTypes: map[string]reflect.Type{"Invalid.slot": reflect.TypeFor[int]()}},
			want:   "invalid required service slot name",
		},
		{
			name:   "nil required type",
			bundle: Bundle{ID: "example", RequiredServiceTypes: map[string]reflect.Type{"test.store": nil}},
			want:   "nil Go type for required service slot",
		},
		{
			name: "provider type for unprovided slot",
			bundle: Bundle{ID: "example", ServiceProviders: []contracts.ServiceProvider{{
				ID: "test.provider", Provides: []string{"test.store"},
				SlotTypes: map[string]reflect.Type{"test.other": reflect.TypeFor[int]()},
			}}},
			want: "does not provide",
		},
		{
			name: "nil provider slot type",
			bundle: Bundle{ID: "example", ServiceProviders: []contracts.ServiceProvider{{
				ID: "test.provider", Provides: []string{"test.store"},
				SlotTypes: map[string]reflect.Type{"test.store": nil},
			}}},
			want: "nil Go type for slot",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateBundle(tt.bundle)
			ktest.RequireErrorContains(t, err, tt.want)
			ktest.RequireErrorKind(t, err, xerr.KindValidation)
		})
	}
}
