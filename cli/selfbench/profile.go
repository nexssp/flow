package selfbench

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
)

type actionProfileFrame struct {
	span *actionSpan
}

var actionProfileSpanKey = xctx.NewKey[*actionProfileFrame]("flow.selfbench.action-profile-span")

// ActionProfile aggregates one node in an action call tree across measured
// runs. TotalMs is inclusive wall time; SelfMs subtracts the union of direct
// child spans and is therefore exclusive wall time, not CPU time.
type ActionProfile struct {
	Action     string  `json:"action"`
	Path       string  `json:"path"`
	Parent     string  `json:"parent,omitempty"`
	Depth      int     `json:"depth"`
	Calls      int     `json:"calls"`
	Errors     int     `json:"errors,omitempty"`
	Retries    int     `json:"retries,omitempty"`
	TotalMs    float64 `json:"total_ms"`
	SelfMs     float64 `json:"self_ms"`
	MeanMs     float64 `json:"mean_ms"`
	MeanSelfMs float64 `json:"mean_self_ms"`
	MaxMs      float64 `json:"max_ms"`
	MaxSelfMs  float64 `json:"max_self_ms"`
}

type actionProfileAggregate struct {
	profile ActionProfile
	maxSelf time.Duration
}

type actionSpan struct {
	path      string
	parent    *actionSpan
	started   time.Time
	children  []timeInterval
	aggregate *actionProfileAggregate
}

// ActionProfiler records action invocations while enabled. Hooks are attached
// to resolved actions and streams by runner.Config.Hooks, so nested executions
// inherit parent spans through their context.
//
// Completed spans are folded directly into per-path aggregates; only active
// call depth and merged child intervals are retained, so memory is independent
// of the total number of measured calls.
type ActionProfiler struct {
	mu         sync.Mutex
	enabled    bool
	aggregates map[string]*actionProfileAggregate
}

// NewActionProfiler constructs a profiler ready to be attached to a runner.
func NewActionProfiler() *ActionProfiler {
	return &ActionProfiler{}
}

// DroppedSpans is retained for API compatibility. Spans are no longer retained
// individually or dropped, so it always reports zero.
func (p *ActionProfiler) DroppedSpans() int { return 0 }

// Hook returns the Kernel hook that records action start, completion, errors,
// and retries. Install it in runner.Config.Hooks before compiling the workflow.
func (p *ActionProfiler) Hook() action.AnyHook {
	if p == nil {
		return action.AnyHook{}
	}
	return action.AnyHook{
		Before: func(ctx context.Context, _ any, meta *action.Meta) (context.Context, error) {
			p.mu.Lock()
			if !p.enabled {
				p.mu.Unlock()
				return ctx, nil
			}
			var parent *actionSpan
			if frame, ok := actionProfileSpanKey.From(ctx); ok && frame != nil {
				parent = frame.span
			}
			name := ""
			if meta != nil {
				name = meta.Name
			}
			path, depth, parentPath := name, 0, ""
			if parent != nil {
				path = parent.path + " > " + name
				depth = parent.aggregate.profile.Depth + 1
				parentPath = parent.path
			}
			if p.aggregates == nil {
				p.aggregates = make(map[string]*actionProfileAggregate)
			}
			aggregate := p.aggregates[path]
			if aggregate == nil {
				aggregate = &actionProfileAggregate{profile: ActionProfile{
					Action: name, Path: path, Parent: parentPath, Depth: depth,
				}}
				p.aggregates[path] = aggregate
			}
			aggregate.profile.Calls++
			span := &actionSpan{path: path, parent: parent, started: time.Now(), aggregate: aggregate}
			p.mu.Unlock()
			return actionProfileSpanKey.With(ctx, &actionProfileFrame{span: span}), nil
		},
		After: func(ctx context.Context, _, _ any, err error, _ *action.Meta) {
			frame, ok := actionProfileSpanKey.From(ctx)
			if !ok || frame == nil || frame.span == nil {
				return
			}
			span := frame.span
			p.mu.Lock()
			ended := time.Now()
			inclusive := spanDuration(span.started, ended)
			self := exclusiveWallTime(span.started, ended, span.children)
			if aggregate := span.aggregate; aggregate != nil {
				aggregate.profile.TotalMs += milliseconds(inclusive)
				aggregate.profile.SelfMs += milliseconds(self)
				aggregate.profile.MaxMs = max(aggregate.profile.MaxMs, milliseconds(inclusive))
				aggregate.maxSelf = max(aggregate.maxSelf, self)
				if err != nil {
					aggregate.profile.Errors++
				}
			}
			if span.parent != nil {
				span.parent.children = mergeInterval(span.parent.children,
					timeInterval{start: span.started, end: ended})
			}
			p.mu.Unlock()
		},
		OnRetry: func(ctx context.Context, _ any, _ int, _ error, _ *action.Meta) {
			frame, ok := actionProfileSpanKey.From(ctx)
			if !ok || frame == nil || frame.span == nil || frame.span.aggregate == nil {
				return
			}
			p.mu.Lock()
			frame.span.aggregate.profile.Retries++
			p.mu.Unlock()
		},
	}
}

