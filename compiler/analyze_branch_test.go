package compiler_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
)

func TestUnifyBranchTypesPreservesSecretOnNonStrictMismatch(t *testing.T) {
	t.Parallel()
	result, err := compiler.UnifyBranchTypesInContext(
		compiler.TypeAnalysisContext{},
		compiler.Position{},
		"test branches",
		compiler.TypeDescriptor{Type: reflect.TypeFor[string](), ContainsSecret: true},
		compiler.TypeDescriptor{Type: reflect.TypeFor[int]()},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !result.ContainsSecret {
		t.Fatalf("UnifyBranchTypesInContext() = %#v, want ContainsSecret=true", result)
	}
}

func TestUnifyBranchTypesTreatsAnyAsUnknown(t *testing.T) {
	t.Parallel()
	result, err := compiler.UnifyBranchTypesInContext(
		compiler.TypeAnalysisContext{StrictTypes: true},
		compiler.Position{},
		"test branches",
		compiler.TypeDescriptor{Type: reflect.TypeFor[struct{ OK bool }]()},
		compiler.TypeDescriptor{Type: reflect.TypeFor[any]()},
	)
	if err != nil {
		t.Fatal(err)
	}
	if result.Type != nil {
		t.Fatalf("UnifyBranchTypesInContext() = %#v, want unknown result", result)
	}
}

func TestUnifyBranchTypesReportsActualBranchIndex(t *testing.T) {
	t.Parallel()
	_, err := compiler.UnifyBranchTypesInContext(
		compiler.TypeAnalysisContext{StrictTypes: true},
		compiler.Position{},
		"match branches",
		compiler.TypeDescriptor{Type: reflect.TypeFor[any]()},
		compiler.TypeDescriptor{Type: reflect.TypeFor[bool]()},
		compiler.TypeDescriptor{Type: reflect.TypeFor[string]()},
	)
	if err == nil || !strings.Contains(err.Error(), "match branches have incompatible types (branch 2 is bool, branch 3 is string)") {
		t.Fatalf("UnifyBranchTypesInContext() error = %v, want branch 2/branch 3 mismatch", err)
	}
}
