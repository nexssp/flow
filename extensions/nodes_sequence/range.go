package nodes_sequence

import (
	"context"
	"fmt"
	"math"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

const maxRangeCount = 100_000

// RangeReq describes a consecutive integer sequence. Count is a pointer so
// the action can distinguish an omitted count from an explicitly empty range.
type RangeReq struct {
	Start int  `json:"start,omitempty"`
	Count *int `json:"count" validate:"required"`
}

// RangeAction returns Count integers beginning at Start, with an exclusive
// upper bound. The output is bounded to keep callers from allocating an
// unbounded fan-out batch.
var RangeAction = action.New("sequence.range", func(_ context.Context, req RangeReq) ([]int, error) {
	if req.Count == nil {
		return nil, xerr.BadRequest("sequence.range: count is required")
	}
	count := *req.Count
	if count < 0 {
		return nil, xerr.BadRequest("sequence.range: count must be zero or greater")
	}
	if count > maxRangeCount {
		return nil, xerr.BadRequest(fmt.Sprintf("sequence.range: count %d exceeds limit of %d", count, maxRangeCount))
	}
	if count > 0 && req.Start > math.MaxInt-(count-1) {
		return nil, xerr.BadRequest("sequence.range: final value overflows int")
	}

	values := make([]int, count)
	for i := range values {
		values[i] = req.Start + i
	}
	return values, nil
}).Description("Generate a bounded list of consecutive integers").Tag("sequence", "range").Build()
