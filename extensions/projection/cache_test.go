package projection

import (
	"fmt"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func TestProjectionCachesBoundRetainedEntries(t *testing.T) {
	t.Parallel()

	cache := newProgramCache()
	for i := range maxCachedProjectionEntries + 8 {
		_, err := cache.compile(fmt.Sprintf("value: %d", i))
		ktest.RequireNoError(t, err)
	}
	ktest.RequireEqual(t, cache.entries.Len(), maxCachedProjectionEntries)

	root := map[string]any{"value": "available"}
	visibleNames := map[string]struct{}{"__root__": {}, "value": {}}
	rootBindings := map[string]struct{}{"value": {}}
	for i := range maxCachedProjectionEntries + 8 {
		_, safe := cache.rootViewSelection(fmt.Sprintf("value: .value, n: %d", i), visibleNames, nil, rootBindings, root)
		ktest.RequireCondition(t, safe, "root view selection %d was unexpectedly unsafe", i)
	}
	ktest.RequireEqual(t, cache.rootPathPlans.Len(), maxCachedProjectionEntries)
}

func TestProjectionProgramCacheIsStableAcrossDynamicInputKeys(t *testing.T) {
	t.Parallel()
	cache := newProgramCache()
	evaluator := newExprEvaluatorWithCache(cache)
	for i := range maxCachedProjectionEntries + 32 {
		input := map[string]any{
			fmt.Sprintf("dynamic_%d", i): i,
			"value":                      "ok",
		}
		got, err := evaluator(t.Context(), Request{Raw: "value: .value", Input: input})
		ktest.RequireNoError(t, err)
		output, ok := got.(map[string]any)
		ktest.RequireCondition(t, ok, "projection result type = %T", got)
		ktest.RequireEqual(t, output["value"], "ok")
	}
	ktest.RequireEqual(t, cache.entries.Len(), 1)
	ktest.RequireEqual(t, cache.rootPathPlans.Len(), 1)
}
