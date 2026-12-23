package selftest_test

import (
	"github.com/nexssp/flow/cli/selftest"
	"github.com/nexssp/flow/native"
)

func init() {
	selftest.SetDefaultBundlesFactory(native.SelftestBundles)
}
