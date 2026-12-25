# Nexss Flow syntax cheatsheet

Source-verified against the current Flow checkout. A construct is available only when its bundle is mounted; the stock CLI bundle list is defined in [`native/native.go`](../native/native.go).

## Run and inspect

```sh
nflow run flow.nflow
nflow run flow.nflow '{"id":42}'
nflow run -vv flow.nflow
nflow lint flow.nflow
nflow fmt --write flow.nflow
nflow catalog --flow flow.nflow
nflow explain flow.nflow
nflow run flow.nflow --assert='result.ok == true'
```

## Core atoms and values

```nflow
noop
"hello"
42
true
null
["a", "b"]
request.action :timeout=3s :retry=2 (id: .id, payload: .)
```

Named action arguments use `action(key: value)` with typed literals, arrays,
nested objects, `.`, and input paths such as `.user.id`. Bare fields such as
`name` still mean `name: .name`; other unquoted names and paths are expressions,
so `title: "Hello, " + .name` needs no extra parentheses. Quote text when a
literal string is intended; numeric, boolean, and `null` literals keep their
explicit types. Values from `@flag.*`, `@arg.N`, and `@config.*` remain strings
by default. Schema-declared capability-reference slots keep their static meaning.

For flows, use parenthesized named arguments, projection shorthand, and `->`
for sequential pipeline composition. The older `action(key=value, ...)` form
remains accepted. The old `action @{ ... }` spelling now fails compilation with
a direct replacement hint; write `action(key: value)`. The runtime `const`
keyword and generator have been removed; use direct typed values or an object
projection. Compile-time `@const` declarations remain available for named
constants.

Modifiers and parenthesized arguments may be combined on the same action.
Modifiers come before the call; both compact and spaced colon forms are accepted:

```nflow
request.action:timeout=3s:retry=2(id: .id)
request.action :timeout=3s :retry=2 (id: .id)
```

## Built-in keyword actions

| Keyword | Canonical action |
|---|---|
| `with` | `runtime.with` |
| `pick` | `runtime.pick` |
| `wrap` | `runtime.wrap` |
| `fail` | `runtime.fail` |
| `noop` | `runtime.noop` |
| `sleep` | `runtime.sleep` |
| `env` | `runtime.env` |
| `uuid` | `runtime.uuid` |
| `json` | `json.clean` |
| `print` | `runtime.print` |
| `debug` | `runtime.debug` |
| `flatten` | `runtime.flatten` |

## Pipelines and control flow

```nflow
left -> right
left || fallback
(left & right)
parallel { one: left, two: right }
race { primary, backup }
list -> each :concurrency=4 { expr }
condition ? yes : no
```

- `->` passes the left result to the right action; `|` is not a sequential Flow operator.
- `|` remains valid inside expressions, for example in array transformations.
- `||` runs the right side after a left-side error.
- `&` gathers concurrent branches under canonical action names.
- `parallel` gathers concurrent branches under explicit labels.
- `race` returns the first successful candidate.
- `each` maps over up to 100,000 list items, returning results in source order; concurrency defaults to 4 and is capped at 256.
- The ternary else arm is optional; `condition ? yes : no` selects by condition, while `value ?? fallback` is null coalescing.

Name a step's output with a postfix `as name`. The following action still receives the ordinary output of the previous step; the name is an additional immutable lexical binding for later steps:

```nflow
request -> ai.cost.estimate as estimate
  -> { known: estimate.Known, request: input.query }

request -> ai.decide as decision
  -> { choice: decision.Answers[0].Choice }
```

