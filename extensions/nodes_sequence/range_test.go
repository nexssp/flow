package nodes_sequence

import (
	"math"
	"testing"

	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xtest/ktest"
)

func TestRangeActionReturnsExactlyCountConsecutiveValues(t *testing.T) {
	count := 5
	got, err := RangeAction.Do(t.Context(), RangeReq{Start: -2, Count: &count})
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, got, []int{-2, -1, 0, 1, 2})
}

func TestRangeActionDefaultsStartToZero(t *testing.T) {
	count := 3
	got, err := RangeAction.Do(t.Context(), RangeReq{Count: &count})
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, got, []int{0, 1, 2})
}

func TestRangeActionAllowsAnExplicitEmptySequence(t *testing.T) {
	count := 0
	got, err := RangeAction.Do(t.Context(), RangeReq{Count: &count})
	ktest.RequireNoError(t, err)
	ktest.RequireNotNil(t, got)
	ktest.RequireLen(t, got, 0)
}

func TestRangeActionAllowsTheMaximumCount(t *testing.T) {
	count := maxRangeCount
	got, err := RangeAction.Do(t.Context(), RangeReq{Count: &count})
	ktest.RequireNoError(t, err)
	ktest.RequireLen(t, got, maxRangeCount)
	ktest.RequireEqual(t, got[0], 0)
	ktest.RequireEqual(t, got[len(got)-1], maxRangeCount-1)
}

func TestRangeActionRejectsInvalidCountsAndOverflow(t *testing.T) {
	negative := -1
	overLimit := maxRangeCount + 1
	two := 2
	missing := (*int)(nil)
	for _, tc := range []struct {
		name string
		req  RangeReq
		want string
	}{
		{name: "missing count", req: RangeReq{Count: missing}, want: "count is required"},
		{name: "negative count", req: RangeReq{Count: &negative}, want: "zero or greater"},
		{name: "over limit", req: RangeReq{Count: &overLimit}, want: "exceeds limit of 100000"},
		{name: "integer overflow", req: RangeReq{Start: math.MaxInt, Count: &two}, want: "overflows int"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := RangeAction.Do(t.Context(), tc.req)
			ktest.RequireErrorKind(t, err, xerr.KindBadRequest)
			ktest.RequireErrorContains(t, err, tc.want)
		})
	}
}
