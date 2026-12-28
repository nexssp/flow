# Nexss Flow cookbook

This cookbook is based on the current Flow compiler, native bundle registration, and executable `.nflow` fixtures in this repository. It shows practical patterns, but each example still depends on the capabilities mounted by the host. Run `nflow catalog --flow FILE` to inspect the active registry.

The standard CLI bundle set is assembled in [`native/native.go`](../native/native.go). Optional examples are marked explicitly.

## 1. Run, inspect, format, and lint a flow

```sh
nflow run flow.nflow
nflow run flow.nflow '{"user_id":42}'
nflow run -vv flow.nflow
nflow info flow.nflow
nflow catalog --flow flow.nflow
nflow lint flow.nflow
nflow fmt --write flow.nflow
```

From a source checkout, use `go run ./cmd/nflow ...` instead of `nflow ...`. `lint` validates the preprocessed source against the active registries but does not execute actions.

For post-run checks:

```sh
nflow run flow.nflow --assert='result.ok == true'
```

## 2. Produce, pass, and shape data

### Produce a scalar or object

```nflow
"Julia"
```

```nflow
{ user_id: 42, active: true }
```

Use a direct literal or reference for a scalar. An object projection builds a
shaped value with typed fields and can derive fields from the current input.

### Pipe data into actions

```nflow
"Julia" -> wrap(key: "greeting")
```

Use `->` as the only sequential pipeline operator. A single `|` is still valid inside expressions, such as array transformations.

### Project fields

```nflow
{ id: .user.id, name: .user.name, active: .user.active }
```

Projection shorthand copies a field with the same name:

```nflow
{ id, name, email }
```

To select a nested value without writing a separate key, use the path shorthand;
the final path segment becomes the output key:

```nflow
{ .user.id, .user.profile.email }
```

This produces `{ id: .user.id, email: .user.profile.email }`. Duplicate keys
between shorthand and explicit entries are rejected.

Spread the current object—or a nested object—before overriding fields:

```nflow
{ ..., status: "normalized" }
{ ... .state, status: "normalized" }
```

Fields written after a spread override matching source fields. Argument-map
path shorthand also works inside parenthesized action arguments, for example
`request.action(.user.id)` derives the argument key `id`.

Local bindings are supported in projection bodies:

```nflow
{
  let total = .price * .quantity;
  ..., total: total, currency: "EUR"
}
```

### Select and wrap

```nflow
{ user: { id: 42, name: "Julia" } }
-> pick(field: "user.id")
-> wrap(key: "data")
```

For a dynamic field path, keep the path in the action request. `pick` accepts a field/path string; the exact behavior is implemented by `extensions/runtime/pick.go`.

## 3. Branching and concurrency

### Conditional expression

```nflow
.result == "ok" ? "accepted" : "rejected"
```

The else arm is optional:

```nflow
.result.ready ? debug
```

### Concurrent branches with `&`

```nflow
(
  "profile"
  & "metrics"
)
```

Literal branches use the `literal` action name; repeated names receive numbered
keys such as `literal#1` and `literal#2`.

### Stable labels with `parallel`

```nflow
parallel {
  profile: "profile-ready",
  metrics: "metrics-ready",
}
```

Labels must be unique and non-empty. A failed branch fails the parallel action; partial results are not passed to the next pipeline step.

Direct literal branches are shorter. Use an ordinary action call with
parenthesized named arguments when a branch needs fields or modifiers:

```nflow
parallel {
  profile: "profile-ready",
  metrics: with :timeout=2s (status: "metrics-ready"),
}
```

### First successful result with `race`

```nflow
race {
  service.primary(region: "east"),
  service.replica(region: "west"),
}
```

All candidates start concurrently. The first successful result wins and cancellation is requested for the remaining candidates. A candidate that ignores cancellation can delay completion.

## 4. Errors and recovery

### Fallback with `||`

```nflow
fail(kind: "Unavailable", message: "primary failed")
|| "fallback"
```

`||` catches an error from its left branch generally. It is not a typed error matcher.

### Short error handler

```nflow
request.primary
? on_error request.backup
```

### Error routing block