// Start clears prior measurements and begins recording. It is safe to reuse a
// profiler for separate measured windows after the previous window has stopped.
func (p *ActionProfiler) Start() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.aggregates = make(map[string]*actionProfileAggregate)
	p.enabled = true
	p.mu.Unlock()
}

// Stop ends the current measurement window. Already-started spans still finish
// normally and remain in the snapshot.
func (p *ActionProfiler) Stop() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.enabled = false
	p.mu.Unlock()
}

// Snapshot returns action call-tree aggregates sorted by path. Child intervals
// are merged before subtraction, so concurrent overlapping siblings are never
// subtracted twice from their parent's exclusive wall time.
func (p *ActionProfiler) Snapshot() []ActionProfile {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	profiles := make([]ActionProfile, 0, len(p.aggregates))
	for _, aggregate := range p.aggregates {
		profile := aggregate.profile
		if profile.Calls == 0 {
			continue
		}
		profile.MeanMs = profile.TotalMs / float64(profile.Calls)
		profile.MeanSelfMs = profile.SelfMs / float64(profile.Calls)
		profile.MaxSelfMs = milliseconds(aggregate.maxSelf)
		profiles = append(profiles, profile)
	}
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].Path < profiles[j].Path })
	return profiles
}

type timeInterval struct {
	start time.Time
	end   time.Time
}

func spanDuration(start, end time.Time) time.Duration {
	if start.IsZero() || end.IsZero() || !end.After(start) {
		return 0
	}
	return end.Sub(start)
}

// mergeInterval inserts an interval into a duration-sorted union, merging any
// overlap so a fan-out parent retains only disjoint child coverage.
func mergeInterval(intervals []timeInterval, added timeInterval) []timeInterval {
	if !added.end.After(added.start) {
		return intervals
	}
	result := make([]timeInterval, 0, len(intervals)+1)
	index := 0
	for ; index < len(intervals) && intervals[index].end.Before(added.start); index++ {
		result = append(result, intervals[index])
	}
	for ; index < len(intervals) && !intervals[index].start.After(added.end); index++ {
		if intervals[index].start.Before(added.start) {
			added.start = intervals[index].start
		}
		if intervals[index].end.After(added.end) {
			added.end = intervals[index].end
		}
	}
	result = append(result, added)
	return append(result, intervals[index:]...)
}

func exclusiveWallTime(start, end time.Time, children []timeInterval) time.Duration {
	inclusive := spanDuration(start, end)
	if inclusive == 0 || len(children) == 0 {
		return inclusive
	}
	intervals := make([]timeInterval, 0, len(children))
	for _, child := range children {
		if child.start.Before(start) {
			child.start = start
		}
		if child.end.After(end) {
			child.end = end
		}
		if child.end.After(child.start) {
			intervals = append(intervals, child)
		}
	}
	sort.Slice(intervals, func(i, j int) bool { return intervals[i].start.Before(intervals[j].start) })

	covered := time.Duration(0)
	cursor := start
	for _, child := range intervals {
		if !child.end.After(cursor) {
			continue
		}
		if child.start.After(cursor) {
			cursor = child.start
		}
		covered += child.end.Sub(cursor)
		cursor = child.end
	}
	if covered >= inclusive {
		return 0
	}
	return inclusive - covered
}
