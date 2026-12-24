package projection_test

import (
	"reflect"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestProjectionTypedInputBindingSpread(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.Bundles())
	ktest.RequireNoError(t, err)
	source := `@schema Inner {
  task string
}
@schema Request {
  request Inner
  name string
}
@pipeline probe(request: !Request)
  { ...request }
@end
pipeline.probe(name: "x", request: { task: "t" })
`
	execution, err := runner.Execute(t.Context(), cfg, source, "typed_input_spread.nflow", nil)
	ktest.RequireNoError(t, err)
	want := map[string]any{"name": "x", "request": map[string]any{"task": "t"}}
	if !reflect.DeepEqual(execution.Output, want) {
		t.Fatalf("output = %#v, want %#v", execution.Output, want)
	}
}