```nflow
request.primary
? on_error {
  when .kind == "Unavailable" -> request.backup,
  else -> error.reraise,
}
```

The exact handler target must be available in the active registry. Standard caller cancellation is not recovered by ordinary error handlers.

### Inspect or rethrow the current error

```nflow
request.primary
? on_error {
  when .kind == "Unavailable" -> error.info,
  else -> error.reraise,
}
```

Fixtures: [`extensions/on_error/nflows/`](../extensions/on_error/nflows/).

## 5. Match and bounded loops

### Match predicates

```nflow
match {
  .danger && .level > 3 -> "critical",
  .danger -> "warning",
  _ -> "nominal",
}
```

### Match a subject

```nflow
match(.score) {
  > 90 -> "high",
  >= 50 -> "medium",
  _ -> "low",
}
```

The first matching arm wins. `_` is the default arm. Predicate errors are handled according to the match extension’s condition evaluation rules; see [`extensions/match/conditions.go`](../extensions/match/conditions.go).

### Loop until a condition

```nflow
{ n: 0 } -> loop( { n: .n + 1 } ) until( .n >= 3 )
```

The compiled loop is bounded to 15 iterations. It is not an unbounded `while` loop. Use an accumulator projection when the loop body must preserve state.

## 6. Reusable pipelines and modules

### Declare and call a pipeline

```nflow
@pipeline greet
  :tag="example"
  "hello"
@end

greet
```

A pipeline can receive a complete named request:

```nflow
@pipeline greet(request: Greeting)
  { message: .name }
@end

greet(name: "Julia")
```

### Include a local module

`main.nflow`:

```nflow
@include "billing.nflow" AS billing

billing.pipeline.lookup(account_id: "A-42")
```

`billing.nflow`:

```nflow
@pipeline lookup
  debug
@end
```

`@include` is a source module import, not textual expansion. Imported pipelines are qualified under the include namespace.

### Define a macro

```nflow
@macro label(value) {
  wrap(key: "label", value: value)
}

"ready" -> @label("status")
```

Macros are compile-time source substitutions. Recursive definitions and excessive expansion are rejected.

## 7. Compile-time directives

### Constants

```nflow
@const API_NAME = "orders"
@const RETRIES = 3
```

Use compile-time constants in supported directive and source positions. For structured JSON constants:

```nflow
@const.load "settings.json" as settings
```

### Configuration

```nflow
@config {
  strict: true
  service_url: "https://api.example.test"
}
```

Load a JSON configuration file:

```nflow
@config.load:path="settings.json" :prefix="app" :required=true
```

YAML loading requires the optional `config_yaml` bundle.

### File-local symbols

```nflow
@symbols status {
  pending
  complete
}

status.complete
```

Symbols also accept comma-separated names on one line, whitespace-separated
bare names, explicit mappings, and an explicit empty value after a colon. When
mixing a bare name with a `name:` entry, use a comma:

```nflow
@symbols labels { pending done }
@symbols status { pending, done: }
@symbols roles { reviewer: "reviewer", operator: "operator" }
```

`status.pending` resolves to the string `"pending"`; `status.done` resolves to
the empty string because `done:` is an explicit empty mapping. The mixed form
`@symbols status { pending done: }` is invalid because `pending done` is read as
one symbol name.

Typed symbol values are supported:

```nflow
@symbols limits {
  timeout: duration = 5s
  attempts: int = 3
  enabled: bool = true
}
```

Symbols are file-local and can be shadowed by module scope rules. See [`symbols.md`](symbols.md).

### Version constraint

```nflow
@nflow_version ">=0.37.0 <0.40.0"
```

Only the registered `@nflow_version` spelling is valid in the current source.

## 8. Schemas and assertions

### Declare and attach a request schema

```nflow
@schema Request {
  Name string `json:"name" validate:"required"`
  Depth int `json:"depth" default:"1" validate:"gte=1"`
}

@pipeline handle(request: Request)
  debug
@end
```

Declare both request and response contracts in the same signature:

```nflow
@pipeline handle(request: Request): Response
  debug
@end
```

