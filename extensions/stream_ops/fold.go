package stream_ops

import (
	"context"
	"iter"
	"reflect"
	"strings"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/stream"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
)

// FoldConfig configures stream.fold. Expression is evaluated once per input
// item with the current accumulator available as acc and the input as item.
type FoldConfig struct {
	Initial    any    `json:"initial"`
	Expression string `json:"expression"`
}

// Fold consumes the complete stream and emits one accumulated value. Its
// expression is compiled once when the operator is built; evaluation remains
// streaming and retains only the accumulator.
func Fold(cfg FoldConfig) action.StreamOp[any, any] {
	initial, program, err := compileFold(cfg)
	if err != nil {
		return foldError(err)
	}
	return foldStreamOp(context.Background(), initial, program)
}

func compileFold(cfg FoldConfig) (any, *vm.Program, error) {
	expression := strings.TrimSpace(cfg.Expression)
	if expression == "" {
		return nil, nil, xerr.Validation("stream.fold: expression is required")
	}

	program, err := compiler.CompileExpression(expression, expr.AllowUndefinedVariables())
	if err != nil {
		return nil, nil, xerr.Validation("stream.fold: invalid expression: " + err.Error())
	}
	return cfg.Initial, program, nil
}

func foldStreamOp(ctx context.Context, initial any, program *vm.Program) action.StreamOp[any, any] {
	return stream.Reduce[any, any](initial, func(acc, item any) (any, error) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return acc, ctxErr
		}
		result, runErr := compiler.RunExpression(ctx, program, map[string]any{
			"acc":  acc,
			"item": item,
		})
		if runErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return acc, ctxErr
			}
			return acc, xerr.BadRequest("stream.fold: expression evaluation failed: " + runErr.Error())
		}
		return result, nil
	})
}

func foldNamedOperator() action.NamedOperator {
	return action.NamedOperator{
		Name:       "stream.fold",
		InType:     reflect.TypeFor[any](),
		OutType:    reflect.TypeFor[any](),
		ConfigType: reflect.TypeFor[FoldConfig](),
		Build: func(raw any) (action.StreamOperator, error) {
			cfg, err := decodeOperatorConfig[FoldConfig]("stream.fold", raw)
			if err != nil {
				return nil, err
			}
			initial, program, foldErr := compileFold(cfg)
			return compiler.StreamOperatorBuilder{
				OperatorName: "stream.fold",
				Bind: func(ctx context.Context) action.StreamOperator {
					var operation action.StreamOp[any, any]
					if foldErr != nil {
						operation = foldError(foldErr)
					} else {
						operation = foldStreamOp(ctx, initial, program)
					}
					return action.NewTypedStreamOperator("stream.fold", operation)
				},
			}, nil
		},
	}
}

func foldError(err error) action.StreamOp[any, any] {
	return func(iter.Seq2[any, error]) iter.Seq2[any, error] {
		return func(yield func(any, error) bool) {
			yield(nil, err)
		}
	}
}