Bindings are pipeline-local, do not become result-map fields unless explicitly returned, and duplicate names fail compilation. `input` remains the original request. Bare projection entries that do not match a lexical name still shorthand-copy current payload fields; `__root__` and `__state__` remain current-payload roots. See the [complete binding guide](language-reference.md#pipeline-operators-and-control-flow) and [runnable fixture](../extensions/syntax/nflows/named_bindings.nflow).

In a projection object, a bare entry that matches an `as` binding resolves to that binding, even when the current payload has a same-named field. Use `.tool` for the current payload field or `input.tool` for the original request. A colliding bare name used as an ordinary expression value still triggers a compile-time or runtime ambiguity error; unused name overlaps are allowed.

Named parallel branches may use direct literal values. Use an ordinary action
call with parenthesized fields when a branch needs an action request object or
modifiers:

```nflow
parallel {
  profile: "profile-ready",
  metrics: with :tag="metrics" (status: "metrics-ready"),
}
```

## Data shaping

```nflow
{ id: .user.id, name: .user.name }
{ id, name, email }
{ .user.id, .user.profile.email }
{ ..., status: "ready" }
{ ... .state, status: "ready" }
{ ...input.state, status: "ready" }
{ status: "starting", ... .state, status_note: "copied", ...input.metadata }
{ profile: { ... .profile, display: .name } }
{ let total = .price * .quantity; ..., total: total }
pick(field: "user.id")
wrap(key: "data")
```
`... .state` reads from the current projection value; `...input.state` reads
from the original pipeline request. These roots have different meanings, so
keep the space in the former and omit it in the latter; `... input.state` is
rejected. Spreads may appear anywhere in an object, including nested objects.
Entries merge left to right: later spreads or explicit fields override earlier
values, while duplicate explicit keys remain compile-time errors.

## Match and loops

```nflow
match {
  .ok && .score > 90 -> "high",
  .ok -> "normal",
  _ -> "reject",
}

match(.score) {
  > 90 -> "high",
  _ -> "normal",
}

{ n: 0 } -> loop( { n: .n + 1 } ) until( .n >= 3 )

[1, 2, 3] -> each :concurrency=2 { noop }
```

`match` chooses the first matching arm. `_` is the default. Flow bounds the compiled loop to 15 iterations. In `each`, `.` is the current list item and the block's results are returned in input order; a worker error cancels sibling work and propagates after launched actions finish.

## Errors and assertions

```nflow
request.primary || request.backup
request.primary ? on_error request.backup
request.primary ? on_error {
  when .kind == "Unavailable" -> request.backup,
  else -> error.reraise,
}

value -> assert(. >= 0, "must be non-negative")
```

Post-run assertions:

```nflow
{ ok: true }
@assert: result.ok == true
@assert {
  result.ok == true
  duration_ms < 1000
}
```

## Reusable declarations

```nflow
@pipeline greet
  "hello"
@end

greet

@include "billing.nflow" AS billing
billing.pipeline.lookup(account_id: "A-42")

@macro label(value) {
  wrap(key: "label", value: value)
}
```

## Compile-time declarations

```nflow
@const API = "orders"
@const.load "settings.json" as settings
@config { strict: true }
@config.load:path="settings.json" :prefix="app"
@nflow_version ">=0.37.0 <0.40.0"

@symbols status {
  pending
  done
}

@schema Request {
  Name string `json:"name" validate:"required"`
  Depth int `json:"depth" default:"1" validate:"gte=1"`
}
```

Bare names may be comma-separated or whitespace-separated on one line. When a
bare name is mixed with an explicit `name:` entry, use a comma. An explicit
`name:` entry with no value means an empty string:

```nflow
@symbols labels { pending done }
@symbols status { pending, done: }
@symbols roles { reviewer: "reviewer", operator: "operator" }
```

Therefore `status.pending` is `"pending"`, while `status.done` is `""`.
`@symbols status { pending done: }` is invalid because `pending done` is read
as one symbol name.

## Policy modifiers

```nflow
worker :timeout=5s
worker :retry=3
worker :cache=1m
worker :concurrency=8
worker :coalesce
worker :dedup
worker :idempotent
worker :rate_limit=100
worker :auth :role="reviewer" :permission="orders.read"
worker :feature="new-checkout"
worker :strict
worker :lenient
worker :tag="billing" :status=201
```

Profiles and scopes:

```nflow
@profile reliable
  :timeout=2s
  :retry=4

@scope :timeout=10s {
  request.action
}
```

## Pools, dispatch, and distribution

```nflow
@require nodes_dispatch
@require nodes_distribute
@pool workers [service.a, service.b] { strategy: "round_robin" }
pool.workers

dispatch.run(members: [pool.workers], payload: .)

distribute.map(action: noop, items: [1, 2, 3])
```

Pool strategies are `round_robin`, `failover`, and `hash`; hash routing requires a key path. `distribute.map` returns a Flow result envelope and uses Kernel bounded fan-out internally.

## Streams and I/O

```nflow
cov.items -> stream.map(expression: "item + item") -> collect
fs.walk(root: "./data") -> fs.read
io.stdin -> stream.take(count: 20) -> collect
```

`cov.items` is self-test-only. Use `nflow catalog --flow FILE` to confirm available stream sources and operator schemas.

## Approval and hooks

```nflow
@approval review {
  role: reviewer
  reason: "release to production"
  expires: 1h
}
approval.review

@hook:hook.verify,observe.metrics
```

`@approval` durable resume requires a suspension-capable journal.

## Optional bundles

```nflow
@require github.com/nexssp/lang/nexssflow@v0.2.0
@require github.com/nexssp/config_yaml@vX.Y.Z
@embed prompt "prompts/system.txt"
```

`@embed` requires the optional embed bundle and an explicit host filesystem root. External language execution is not sandboxed; only run trusted source.

## Syntax boundaries to remember

- `@{ ... }` action-argument blocks are rejected; replace them with parenthesized calls such as `action(key: value)`.
- `@const` declares named compile-time values; direct literals, references, and projections are runtime data.
- `@config` is a directive; an atom-level `@config` marker is a separate configuration-injection feature.
- `@include` imports source modules; it is not textual expansion.
- `@assert` runs after execution; `assert(...)` runs inside the pipeline.
- `@test` is mounted by `nflow test`, not ordinary `nflow run`.
- Capabilities in examples such as `http.request`, `service.a`, and `cov.items` require the corresponding host or test bundle.

For full details and source links, see [`language-reference.md`](language-reference.md) and [`cookbook.md`](cookbook.md).