Prefix a type with `!` to reject unknown fields at that boundary, and use
`[]Type` or `![]Type` for array contracts. For a bodyless GET, use `()` for the
absent request and declare only the response type, as in
`@pipeline health(): HealthResponse`. For an explicit mid-pipeline validation
step, call `NAME.validate`; `@const.load ... :schema=Settings` remains supported
for compile-time JSON constants.

Schemas validate supported scalar, slice, map, pointer, and nested struct-shaped values at the relevant pipeline/action boundary. Schema tags are parsed by the Flow schema extension.

### Runtime assertion

```nflow
3
-> assert(. >= 2, "value must be at least two")
```

### Post-run assertion

```nflow
{ ok: true }
@assert: result.ok == true
```

Multiline form:

```nflow
{ items: ["a", "b"] }
@assert {
  len(result.items) == 2
  all(result.items, # != "")
}
```

Use `@assert` for a completed-run contract. Use `assert(...)` for an in-pipeline check.

## 9. Policies and modifiers

Modifiers are attached with `:name` or `:name=value`:

```nflow
http.request :timeout=3s :retry=2 :cache=1m
```

Common standard modifiers include:

```nflow
worker :timeout=5s
worker :retry=3
worker :concurrency=8
worker :cache=30s
worker :coalesce
worker :dedup
worker :idempotent
worker :rate_limit=100
worker :auth
worker :role="reviewer"
worker :permission="orders.read"
worker :feature="new-checkout"
worker :strict
worker :lenient
worker :tag="billing"
worker :status=201
```

The exact action compatibility and value validation come from the active modifier registry. Flow maps these policies to Kernel action builders; it does not implement a separate retry or circuit-breaker engine.

### Reuse a policy profile

```nflow
@profile reliable
  :timeout=2s
  :retry=4

@pipeline fetch
  :profile=reliable
  http.request
@end
```

Nested scopes apply inheritable policies:

```nflow
@scope :timeout=10s {
  first.action
  @scope :timeout=2s {
    second.action
  }
}
```

An atom’s own modifier wins; nested scopes override by modifier name.

## 10. Streams and files

Generic stream operators are expression-aware adapters over Kernel stream mechanics:

```nflow
cov.items -> stream.map(expression: "item + item") -> collect
```

`cov.items` is a self-test-only source. Replace it with a mounted source such as
`io.stdin` in a host that provides that source. The generic operators are
expression-aware; their exact request fields are visible in the live catalog.

Use the source/operator schemas shown by `nflow catalog --flow FILE`; stream argument shapes are action-specific.

Filesystem example:

```nflow
fs.walk ( dir: "./data" )
  -> fs.filter ( ext: "jsonl" )
  -> fs.read
  -> out.file ( path: "./out/results.jsonl" )
```

`out.file` writes each `FileContent` byte-for-byte through a 64 KiB buffer as it
arrives; it does not add separators, so include newlines in source files when
the output format needs record boundaries. The sink is a pass-through stream
operator, though: with no explicit boundary after it, Flow adds an implicit
`collect`, retaining every yielded `FileContent` (including its bytes) in the
returned `[]any`. Since `fs.read` materializes each file as one whole
`FileContent`, retained file bytes grow with the sum of all matched file sizes,
not just the largest file; the sink also uses its 64 KiB buffer and the
collection has per-item overhead. Add `stream.fold` after `out.file` if the
caller only needs a compact summary; the fold retains its accumulator instead
of all file contents. `fs.sort` buffers file metadata before yielding (up to
`max_items`, default 100,000); omit it for incremental output, or place it
before `fs.read` and set an appropriate `max_items` when sorted output is
required.

Filesystem, stdout, clipboard, and rendering actions remain domain capabilities. They use the host’s configured resolver and filesystem policy.

`fs.read_lines` and `fs.read` when selecting line ranges support lines up to
16 MiB; longer scanned lines return an error. Whole-file `fs.read` does not
scan by line, so this per-line bound does not apply to an unfiltered read.
`fs.read` bounds each file and selected output to 64 MiB by default. Set
`max_bytes` to raise that limit up to 256 MiB, or lower it for a tighter
per-file budget. `fs.read_lines` uses the 64 MiB default.
`io.stdin` accepts lines up to 16 MiB. It checks cancellation before and after
each scan, but a context cannot interrupt a generic `io.Reader` blocked inside
its `Read` method; the host must close or cancel the underlying reader to unblock
such a read.

