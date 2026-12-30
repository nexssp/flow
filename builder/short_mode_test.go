package builder

import "testing"

// skipSlowBuilderTestInShort keeps the cached developer loop focused while
// the full suite continues to exercise real standalone builds.
func skipSlowBuilderTestInShort(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("slow standalone build; run task test:nocache for full coverage")
	}
}
