package selftest

import (
	"errors"
	"strings"

	"github.com/nexssp/kernel/xerr"
)

const goActionInProcessSkipReason = "in-process self-test cannot execute generated Go actions; source-run and nflow build integration tests cover runtime"

type skippableError interface {
	SelfTestSkipReason() string
}

func selfTestSkipReason(err error) string {
	var skippable skippableError
	if errors.As(err, &skippable) {
		return skippable.SelfTestSkipReason()
	}
	if xerr.KindFrom(err) == xerr.KindUnavailable &&
		strings.Contains(err.Error(), "Go action") &&
		strings.Contains(err.Error(), "runs only in an executable built with nflow build") {
		return goActionInProcessSkipReason
	}
	return ""
}
