package runner_test

import (
	"testing"

	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestStrictValidationSurvivesAtomAdvisers(t *testing.T) {
	cfg, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}

	tests := []struct {
		name      string
		source    string
		wantError xerr.Kind
	}{
		{
			name:      "global strict",
			source:    "@config:strict=true\nschema.validate ( name: \"\" )",
			wantError: xerr.KindValidation,
		},
		{
			name:      "atom strict",
			source:    "schema.validate:strict ( name: \"\" )",
			wantError: xerr.KindValidation,
		},
		{
			name:      "lenient overrides global strict",
			source:    "@config:strict=true\nschema.validate:lenient ( name: \"\" )",
			wantError: xerr.KindBadRequest,
		},
		{
			name:      "unmarked action remains lenient",
			source:    "schema.validate ( name: \"\" )",
			wantError: xerr.KindBadRequest,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := runner.Execute(t.Context(), cfg, test.source, "strict-validation.nflow", nil)
			if err == nil {
				t.Fatal("Execute() succeeded; want a validation or action error")
			}
			if got := xerr.KindFrom(err); got != test.wantError {
				t.Fatalf("Execute() error kind = %s, want %s (error: %v)", got, test.wantError, err)
			}
		})
	}
}
