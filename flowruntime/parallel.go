package flowruntime

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/internal/parallelinput"
)

// WithParallelInputIsolationAction gives a parallel branch its own copies of
// mutable map and slice input containers before invoking inner.
func WithParallelInputIsolationAction(inner action.AnyAction) action.AnyAction {
	return action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, input any) (any, error) {
			return next(ctx, parallelinput.Clone(input))
		}
	}).Build()
}

// PrepareParallelBranch gives one branch its child expression scope and
// isolated input containers.
func PrepareParallelBranch(inner action.AnyAction) action.AnyAction {
	return WithParallelInputIsolationAction(WithChildExpressionScopeAction(inner))
}

// NamedParallelBranch is one explicit-label parallel branch.
type NamedParallelBranch struct {
	Label  string
	Action action.AnyAction
}

type namedParallelTask struct {
	index int
	input any
}

type namedParallelActionBranch struct {
	label  string
	action action.AnyAction
}

// NewNamedParallel builds the labeled parallel block from prepared branches.
func NewNamedParallel(generated []NamedParallelBranch) action.AnyAction {
	invalid := func(err error) action.AnyAction {
		return action.New("parallel", func(context.Context, any) (any, error) { return nil, err }).Build()
	}
	if len(generated) == 0 {
		return invalid(errors.New("generated named parallel requires at least one branch"))
	}
	branches := make([]namedParallelActionBranch, len(generated))
	labels := make(map[string]struct{}, len(generated))
	for index, branch := range generated {
		if strings.TrimSpace(branch.Label) == "" {
			return invalid(fmt.Errorf("generated named parallel branch %d has no label", index+1))
		}
		if _, exists := labels[branch.Label]; exists {
			return invalid(fmt.Errorf("generated named parallel has duplicate label %q", branch.Label))
		}
		if branch.Action == nil {
			return invalid(fmt.Errorf("generated named parallel branch %q has no action", branch.Label))
		}
		labels[branch.Label] = struct{}{}
		branches[index] = namedParallelActionBranch{label: branch.Label, action: branch.Action}
	}
	branchWorker := action.New("parallel.named.branch", func(execCtx context.Context, task namedParallelTask) (any, error) {
		branch := branches[task.index]
		var result any
		var branchErr error
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					branchErr = fmt.Errorf("panic in parallel branch [%s]: %v", branch.label, recovered)
				}
			}()
			result, branchErr = action.InvokeAny(execCtx, branch.action, task.input)
		}()
		return result, branchErr
	}).Build()
	program := action.New("parallel", func(execCtx context.Context, input any) (map[string]any, error) {
		tasks := make([]namedParallelTask, len(branches))
		for index := range branches {
			tasks[index] = namedParallelTask{index: index, input: input}
		}
		outcomes := action.FanOutWithOptions(execCtx, branchWorker, tasks, action.AsyncOptions{})
		results := make(map[string]any, len(branches))
		for index, outcome := range outcomes {
			if outcome.Err != nil {
				return results, fmt.Errorf("parallel branch [%s] failed: %w", branches[index].label, outcome.Err)
			}
			results[branches[index].label] = outcome.Value
		}
		return results, nil
	}).Description(fmt.Sprintf("Heterogeneous parallel execution of %d branches", len(branches)))
	tags := []string{"parallel", "named", "composer"}
	seenTags := map[string]struct{}{"parallel": {}, "named": {}, "composer": {}}
	for _, branch := range branches {
		if meta := branch.action.Describe(); meta != nil {
			for _, tag := range meta.Tags {
				if _, exists := seenTags[tag]; exists {
					continue
				}
				seenTags[tag] = struct{}{}
				tags = append(tags, tag)
			}
		}
	}
	return program.Tag(tags...).Build()
}

// ParallelBranchInfo describes the base result key of an unnamed parallel
// branch. Name is optional; when empty it comes from the action metadata.
type ParallelBranchInfo struct {
	Name        string
	DirectValue bool
}

// LabelParallelBranches computes deterministic parallel result keys and wraps
// duplicate branches with their disambiguated label. wrapAll also labels unique
// branches, matching the generated runtime's branch metadata behavior.
func LabelParallelBranches(branches []action.AnyAction, info []ParallelBranchInfo, wrapAll bool) []action.AnyAction {
	labeled := append([]action.AnyAction(nil), branches...)
	baseKeys := make([]string, len(labeled))
	counts := make(map[string]int, len(labeled))
	for index := range labeled {
		key := ""
		directValue := false
		if index < len(info) {
			key = info[index].Name
			directValue = info[index].DirectValue
		}
		if directValue {
			key = "const"
		} else if key == "" {
			key = fmt.Sprintf("branch_%d", index)
			if meta := labeled[index].Describe(); meta != nil && meta.Name != "" {
				key = meta.Name
			}
		}
		baseKeys[index] = key
		counts[key]++
	}
	used := make(map[string]struct{}, len(labeled))
	for _, key := range baseKeys {
		if counts[key] == 1 {
			used[key] = struct{}{}
		}
	}
	occurrences := make(map[string]int, len(counts))
	for index, key := range baseKeys {
		label := key
		if counts[key] != 1 {
			occurrences[key]++
			label = fmt.Sprintf("%s#%d", key, occurrences[key])
			for {
				if _, exists := used[label]; !exists {
					break
				}
				label += "#"
			}
			used[label] = struct{}{}
		}
		if counts[key] != 1 || wrapAll {
			labeled[index] = &labeledParallelAction{AnyAction: labeled[index], name: label}
		}
	}
	return labeled
}

type labeledParallelAction struct {
	action.AnyAction
	name string
}

func (a *labeledParallelAction) Describe() *action.Meta {
	meta := &action.Meta{Name: a.name}
	if original := a.AnyAction.Describe(); original != nil {
		*meta = *original
		meta.Name = a.name
	}
	return meta
}

func (a *labeledParallelAction) Children() []action.AnyAction {
	if composite, ok := a.AnyAction.(action.Composite); ok {
		return composite.Children()
	}
	return nil
}

func (a *labeledParallelAction) CloneWithHooks(hooks ...action.AnyHook) action.AnyAction {
	return &labeledParallelAction{
		AnyAction: a.AnyAction.CloneWithHooks(hooks...),
		name:      a.name,
	}
}
