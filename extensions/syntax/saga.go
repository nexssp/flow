package syntax

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
)

const (
	sagaKeyword        = "saga"
	compensateModifier = "compensate"
)

// sagaKeywordPrimary parses:
//
//	saga {
//	  charge(amount: .amount) :compensate refund(id: .),
//	  book(flight: .flight)   :compensate cancel(booking: .)
//	}
//
// Each step is a full expression (usually one action call with its
// own modifiers). A step may be followed by ":compensate <expr>",
// which registers the compensation action for that step; the
// compensation expression is parsed as a complete expression, so it
// carries its own arguments and modifiers. Steps run in declaration
// order on the kernel saga engine; on the first step failure the
// compensations of the steps that already succeeded run in reverse
// order. Steps are separated by commas (a trailing comma before '}'
// is allowed). See SagaExpr.Build for journaling and error semantics.
type sagaKeywordPrimary struct{}

func (sagaKeywordPrimary) Name() string    { return "saga" }
func (sagaKeywordPrimary) Keyword() string { return sagaKeyword }

func (sagaKeywordPrimary) Parse(p *compiler.Parser) (compiler.Expr, error) {
	p.Advance() // consume "saga"
	if p.Current().Type != compiler.TokLBrace {
		return nil, p.Fail(p.Current().Line, "expected '{' after saga")
	}
	p.Advance()
	if p.Current().Type == compiler.TokRBrace {
		return nil, p.Fail(p.Current().Line, "saga block must contain at least one step")
	}
	var steps []sagaStep
	for {
		stepExpr, err := p.ParseExpr(0)
		if err != nil {
			return nil, err
		}
		step := sagaStep{do: stepExpr}
		// The core parser consumes ":compensate" as an ordinary
		// modifier on the step (atom modifier list or DecoratedExpr).
		// Detect that marker, strip it, and parse the compensation
		// expression that follows. A second marker — on the step or
		// on the compensation itself — is a descriptive error.
		if takeSagaCompensateMarker(stepExpr) {
			undoExpr, err := p.ParseExpr(0)
			if err != nil {
				return nil, fmt.Errorf("saga :compensate: %w", err)
			}
			if takeSagaCompensateMarker(undoExpr) {
				return nil, p.Fail(p.Current().Line, "saga step %s: duplicate :compensate; a step declares at most one compensation", describeSagaStep(stepExpr))
			}
			step.undo = undoExpr
		}
		steps = append(steps, step)
		//nolint:exhaustive // any other token is a syntax error below; the default case handles the full token set.
		switch p.Current().Type {
		case compiler.TokComma:
			p.Advance()
			if p.Current().Type == compiler.TokRBrace {
				p.Advance()
				return &SagaExpr{steps: steps}, nil
			}
		case compiler.TokRBrace:
			p.Advance()
			return &SagaExpr{steps: steps}, nil
		case compiler.TokEOF:
			return nil, p.Fail(p.Current().Line, "unterminated saga block: expected '}'")
		default:
			return nil, p.Fail(p.Current().Line, "expected ',' or '}' after saga step %s (steps are separated by commas)", describeSagaStep(stepExpr))
		}
	}
}

func describeSagaStep(expr compiler.Expr) string {
	if atom, ok := expr.(*compiler.Atom); ok && atom.Name != "" {
		return fmt.Sprintf("%q", atom.Name)
	}
	return "expression"
}

// takeSagaCompensateMarker reports whether expr carries the
// ":compensate" marker the core parser recorded as an ordinary
// modifier, and removes it so the saga builder never tries to
// apply it as a builder modifier. The marker is the LAST modifier
// in declaration order on atoms (parseAtomSuffix appends in
// order); on DecoratedExpr it is likewise last. A "compensate"
// value form (":compensate=x") is not the saga marker and is left
// untouched for normal validation to reject.
func takeSagaCompensateMarker(expr compiler.Expr) bool {
	switch node := expr.(type) {
	case *compiler.Atom:
		if len(node.Modifiers) > 0 && node.Modifiers[len(node.Modifiers)-1] == compensateModifier {
			node.Modifiers = node.Modifiers[:len(node.Modifiers)-1]
			if len(node.ModifierValues) > 0 {
				node.ModifierValues = node.ModifierValues[:len(node.ModifierValues)-1]
			}
			if len(node.ModifierSources) > 0 {
				node.ModifierSources = node.ModifierSources[:len(node.ModifierSources)-1]
			}
			return true
		}
	case *compiler.DecoratedExpr:
		if len(node.Modifiers) > 0 && node.Modifiers[len(node.Modifiers)-1] == compensateModifier {
			node.Modifiers = node.Modifiers[:len(node.Modifiers)-1]
			if len(node.ModifierValues) > 0 {
				node.ModifierValues = node.ModifierValues[:len(node.ModifierValues)-1]
			}
			return true
		}
	}
	return false
}

