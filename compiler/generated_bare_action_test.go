package compiler

import (
	"context"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"
)

func TestValidateGeneratedBareActionOptionsRequiresClassifiedAdvisers(t *testing.T) {
	adviser := AtomAdviseFunc(func(*Atom, *action.Builder[any, any]) error { return nil })
	if err := ValidateGeneratedBareActionOptions([]CompileOption{WithAtomAdvisors(adviser)}, PreprocessContributions{}); err == nil || !strings.Contains(err.Error(), "unclassified atom advisers") {
		t.Fatalf("unclassified adviser validation error = %v", err)
	}

	options, err := BundleConfigChecked(Bundle{
		ID:         "custom-safe-bare-action",
		AtomAdvise: adviser,
		WrapPipeline: func(_ map[string]any, inner action.AnyAction) (action.AnyAction, error) {
			return inner, nil
		},
		PrecompiledBareActionSafe: true,
	})
	if err != nil {
		t.Fatalf("BundleConfigChecked: %v", err)
	}
	if err := ValidateGeneratedBareActionOptions(options, PreprocessContributions{}); err != nil {
		t.Fatalf("explicitly classified bundle validation error = %v", err)
	}
}

func TestValidateGeneratedBareActionOptionsRejectsPreprocessExtensions(t *testing.T) {
	base := []CompileOption{withGeneratedBareActionPolicy(nil)}
	adviser := AtomAdviseFunc(func(*Atom, *action.Builder[any, any]) error { return nil })
	wrapper := PipelineWrapFunc(func(_ map[string]any, inner action.AnyAction) (action.AnyAction, error) { return inner, nil })
	for _, test := range []struct {
		name          string
		contributions PreprocessContributions
		want          string
	}{
		{
			name:          "atom adviser",
			contributions: PreprocessContributions{CompileOpts: []CompileOption{WithAtomAdvisors(adviser)}},
			want:          "atom advisers contributed during preprocessing",
		},
		{
			name:          "pipeline wrapper",
			contributions: PreprocessContributions{CompileOpts: []CompileOption{WithPipelineWrappers(wrapper)}},
			want:          "pipeline wrappers contributed during preprocessing",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := ValidateGeneratedBareActionOptions(base, test.contributions); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("validation error = %v, want substring %q", err, test.want)
			}
		})
	}
	if err := ValidateGeneratedBareActionOptions(base, PreprocessContributions{
		Primaries:                 []PrimaryExtension{nil},
		PrecompiledBareActionSafe: true,
	}); err != nil {
		t.Fatalf("classified inert parser primary validation error = %v", err)
	}
	if err := ValidateGeneratedBareActionOptions(base, PreprocessContributions{
		Primaries: []PrimaryExtension{nil},
	}); err != nil {
		t.Fatalf("unused parser primary validation error = %v", err)
	}
	if err := ValidateGeneratedBareActionOptions(base, PreprocessContributions{
		CompileOpts: []CompileOption{WithPrecompiledSafeAtomAdvisors(adviser)},
	}); err != nil {
		t.Fatalf("explicitly safe preprocessing adviser validation error = %v", err)
	}
	if err := ValidateGeneratedBareActionOptions(base, PreprocessContributions{
		CompileOpts: []CompileOption{WithPrecompiledSafeAtomAdvisors(adviser), WithAtomAdvisors(adviser)},
	}); err == nil || !strings.Contains(err.Error(), "atom advisers contributed during preprocessing") {
		t.Fatalf("mixed safe and unclassified preprocessing adviser error = %v, want rejection", err)
	}
}

func TestWrapGeneratedProgramAppliesConfiguredWrappersToStaticGraph(t *testing.T) {
	program := action.New("generated.base", func(_ context.Context, input any) (any, error) { return input, nil }).Build()
	calls := 0
	wrapped, err := WrapGeneratedProgram(program, nil, WithPipelineWrappers(func(_ map[string]any, inner action.AnyAction) (action.AnyAction, error) {
		calls++
		return action.New("generated.wrapper", func(ctx context.Context, input any) (any, error) {
			return action.InvokeAny(ctx, inner, input)
		}).Build(), nil
	}))
	if err != nil {
		t.Fatalf("WrapGeneratedProgram: %v", err)
	}
	if calls != 1 || wrapped == nil || wrapped == program {
		t.Fatalf("wrapper calls = %d, wrapped = %T, want one applied wrapper", calls, wrapped)
	}
}
