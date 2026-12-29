package runner

import (
	"context"
	"fmt"
	"reflect"

	exprruntime "github.com/expr-lang/expr/vm/runtime"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
)

const generatedProjectionBudgetKey = "__generated_projection_budget__"

type generatedProjectionBudgetError struct{}

func (generatedProjectionBudgetError) Error() string { return "memory budget exceeded" }

func (generatedProjectionBudgetError) FlowDiagnosticSuppressCause() bool { return true }

var errGeneratedProjectionBudget error = generatedProjectionBudgetError{}

// GeneratedProjectionBudget applies runner.Config.ExpressionMemoryBudget to one
// evaluation of a generated projection. Like expr's VM meter it counts created
// elements, not bytes, and is not a process memory limit.
type GeneratedProjectionBudget struct {
	limit uint
	used  uint
}

func newGeneratedProjectionBudget(ctx context.Context) *GeneratedProjectionBudget {
	return &GeneratedProjectionBudget{limit: compiler.ExpressionMemoryBudgetFromContext(ctx)}
}

// GeneratedProjectionMeter returns the evaluation's budget. An environment
// without one gets the default budget, never an unlimited one.
func GeneratedProjectionMeter(environment map[string]any) *GeneratedProjectionBudget {
	if budget, ok := environment[generatedProjectionBudgetKey].(*GeneratedProjectionBudget); ok {
		return budget
	}
	return &GeneratedProjectionBudget{limit: compiler.DefaultExpressionMemoryBudget}
}

func (b *GeneratedProjectionBudget) grow(size uint64) error {
	// used stays below limit, so the subtraction cannot underflow.
	if size >= uint64(b.limit-b.used) {
		return xerr.BadRequest("projection expression exceeded its configured memory budget", errGeneratedProjectionBudget)
	}
	b.used += uint(size)
	return nil
}

// Charge counts the elements of a collection that was just built.
func (b *GeneratedProjectionBudget) Charge(value any, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	reflected := reflect.ValueOf(value)
	if kind := reflected.Kind(); kind == reflect.Slice || kind == reflect.Array || kind == reflect.Map {
		if budgetErr := b.grow(uint64(reflected.Len())); budgetErr != nil { //nolint:gosec // G115: reflect.Value.Len returns a non-negative length.
			return nil, budgetErr
		}
	}
	return value, nil
}

// Range checks the size of min..max before allocating it.
func (b *GeneratedProjectionBudget) Range(left, right any) (result any, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = nil
			err = fmt.Errorf("operator \"..\" failed: %v", recovered)
		}
	}()
	minimum, maximum := exprruntime.ToInt(left), exprruntime.ToInt(right)
	if maximum < minimum {
		return []int{}, nil
	}
	// The unsigned difference is correct even where max-min overflows int.
	span := uint64(maximum) - uint64(minimum) //nolint:gosec // two's complement difference of max >= min
	if span >= uint64(b.limit) {
		return nil, b.grow(span)
	}
	if budgetErr := b.grow(span + 1); budgetErr != nil {
		return nil, budgetErr
	}
	return exprruntime.MakeRange(minimum, maximum), nil
}