type sagaStep struct {
	do   compiler.Expr
	undo compiler.Expr // nil when the step declares no :compensate
}

// SagaExpr is a declared saga: an ordered list of steps, each with
// an optional compensation. It builds to one action backed by the
// kernel saga engine.
type SagaExpr struct {
	steps []sagaStep
}

func (*SagaExpr) Node() {}
func (e *SagaExpr) Children() []compiler.Expr {
	children := make([]compiler.Expr, 0, len(e.steps)*2)
	for _, step := range e.steps {
		children = append(children, step.do)
		if step.undo != nil {
			children = append(children, step.undo)
		}
	}
	return children
}

func (e *SagaExpr) DescribeActionGraph() compiler.ActionGraphDescription {
	labels := make([]string, len(e.steps))
	for i, step := range e.steps {
		labels[i] = describeSagaStep(step.do)
	}
	return compiler.ActionGraphDescription{
		Kind:        sagaKeyword,
		Name:        sagaKeyword,
		Form:        compiler.ActionGraphParallel,
		ChildLabels: labels,
	}
}

func (e *SagaExpr) Analyze(resolver compiler.CapabilityResolver) error {
	for _, step := range e.steps {
		if err := step.do.Analyze(resolver); err != nil {
			return err
		}
		if step.undo != nil {
			if err := step.undo.Analyze(resolver); err != nil {
				return err
			}
		}
	}
	return nil
}

// Build compiles the saga to a single action backed by the kernel
// saga engine. Semantics, all inherited from the kernel engine:
//
//   - Steps run in declaration order against the saga input.
//   - On the first step failure, compensations of already-succeeded
//     steps run in reverse order, each with its own timeout
//     (kernel DefaultSagaCompensationTimeout). A step that declared
//     no :compensate cannot be rolled back and is reported as such.
//   - The returned error names the failing step; compensation
//     failures are listed distinctly and never swallowed.
//   - When the execution context carries a saga journal (bound by
//     the runner from PolicyServices.SagaJournal) and an execution
//     ID, progress is journaled and a later call with the same
//     execution ID resumes after the completed steps. Without a
//     journal the saga still runs, in-memory only.
//
// The saga result value is the last step's output; the full
// SagaResult audit trail stays in the kernel result, surfaced
// through the error text on failure.
func (e *SagaExpr) Build(ctx context.Context, bCtx *compiler.BuildContext) (action.AnyAction, error) {
	// The step list is prebuilt once at compile time; the saga itself
	// is constructed fresh per execution inside the handler below.
	// Sharing one SagaBuilder across calls would race on its journal
	// field and could write one host's saga events into another
	// host's journal (or drop them when the journal is nil).
	var steps []action.SagaStep[any, any]
	var children []action.IntrospectionChild
	if bCtx.Introspect {
		children = make([]action.IntrospectionChild, 0, len(e.steps)*2)
	}
	nameCounts := make(map[string]int)
	for i, step := range e.steps {
		name := fmt.Sprintf("step%d", i+1)
		if atom, ok := step.do.(*compiler.Atom); ok && atom.Name != "" {
			name = atom.Name
		}
		// Duplicate action names (e.g. two runtime.noop steps) would
		// be indistinguishable in failure messages and introspection
		// labels; disambiguate with the 1-based step position. Kernel
		// journal replay keys by StepIndex and cross-checks the name,
		// so unique labels keep resume unambiguous.
		nameCounts[name]++
		if nameCounts[name] > 1 {
			name = fmt.Sprintf("%s#%d", name, i+1)
		}
		doAction, err := step.do.Build(ctx, bCtx)
		if err != nil {
			return nil, fmt.Errorf("saga step %q: %w", name, err)
		}
		var undoFn func(context.Context, any) error
		if step.undo != nil {
			undoAction, err := step.undo.Build(ctx, bCtx)
			if err != nil {
				return nil, fmt.Errorf("saga step %q :compensate: %w", name, err)
			}
			undoFn = func(undoCtx context.Context, req any) error {
				_, undoErr := action.InvokeAny(undoCtx, undoAction, req)
				return undoErr
			}
			if bCtx.Introspect {
				children = append(children, action.IntrospectionChild{
					Node: undoAction, Relation: compiler.IntrospectionKindBranch, Role: "compensate", Label: name,
				})
			}
		}
		steps = append(steps, action.SagaStep[any, any]{
			Name: name,
			Do: func(callCtx context.Context, req any) (any, error) {
				return action.InvokeAny(callCtx, doAction, req)
			},
			Undo: undoFn,
		})
		if bCtx.Introspect {
			children = append(children, action.IntrospectionChild{
				Node: doAction, Relation: compiler.IntrospectionKindBranch, Role: "step", Label: name,
			})
		}
	}
	program := action.New(sagaKeyword, func(callCtx context.Context, req any) (any, error) {
		// Fresh builder per execution: the journal is per-call state
		// resolved from this call's context, never shared mutable
		// compile-time state.
		builder := action.NewSaga[any, any](sagaKeyword).
			Journal(compiler.SagaJournalFromContext(callCtx))
		for _, step := range steps {
			builder.AddStep(step.Name, step.Do, step.Undo)
		}
		saga := builder.Build()
		result, err := saga.Do(callCtx, req)
		if err != nil {
			return nil, sagaFailureError(result, err, steps)
		}
		return result.Output, nil
	}).Build()
	return compiler.TrackActionComposition(bCtx, program, action.IntrospectionComposition{
		Kind: sagaKeyword, Children: children,
	}), nil
}

