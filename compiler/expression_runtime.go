package compiler

import (
	"context"
	"errors"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
)

var expressionMemoryBudgetKey = xctx.NewKey[uint]("flow.expression.memory_budget")

// sagaJournalKey carries the host saga journal bound by the runner
// for one execution. The key lives in the compiler — the shared
// mechanism layer — so the saga syntax extension can resolve the
// journal without importing the runner (which would cycle: runner
// tests import the syntax extension). Nil means sagas run
// in-memory only.
var sagaJournalKey = xctx.NewKey[action.SagaJournal]("flow.saga.journal")

// WithSagaJournal binds the host saga journal for one execution.
// A nil journal is a no-op: sagas keep their in-memory behavior.
func WithSagaJournal(ctx context.Context, journal action.SagaJournal) context.Context {
	if journal == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return sagaJournalKey.With(ctx, journal)
}

// SagaJournalFromContext returns the saga journal bound for this
// execution, or nil when the host configured none.
func SagaJournalFromContext(ctx context.Context) action.SagaJournal {
	if ctx == nil {
		return nil
	}
	journal, _ := sagaJournalKey.From(ctx)
	return journal
}

// DefaultExpressionMemoryBudget is Flow's per-VM estimated-allocation limit.
// It exceeds expr's default to allow representative string reductions; it is
// not a byte-accurate or general heap limit.
const DefaultExpressionMemoryBudget uint = 1_500_000

// WithExpressionMemoryBudget sets expr-lang's per-VM estimated-allocation
// budget. Zero selects Flow's DefaultExpressionMemoryBudget.
func WithExpressionMemoryBudget(ctx context.Context, budget uint) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return expressionMemoryBudgetKey.With(ctx, budget)
}

// ExpressionMemoryBudgetFromContext returns the configured per-VM budget, or
// Flow's DefaultExpressionMemoryBudget when the context has no nonzero override.
func ExpressionMemoryBudgetFromContext(ctx context.Context) uint {
	if ctx == nil {
		return DefaultExpressionMemoryBudget
	}
	budget, ok := expressionMemoryBudgetKey.From(ctx)
	if !ok || budget == 0 {
		return DefaultExpressionMemoryBudget
	}
	return budget
}

// RunExpression evaluates one compiled expr-lang program with the budget
// carried by ctx. The budget counts estimated allocations; it is not bytes or
// a total-workflow heap limit.
func RunExpression(ctx context.Context, program *vm.Program, environment any) (any, error) {
	if program == nil {
		return nil, errors.New("expression program is unavailable")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	runner := vm.VM{MemoryBudget: ExpressionMemoryBudgetFromContext(ctx)}
	return runner.Run(program, environment)
}

// ExpressionProgram is a compiled, source-local expression that can be evaluated
// against one input value. Extensions may implement it to bind compile-time
// functions without installing process-global expression functions.
type ExpressionProgram interface {
	Evaluate(context.Context, any) (any, error)
	EvaluateEnvironment(context.Context, map[string]any) (any, error)
}

// ExpressionCompiler compiles Flow expressions using one prepared source's
// declarations. The source and position are supplied by the caller; implementations
// must not retain request input or mutate shared registries.
type ExpressionCompiler interface {
	Compile(source string, position Position) (ExpressionProgram, error)
}

const expressionCompilerMetaKey = "compiler.expression.compiler"

// SetExpressionCompiler stores a source-local expression compiler in metadata.
// Extensions use this when other runtime facilities (such as post-run assertions)
// need the same compile-time bindings after the source has been prepared.
func SetExpressionCompiler(meta map[string]any, expressionCompiler ExpressionCompiler) {
	if meta == nil {
		return
	}
	if expressionCompiler == nil {
		delete(meta, expressionCompilerMetaKey)
		return
	}
	meta[expressionCompilerMetaKey] = expressionCompiler
}

// ExpressionCompilerFromMeta returns the expression compiler stored for one
// prepared source, or nil when that source has no expression extensions.
func ExpressionCompilerFromMeta(meta map[string]any) ExpressionCompiler {
	if meta == nil {
		return nil
	}
	expressionCompiler, _ := meta[expressionCompilerMetaKey].(ExpressionCompiler)
	return expressionCompiler
}

// CompileRuntimeExpression applies Flow's dotted-input syntax and compiles with
// the source-local extension when one is available. The default compiler uses
// expr-lang with undefined input fields allowed, matching projection semantics.
func CompileRuntimeExpression(source string, position Position, expressionCompiler ExpressionCompiler) (ExpressionProgram, error) {
	return CompileRuntimeExpressionWithRoots(source, position, expressionCompiler, nil)
}

// CompileRuntimeExpressionWithRoots preserves current-payload paths when their
// first field collides with a named typed pipeline input.
func CompileRuntimeExpressionWithRoots(
	source string,
	position Position,
	expressionCompiler ExpressionCompiler,
	pipelineInputRoots map[string]struct{},
) (ExpressionProgram, error) {
	rewritten, err := RewriteInterpolatedStrings(source)
	if err != nil {
		return nil, SourceError(position, "%v", err)
	}
	clean := PreprocessDotsWithRoots(rewritten, pipelineInputRoots)
	if expressionCompiler != nil {
		program, compileErr := expressionCompiler.Compile(clean, position)
		if compileErr != nil {
			return nil, SourceError(position, "%v", compileErr)
		}
		if program == nil {
			return nil, SourceError(position, "expression compiler returned a nil program")
		}
		return program, nil
	}
	program, err := CompileExpression(clean, expr.AllowUndefinedVariables())
	if err != nil {
		return nil, SourceError(position, "%v", err)
	}
	return runtimeExpressionProgram{program: program}, nil
}

type runtimeExpressionProgram struct {
	program *vm.Program
}

func (p runtimeExpressionProgram) Evaluate(ctx context.Context, input any) (any, error) {
	return p.EvaluateEnvironment(ctx, BuildEnv(input))
}

func (p runtimeExpressionProgram) EvaluateEnvironment(ctx context.Context, environment map[string]any) (any, error) {
	if p.program == nil {
		return nil, errors.New("expression program is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env := MergeSymbolNamespaces(ctx, environment)
	return RunExpression(ctx, p.program, env)
}

// CompileExpression compiles one runtime expression using this build's
// source-local expression compiler, falling back to Flow's default rules.
func (b *BuildContext) CompileExpression(source string, position Position) (ExpressionProgram, error) {
	if b == nil {
		return CompileRuntimeExpression(source, position, nil)
	}
	return CompileRuntimeExpressionWithRoots(source, position, b.ExpressionCompiler, b.PipelineInputRoots)
}
