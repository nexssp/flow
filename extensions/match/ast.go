package match

import (
	"context"
	"maps"
	"strconv"
	"strings"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
)

const defaultLabel = "default"

type Case struct {
	Condition string
	IsDefault bool
	Body      compiler.Expr
}

type Expr struct {
	Subject string
	Cases   []Case
	Pos     compiler.Position
}

func (*Expr) Node() {}

func (m *Expr) Children() []compiler.Expr {
	children := make([]compiler.Expr, len(m.Cases))
	for i := range m.Cases {
		children[i] = m.Cases[i].Body
	}
	return children
}

// RewriteCompileTimeExpressions updates the subject and case predicates used by analysis and execution.
func (m *Expr) RewriteCompileTimeExpressions(rewrite func(string, compiler.Position) (string, error)) error {
	if m.Subject != "" {
		subject, err := rewrite(m.Subject, m.Pos)
		if err != nil {
			return err
		}
		m.Subject = subject
	}
	for i := range m.Cases {
		if m.Cases[i].IsDefault {
			continue
		}
		condition, err := rewrite(m.Cases[i].Condition, m.Pos)
		if err != nil {
			return err
		}
		m.Cases[i].Condition = condition
	}
	return nil
}

func (m *Expr) DescribeActionGraph() compiler.ActionGraphDescription {
	labels := make([]string, len(m.Cases))
	for i, current := range m.Cases {
		labels[i] = "case " + strconv.Itoa(i+1)
		if current.IsDefault {
			labels[i] = defaultLabel
		}
	}
	return compiler.ActionGraphDescription{
		Kind:        ID,
		Name:        "match.evaluate",
		Form:        compiler.ActionGraphChoice,
		ChildLabels: labels,
	}
}

func (m *Expr) Analyze(resolver compiler.CapabilityResolver) error {
	for i := range m.Cases {
		if err := m.Cases[i].Body.Analyze(resolver); err != nil {
			return err
		}
	}
	return nil
}

func (m *Expr) AnalyzeTypes(ctx compiler.TypeAnalysisContext) (compiler.TypeDescriptor, error) {
	outputs := make([]compiler.TypeDescriptor, 0, len(m.Cases)+1)
	hasDefault := false
	subjectType := ctx.Input
	if m.Subject != "" && ctx.CheckExpression != nil {
		var err error
		subjectType, err = ctx.CheckExpression(m.Subject, ctx, m.Pos)
		if err != nil {
			return compiler.TypeDescriptor{}, err
		}
	}
	for i := range m.Cases {
		current := m.Cases[i]
		if !current.IsDefault && ctx.CheckExpression != nil {
			conditionContext := ctx
			if m.Subject != "" {
				conditionContext.Bindings = maps.Clone(ctx.Bindings)
				if conditionContext.Bindings == nil {
					conditionContext.Bindings = make(map[string]compiler.TypeDescriptor)
				}
				conditionContext.Bindings["__match_subject__"] = subjectType
			}
			condition := matchConditionExpression(m.Subject, current.Condition)
			if _, err := ctx.CheckExpression(condition, conditionContext, m.Pos); err != nil {
				return compiler.TypeDescriptor{}, err
			}
		}
		branchOutput, err := compiler.AnalyzeTypedExpression(ctx, current.Body)
		if err != nil {
			return compiler.TypeDescriptor{}, err
		}
		outputs = append(outputs, branchOutput)
		hasDefault = hasDefault || current.IsDefault
	}
	if !hasDefault {
		outputs = append(outputs, ctx.Input)
	}
	output, ok := compiler.UnifyBranchTypes(outputs...)
	if !ok {
		if ctx.StrictTypes {
			return compiler.TypeDescriptor{}, compiler.SourceError(m.Pos, "strict type mode: match branches have incompatible types")
		}
		return compiler.TypeDescriptor{}, nil
	}
	return output, nil
}