// sagaFailureError renders a descriptive saga failure: the failing
// step and its error first, then the rollback outcome, then any
// compensation failures as their own list, and any completed step
// that declared no :compensate (the kernel reports those only as a
// bare uncompensated flag, so they are named here from the step list).
// Nothing is silent. The step error stays wrapped with %w and is NOT
// reclassified: a step failing with xerr.Unavailable/Timeout/etc.
// keeps its kind for HTTP mapping, alerting and retry decisions.
func sagaFailureError(result action.SagaResult[any], err error, steps []action.SagaStep[any, any]) error {
	var b strings.Builder
	failed := ""
	// Hoisted once: AllSteps is used for both the failing-step scan
	// and the uncompensated-step naming below.
	results := result.AllSteps()
	for _, step := range results {
		if !step.Success && !step.Skipped {
			failed = step.Step
			break
		}
	}
	// The step error itself is appended once at the end via %w, so it
	// is deliberately not formatted into the prefix here: printing it
	// twice would duplicate the message on every saga failure.
	if failed != "" {
		fmt.Fprintf(&b, "saga step %q failed", failed)
	} else {
		b.WriteString("saga failed")
	}
	if result.RolledBack {
		b.WriteString("; rolled back completed steps")
	}
	if len(result.CompensationErrors) > 0 {
		fmt.Fprintf(&b, "; compensation failures: %s", strings.Join(result.CompensationErrors, "; "))
	}
	// Name completed steps that had no compensation to roll back.
	// A step at index i completed when result step i succeeded;
	// steps after the failure never ran and are not listed.
	for i, step := range steps {
		if step.Undo != nil {
			continue
		}
		if i < len(results) && results[i].Success && !results[i].Skipped {
			fmt.Fprintf(&b, "; step %q completed without :compensate and could not be rolled back", step.Name)
		}
	}
	return fmt.Errorf("%s: %w", b.String(), err)
}

// compensateModifierRegistration registers :compensate as a rejecting
// modifier. Inside a saga block the sagaKeywordPrimary strips the
// marker (and parses the following action expression) before modifier
// application runs, so this registration never fires there. Anywhere
// else it turns a misplaced :compensate into a descriptive compile
// error instead of an "unknown modifier" or, worse, a silently
// dropped compensation. The generated runner rejects the same
// misplacement in its modifier switch; the precompiled builder
// rejects it through compiler.ValidateModifierDescriptorValue.
func compensateModifierRegistration() compiler.Modifier {
	return compiler.DescriptorModifier(
		compiler.MustModifierDescriptor(ID, compensateModifier),
		func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Modifier{
				Name:      d.Name,
				ValueKind: compiler.ModifierKindString,
				Apply: func(_ *action.Builder[any, any], _ string) error {
					return errCompensateOutsideSaga
				},
			}
		},
	)
}

var errCompensateOutsideSaga = errors.New(":compensate is only valid inside a saga { ... } block as :compensate <action>")