## 11. Fan-out, dispatch, and pools

### Dispatch through named members

```nflow
@require nodes_dispatch
@pool coverage [noop]
dispatch.run(members: [pool.coverage], payload: { value: "ready" })
```

The members must resolve as action capabilities in the active registry.

### Declare a pool

```nflow
@pool workers [service.a, service.b] { strategy: "round_robin" }

pool.workers
```

Other strategies are `failover` and `hash`; hash routing requires a key path. Pool execution is backed by Kernel routers.

### Map one action over items

```nflow
@require nodes_distribute
distribute.map(action: noop, items: [1, 2, 3])
```

The action field is a capability reference, not a string. Additional fields
such as concurrency and failure policy are host/action-schema dependent; use
`nflow catalog --flow FILE` for the mounted schema.

`distribute.map` preserves input order and returns Flow’s per-item result envelope. Kernel owns the bounded fan-out mechanics; Flow owns request decoding and result shaping.

### Build a bounded sequence for a batch

`sequence.range` returns exactly `count` consecutive integers beginning at
`start` (default `0`). A zero count returns an empty list; negative counts,
counts above 100,000, and integer overflow are rejected. For example, build
stable IDs from a pipeline input count before passing the items to a fan-out:

```nflow
{ count: 3 }
-> sequence.range ( start: 0, count: .count )
-> { ids: map(., "bot_" + string(#)) }
```

## 12. External and host-dependent actions

The standard bundle includes external action adapters, but the host still controls availability and permissions:

```nflow
external.exec(command: "printf ready")
```

HTTP, WASM, language runners, NATS, configuration backends, and other integrations may require additional registration or `@require`. Inspect the live catalog rather than assuming a repository directory is mounted.

Optional embedded files require the `embed` bundle and an explicit host filesystem root:

```nflow
@embed prompt "prompts/system.txt"
{ value: embed.prompt }
```

## 13. Approval, hooks, and event metadata

### Approval gate

```nflow
@approval review {
  role: reviewer
  reason: "release to production"
  expires: 1h
}

approval.review
```

Run with a matching token:

```sh
nflow run release.nflow --approval review --journal-dir .flow-state
```

File-backed resume is local to the journal process and is not a distributed lock service.

### Attach a registered hook

```nflow
@hook:hook.verify,observe.metrics
```

Every named hook must exist in the active Kernel registry.

## 14. Practical debugging checklist

1. Run `nflow catalog --flow FILE` and confirm every action, source, operator, directive, and modifier is mounted.
2. Run `nflow lint FILE` before debugging runtime behavior.
3. Use `nflow run -vv FILE` for live action names and `-vvv` for progress with explicit placeholders where intermediate payloads were omitted. For an intentional value dump, use `runtime.debug`; it writes JSON to stderr and passes the input through, so avoid placing it around sensitive data.
4. Use `nflow info FILE` for pipeline shape or `nflow explain FILE` for effective policies.
5. If a flow uses `@require`, verify the module/version and harness build output.
6. If an approval or idempotent flow behaves unexpectedly, use a fresh execution ID when the source or callsite layout changed.
7. Keep tests deterministic: use `@assert` for run contracts and `nflow test` with `@test` for suite-only checks.

## Source fixtures

The most useful executable examples are under:

- [`extensions/syntax/nflows/`](../extensions/syntax/nflows/)
- [`extensions/projection/nflows/`](../extensions/projection/nflows/)
- [`extensions/pipeline/nflows/`](../extensions/pipeline/nflows/)
- [`extensions/schema/nflows/`](../extensions/schema/nflows/)
- [`extensions/on_error/nflows/`](../extensions/on_error/nflows/)
- [`extensions/stream_ops/nflows/`](../extensions/stream_ops/nflows/)
- [`extensions/nodes_distribute/nflows/`](../extensions/nodes_distribute/nflows/)
- [`extensions/modifiers_core/nflows/`](../extensions/modifiers_core/nflows/)

For the complete implementation-backed syntax, continue to [`language-reference.md`](language-reference.md).