func (m *Expr) Build(ctx context.Context, bCtx *compiler.BuildContext) (action.AnyAction, error) {
	type compiledCase struct {
		bodyAct action.AnyAction
	}

	compiledCases := make([]compiledCase, len(m.Cases))
	conditionCases := make([]ConditionCase, len(m.Cases))
	var children []action.IntrospectionChild
	if bCtx.Introspect {
		children = make([]action.IntrospectionChild, 0, len(m.Cases))
	}

	var subjectProgram compiler.ExpressionProgram
	if m.Subject != "" {
		prog, err := bCtx.CompileExpression(m.Subject, m.Pos)
		if err != nil {
			return nil, xerr.Validation("match: invalid subject expression: "+m.Subject, err)
		}
		subjectProgram = prog
	}

	for i, c := range m.Cases {
		act, err := buildMatchCaseBody(ctx, bCtx, c.Body)
		if err != nil {
			return nil, err
		}
		act = compiler.WithChildExpressionScopeAction(act)

		cc := compiledCase{
			bodyAct: act,
		}
		conditionCases[i].IsDefault = c.IsDefault

		if !c.IsDefault {
			condText := matchConditionExpression(m.Subject, c.Condition)

			prog, err := bCtx.CompileExpression(condText, m.Pos)
			if err != nil {
				return nil, xerr.Validation("match: invalid case condition: "+c.Condition, err)
			}
			conditionCases[i].Expression = prog
		}

		compiledCases[i] = cc
		if bCtx.Introspect {
			role := "case"
			label := "case"
			if c.IsDefault {
				role, label = "default", "default"
			}
			children = append(children, action.IntrospectionChild{
				Node: act, Relation: compiler.IntrospectionKindBranch, Role: role, Label: label,
			})
		}
	}

	program := action.New("match.evaluate", func(execCtx context.Context, in any) (any, error) {
		env := WithSymbolEnvironment(execCtx, compiler.BuildEnv(in))

		if subjectProgram != nil {
			subjVal, err := subjectProgram.Evaluate(execCtx, in)
			if err != nil {
				return nil, xerr.BadRequest("match: failed to evaluate subject: "+m.Subject, err)
			}
			env["__match_subject__"] = subjVal
		}

		caseIndex := FirstMatchingCaseContext(execCtx, conditionCases, env)
		if caseIndex >= 0 {
			return action.InvokeAny(execCtx, compiledCases[caseIndex].bodyAct, in)
		}

		return in, nil
	}).Tag("control", "match").Build()
	composition := action.IntrospectionComposition{Kind: "match", Children: children}
	if bCtx.Introspect {
		composition.Opaque = true
		composition.Notes = []string{"case predicates and subject are closure-captured and omitted"}
	}
	return compiler.TrackActionComposition(bCtx, program, composition), nil
}

func buildMatchCaseBody(ctx context.Context, bCtx *compiler.BuildContext, body compiler.Expr) (action.AnyAction, error) {
	if atom, ok := body.(*compiler.Atom); ok && atom != nil &&
		len(atom.Params) == 0 && len(atom.ParamValues) == 0 &&
		len(atom.Modifiers) == 0 && len(atom.Args) == 0 &&
		len(atom.ArgSpreads) == 0 && !atom.HasArgumentObject &&
		!atom.NamedPipelineArgs && !atom.ConfigInject && atom.Prompt == "" &&
		len(atom.Targets) == 0 && len(atom.Excludes) == 0 {
		meta := map[string]any{"symbols": compiler.LocalSymbolsFrom(ctx)}
		if value, found := compiler.ResolveSymbolValueContext(ctx, meta, atom.Name); found {
			return (&compiler.LiteralExpr{Val: value, Pos: atom.Pos}).Build(ctx, bCtx)
		}
	}
	return body.Build(ctx, bCtx)
}

// matchConditionExpression preserves equality-style match(subject) behavior,
// while allowing arms beginning with a relational operator to compare against
// the evaluated subject directly (for example, > 90).
func matchConditionExpression(subject, condition string) string {
	if subject == "" {
		return condition
	}
	trimmed := strings.TrimSpace(condition)
	for _, operator := range []string{">=", "<=", ">", "<"} {
		if rest, ok := strings.CutPrefix(trimmed, operator); ok {
			return "__match_subject__ " + operator + " (" + strings.TrimSpace(rest) + ")"
		}
	}
	return "__match_subject__ == (" + condition + ")"
}
