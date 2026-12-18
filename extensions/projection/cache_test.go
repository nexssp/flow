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
	ktest.RequireEqual(t, cache.entryCount.Load(), int64(maxCachedProjectionEntries))

	root := map[string]any{"value": "available"}
	visibleNames := map[string]struct{}{"__root__": {}, "value": {}}
	rootBindings := map[string]struct{}{"value": {}}
	for i := range maxCachedProjectionEntries + 8 {
		_, safe := cache.rootViewSelection("value: .value", visibleNames, nil, rootBindings, root, fmt.Sprintf("program-%d", i))
		ktest.RequireCondition(t, safe, "root view selection %d was unexpectedly unsafe", i)
	}
	ktest.RequireEqual(t, cache.rootPathPlanCount.Load(), int64(maxCachedProjectionEntries))
}
