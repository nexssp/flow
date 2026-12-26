# Expression memory budgets

`runner.Config.ExpressionMemoryBudget` sets Flow's per-VM estimated-allocation limit for budget-aware expression runs. The counter estimates selected allocations; it is not a byte limit, a total-process memory cap, or a workflow-wide cumulative budget.

```go
cfg := runner.Config{
	ExpressionMemoryBudget: 1_500_000,
}
```

Zero selects Flow's explicit `compiler.DefaultExpressionMemoryBudget`, set to 1,500,000 estimated units per VM run. Flow sets this itself, independently of the default in the pinned expr v1.18.2 dependency. A configured value is applied to runtime projection expressions, match predicates, runner assertions, source-local `@func` bodies, and expressions evaluated by `if`, `loop`, `assert`, and `@on_error`. It also covers expression-valued arguments, including `ValueExpr` and atom argument expressions. Nested `@func` executions receive the same configured limit, but each separately-run VM has its own counter; the limit is neither divided among nor accumulated across those VMs.

The expr v1.18.2 meter is operation-specific, not a general allocation counter: range, array, and map construction charge element counts; safe built-ins report their own estimate (`repeat`, for example, reports the output string length); ordinary string `+` operations are not charged. Thus `reduce(blocks, #acc + #, "")` can return the reported 1.2–1.3 MiB output under the 1,500,000 default. Safe built-ins may allocate their result before the VM applies the estimate, so the meter is not a peak-heap guard either. The numeric budget must not be interpreted as a maximum output size.

`nflow lint` emits a non-fatal, source-positioned warning for the recognizable string-fold shape: a `reduce` seeded with an empty string whose reducer adds to `#acc`. Prefer `join(...)` for string parts (often `join(map(items, ...), separator)`), or `template.render` for structured text when that extension is mounted. This advisory is syntactic; it does not infer expression types or judge arbitrary `+` operations.

Built-in iterator expressions in `stream.map`, `stream.filter`, `stream.flatMap`, `stream.fold`, and `data.where` use Flow's explicit default through the shared VM runner, but cannot receive a runner-specific override: `action.StreamOperator.Apply` receives a stream and no context. Applying the per-run override to these operators requires a context-aware stream-operator contract and is intentionally out of scope for this patch. Custom extension code that evaluates expressions outside the shared VM runner is also not covered by this policy. If a covered expression exceeds its counted estimate, evaluation returns an error.

## Precompiled builds

`--precompiled` projections apply the same configured budget, counted once per projection evaluation: ranges (checked before allocation), array and object literals, `map`, `filter`, `take`, `sortBy` and `merge`. The count is close to the VM's but not identical, so do not rely on both modes failing at exactly the same size. String concatenation is not charged in either mode.

## Limiting memory in production

The budget is not a process limit. Also bound the size of input payloads and the number of concurrent runs, set a hard container or cgroup memory limit, and set `GOMEMLIMIT` below it. `GOMEMLIMIT` is a soft limit for the Go garbage collector.
