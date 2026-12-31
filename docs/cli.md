# CLI and runtime

The `nflow` CLI compiles, runs, inspects, and packages `.nflow` files.
Install it with:

```sh
go install github.com/nexssp/flow/cmd/nflow@latest
```

The examples below use `nflow` directly. From a source checkout, use
`go run ./cmd/nflow <args>` instead.

---

## Initialize a project

```sh
nflow init [project_dir]
nflow init --bundle [folder]
```

`init` creates a starter Flow project in the current directory (or the supplied
directory). With `--bundle`, it scaffolds a Go extension bundle instead; the
default bundle folder is `./nexssflow`. Existing `workflow.nflow` and
`library.go` files are preserved rather than overwritten.

## Inspect macro expansion

```sh
nflow expand flow.nflow
nflow expand flow.nflow --macro=fetch_and_extract
```

`expand` shows macro expansions with their definition and invocation lines; it
does not execute the flow. Use `--macro=NAME[,NAME...]` to show only selected
macros.

---

## Run a flow

```sh
nflow run flow.nflow
nflow run flow.nflow '{"user_id": 42}'
nflow run flow.nflow --assert='result.ok == true'
nflow run flow.nflow --json > result.json
nflow run -vv flow.nflow
```

`run` accepts a `.nflow` file or an inline pipeline expression, an
optional JSON payload as a second argument (or on stdin), and the
following flags:

| Flag | Effect |
|---|---|
| `-v`, `-vv`, `-vvv` | Increasing verbosity: `-v` adds timing and a final trace; `-vv` prints live action names; `-vvv` adds explicit placeholders for omitted intermediate payloads. Verbose traces never show intermediate payload values. |
| `--assert=EXPR` or `--assert EXPR` | Evaluated after the run; exits 1 on failure. |
| `--json` | Emit the run result (or `--info` output) as JSON on stdout. Execution errors remain human-readable on stderr with a nonzero exit code; `--assert` may fail after the result has been emitted. |
| `--info` | Describe the pipeline instead of executing it. |
| `--journal-dir DIR` | Persist completed capability results (and idempotency responses) below `DIR`. Prints the execution ID to stderr for later replay. |
| `--execution-id ID` | Replay/resume using an existing journal identity; requires `--journal-dir`. |
| `--approval TOKEN` | Approve named `@approval` gates (comma-separated names or `all`). See [approval pause and resume](approval-resume.md). |
| `--preserve-stdin` | Do not consume piped stdin as workflow input; reserve it for an action or transport such as an MCP stdio server. |
| `--suppress-output` | Suppress the runner's final result on stdout. Output written directly by workflow actions or transports is unaffected. |
| `--types=strict` | Require a statically known type at compile-time boundaries, require request and response schemas on every invoked `@pipeline`, reject unknown named arguments and missing required nested fields, and check object-form pipeline inputs. This is compile-time analysis, not runtime request validation. |

When stdin is piped, `run` waits at most `NFLOW_STDIN_WAIT` (default 250ms,
`0s` waits indefinitely) for the first byte before continuing without stdin
input; a notice is printed to stderr whenever input is skipped this way. Once
a byte has arrived the read waits for EOF, so slow but live producers are
never truncated. Workflow stdin input, including `nflow fmt --stdin`, is capped
at 64 MiB; larger inputs must be passed through files. Environments that keep stdin open without sending data (some
CI runners, containers, editors) no longer stall the run.

For local testing of an in-process stdio transport, use
`nflow run server.nflow --preserve-stdin --suppress-output`: the first flag
leaves stdin to the transport and the second prevents the runner's final result
from being appended to its protocol stream. For production MCP stdio servers,
prefer a standalone build (`nflow build server.nflow -o ./bin/server`) and
launch that executable from the MCP client.

For example, run once and save the reported execution ID, then supply that
same ID with the same source name and journal directory to replay completed
steps:

```sh
nflow run flow.nflow --journal-dir .flow-state
# Replace this example ID with the exact value printed above.
nflow run flow.nflow --journal-dir .flow-state --execution-id flow-0123456789abcdef0123456789abcdef
```

Use a new execution ID when the workflow changes. Keep the source name and
callsite layout stable when resuming; a matching ID can replay a result
recorded for the same source position. A FileJournal is local to one process
for idempotency claim coordination and is not an execution-wide or distributed
lock service. Do not run the same execution ID concurrently, even within one
process, when repeating side effects would be unsafe.

If the file declares `@require`, the CLI builds or reuses a harness
binary that links the requested modules and runs the flow through it.
The harness is cached under `$XDG_CACHE_HOME/nflow/harness` (or the
platform equivalent). Changing only runtime-effective `@require` options
reuses the same compiled runner; the current options are supplied for each
invocation. Changes to linked module versions or source, the Flow driver,
native bundle set, Go toolchain, or effective Go build settings select a new
runner. Batch commands reject conflicting option sets for the same bundle
rather than choosing one file's configuration for the others.

Harness builds are release builds: symbols are stripped (`-ldflags="-s -w"`),
source paths are trimmed, VCS metadata is disabled, and only the native bundles
used by the source are linked. The cache is bounded to 10 GiB by default; when a
new runner would exceed the budget, least-recently-used runners are evicted.
Set `NFLOW_HARNESS_CACHE_MAX_BYTES` to change the byte budget (`0` disables
eviction). Set `NFLOW_HARNESS_CACHE_TTL` to a Go duration (for example `720h`)
to also evict runners that have not been used for longer than that age;
empty, `0`, invalid, or negative values disable age-based eviction. Build locks live in a separate `locks/` directory so cache entries
can be removed on Windows while no build holds them.

```sh
nflow cache info                 # show harness and toolchain cache roots, entries and sizes
nflow cache clean                # remove cached harness runners (default)
nflow cache clean --toolchains   # remove downloaded toolchains
nflow cache clean --all          # remove both
```

**Trust boundary:** the CLI is not a sandbox. A flow can invoke the capabilities
in its active registry, including shipped filesystem and process-execution
actions, and required Go modules run with the host process's permissions. The
CLI does not isolate filesystem or network access per flow. Run only trusted
flow files and review their `@require` modules; use operating-system isolation
and least-privilege credentials when executing untrusted workflows.

A successful run writes its result to `stdout` (`--json` selects JSON). A
failed run writes a human-readable diagnostic to `stderr`, even with `--json`.
At verbosity ≥ 1, Flow adds compile timing and payload-free call frames. If
runtime actions started, the execution summary also shows their status, names,
and durations; compile-time failures say that no runtime action events are
expected. Example runtime-failure output (durations vary; some frames omitted):

```
✗ Pipeline Execution Failed
  NotFound: record missing (stage: run)
  at flow.nflow:1:1
     1 │ runtime.fail(kind: "NotFound", message: "record missing")
       │ ^
  debug: code=NotFound stage=run
  call frames:
    1. run (execution failed) at flow.nflow:1:1
    …
  debug: compile finished in <duration>
─── EXECUTION TRACE ───────────────────────────────────────────────────────────
  STATUS ACTION                                DURATION   ERROR
  ✗      runtime.fail                         <duration> FLOW_ERROR: action failed; details om...
───────────────────────────────────────────────────────────────────────────────
         TOTAL                                <duration>
```

---

## Test a directory of flows

```sh
nflow test ./spec
nflow test                         # defaults to ./spec
```

`nflow test [directory]` discovers `.nflow` files one directory below the
target (for example, `spec/<scenario>/*.nflow`) and runs each through the
normal Flow execution path. Existing `@assert:` directives are evaluated as
part of each run; nested helper files are not treated as entrypoints. Every
discovered flow is attempted, and the command exits non-zero if any run or
assertion fails.

Test flows may also use `@test` for post-run checks:

```nflow
"ready"
@test: result == "ready"
```

`@test` accepts the same single-expression, block, and compact-list forms as
`@assert`, and uses the same result context and evaluator. The CLI mounts this
small extension only while `nflow test` runs a discovered flow; ordinary
`nflow run` and other commands do not recognize `@test`. Existing `@assert`
syntax and behavior are unchanged.

`task specs` remains available for compatibility and uses this command for the
repository's integrated suite. `task test:nflow` is an alternate focused task.

---

## Format Flow source

```sh
nflow fmt flow.nflow
nflow fmt --write flow.nflow
nflow fmt --check flow.nflow
nflow fmt --check --source-root . tests/fixtures/nflows/runtime.nflow
cat flow.nflow | nflow fmt --stdin
```

`nflow fmt` is the canonical formatter used by editor integrations. With one
named file and no mode flag it writes formatted source to stdout; with multiple
files, choose `--write` or `--check`. `--write` atomically replaces valid files
only. `--check` reports any file that differs and exits non-zero without writing.
With no file argument, `-`, or `--stdin`, the command reads stdin and writes
formatted source to stdout. Conflicting or ambiguous modes are rejected.

Filesystem `@include` paths are confined to the directory containing the entry
file by default. For a project whose entry files include shared modules above
their own directories, pass `--source-root DIR`; every entry and included file
must remain inside that directory. The same rooted filesystem checks still
reject absolute paths and traversal outside the declared root. `--source-root`
requires named files and does not change stdin formatting. If formatting needs
an external `@require` harness, that harness must also use a Flow version which
supports `--source-root`.

Parser failures include a file, line, and column when available; invalid files
are never rewritten. LSP-based editors receive the same source-positioned errors
as diagnostics. Formatting preserves comments, strings, opaque expression text,
and modifier order. Formatted output uses LF (`\n`) line endings; `--write` also
normalizes CRLF and lone-CR input to LF. It is not a substitute for `nflow lint`:
use lint to validate the fully preprocessed source, active registries, atom names,
and modifiers.

---

## Check a flow without running it

```sh
nflow lint flow.nflow
nflow lint ./flow/...
nflow lint --source-root . ./bundles ./nflows ./nexssflow
```

From the central examples checkout, run the same command against its `flow/` tree.

`lint` preprocesses each file, parses the pipeline, and validates every
atom and modifier against the active registry. It does not execute the
flow and does not fetch external payloads. It inherits every `@scope`,
`@profile`, and `@pipeline :profile` the runtime compiler would apply,
so a typo inside a scope block fails here the same way it fails at run
time.

Use `--source-root DIR` when linting files that use repository-level relative
`@include` paths, for example `nflow lint --source-root . ./bundles ./nflows
./nexssflow`. The root applies to in-process and external-harness linting;
absolute includes and traversal outside the declared root remain rejected.

`--types=strict` enables the same compile-time type strictness as `nflow run`:
untyped pipeline boundaries and statically unknown values become lint errors.

Three invocation shapes:

| Target | Behavior |
|---|---|
| A file | Single-file lint; prints `ok` or the diagnostics |
| A directory | Recurses into `.nflow` files, sorted |
| `./...` or `./path/...` | Go-style recursive discovery |

Batch runs print one JSON array covering every file. A clean batch
prints `ok (N files)`.

Discovery skips `.git`, `.hg`, `.svn`, `vendor`, and `node_modules`,
does not follow directory symlinks, and does not follow file symlinks
during a walk. A direct single-file argument may name a symlink.

Diagnostics are emitted as JSON. The exit code is 0 when the source is clean
or has only migration warnings (`kind: "warning"`); it is 1 if any non-warning
diagnostic is present. A warning-only run therefore prints its JSON diagnostics
but still succeeds:

```json
[
  {
    "file": "flow.nflow",
    "kind": "unknown_modifier",
    "message": "modifier :timetout is not registered"
  }
]
```

The linter is the same compiler pipeline the runner uses; if `lint`
passes, the syntax and registry surface are correct. Runtime behavior
depends on the input, not the linter.

---

## Explain a flow

```sh
nflow explain flow.nflow
```

`explain` prints the effective policy per atom, with attribution to the
scope, profile, or pipeline that produced each modifier.

```
flow.nflow

  @pipeline fetch  [definition]
    pipeline.fetch
      :tag=api             from pipeline fetch
    http.request
      :timeout=5s          from profile reliable
      :retry=3             from profile reliable

  [top-level]
  pipeline.fetch  [invocation]
    (no modifiers)
```

Every `file:line` position that appears in an error is also printed here
in a form terminals can hyperlink. `explain` is a static report; it
does not execute the flow.

Export the AST-derived lowering plan as Graphviz DOT or Mermaid when you need
a diagram. Both formats show the top-level graph and each `@pipeline` body;
the plan omits action argument values:

```sh
nflow explain --plan --dot flow.nflow > flow.dot
nflow explain --plan --mermaid flow.nflow > flow.mmd
nflow explain --plan --mermaid --mermaid-theme dark flow.nflow > flow-dark.mmd
```

`--mermaid` requires `--plan` and cannot be combined with `--json` or `--dot`.
Mermaid uses the light palette by default; `--mermaid-theme light|dark` selects
the palette and is valid only with `--mermaid`.

For projection nodes only, a simple map such as `{ email: .customer.email }`
gets a `reads` / `outputs` summary. Computed or dynamic projections are left
unlabeled. This is not general action data-lineage analysis; action payloads,
arguments, and literal values remain omitted.

---

## Inspect the pipeline shape

```sh
nflow info flow.nflow
```

`info` prints the pipeline's atoms in order, the description, and any
`@assert` directives:

```
📋 FLOW INSPECTION: flow.nflow
════════════════════════════════════════════════════════════

Description: Extract and reshape user
Asserts: 1
  • result.name == "Maksymilian"

⚡ Pipeline:
  [1] http.request
  [2] { projection }
  [3] runtime.noop
════════════════════════════════════════════════════════════
```

`info` is the quickest way to confirm which atoms a file actually calls
after preprocessing. It does not evaluate policies.

---

## Build a standalone executable

```sh
nflow build -o /tmp/my-flow flow.nflow
/tmp/my-flow
```

`build` produces a self-contained binary. Precompiled source-free generation is
the default: it emits Go for the supported Flow subset, builds a static Kernel
action graph, and does not embed the `.nflow` text or parse and compile Flow
source when the executable starts. The binary runs the flow when launched and
accepts JSON-object payloads, static workflow flags, and the core runtime
options below. Successful run output is clean JSON; unlike the regular CLI, the
standalone binary does not render a terminal-specific pretty view.

Use `--embedded` to opt out and embed the `.nflow` source (and any `@require`
modules) instead. The embedded program includes Flow's compiler and runner and
compiles the embedded source at startup, preserving the full language,
including `summary` and ad-hoc runtime `--assert` expressions. By default, the
builder links only native bundles used by the workflow; `--all-bundles`
includes the full native set. Binary size varies with the workflow, bundles,
target platform, and Go toolchain. `nflow run`, `nflow test`, and
`nflow self test` continue to use the interpreter directly.

### Source-free generated builds (default)

The default (and explicitly accepted `--precompiled`) mode supports a
deliberately limited language subset and emits Go that builds a static Kernel
action graph:

```sh
nflow build docs/examples/precompiled-literals.nflow -o ./bin/precompiled-literals
./bin/precompiled-literals --json
```

The supported top-level form is a sequence joined by `->` containing at least one
registered action and, optionally, constant value steps. Its nested expressions
may use the control-flow subset below. Scalar strings,
booleans, nulls, finite numbers, recursively literal arrays, and runtime
expression/reference values are supported as pipeline values. Actions may have
named arguments whose values are literals or
runtime expressions; nested objects and arrays may include object spreads, and
action argument lists may include `...` spreads. Each argument container is
materialized freshly for each execution. Ordinary named arguments overlay the
current map input; a scalar input is placed under `__root__`. Actions that
declare input isolation receive only their explicit arguments. Named
`@pipeline` calls may pass an explicit request object (including a whole-value
`.` reference), which is built at runtime and passed to the pipeline. Kernel's
`action.InvokeAny` remains responsible for converting those request maps to the
action's typed request.

### Control flow and compound expressions

Precompiled pipelines can also contain named `parallel { label: expression, ... }`
branches, `&`-joined parallel branches, `if` expressions, ternary expressions,
and `as` bindings around supported steps. Nested `->` pipelines are supported
inside these branches when every child expression is in the generated subset.
For example:

```nflow
@require runtime
parallel {
  selected: if (true) { "yes" } else { "no" },
  joined: (["left"] & ["right"]),
  ternary: (true ? "then" : "else"),
  two_arm: (true ? "then only"),
  bound: "seed" as named -> runtime.noop,
  nested_pipe: if (true) { "nested" -> runtime.noop },
} -> runtime.noop
```

An `if` condition may be the literal `true` or `false`, or a dynamic expression
lowered by the same direct-Go generated expression subset used by precompiled
projections. This includes current-payload, original-`input`, and lexical-binding
paths; `!`/`not`, `&&`/`and`, `||`/`or`, comparisons, ordering comparisons, and
arithmetic; supported collection/string builtins; and calls to supported
source-local `@func` declarations. The generated program reads these values
directly; it does not parse or run an expression VM at startup. Dynamic
conditions are evaluated once and must return a concrete boolean, as in source
execution. Condition errors remain validation errors with their cause; only the
selected branch runs, and a false `if` without `else` passes through its current
input unchanged.

Unsupported expression nodes or functions outside that generated subset fail
with a source-positioned build error. Both `if` branches are lowered during the
build, so an unsupported construct in an untaken branch still fails the build. A
ternary may use either `condition ? then : else`
or `condition ? then`; the two-arm form returns `nil` when its condition is false.
`as` bindings preserve the binding wrapper for supported steps; action arguments
and spreads support runtime expressions and references.
The fallback operator `primary || fallback` is lowered as well: the fallback runs
only when the primary fails, and each arm gets an isolated child expression
scope matching source execution.

The control-flow subset also lowers bounded `loop(body) until(condition)`
iterations (at most 15 turns), ordered `each` / `each :concurrency=N` fan-out,
first-success `race { ... }` candidates with sibling cancellation, and
`let name = expression` bindings that preserve the current payload. `@scope`
line spans are resolved at compile time so their modifiers apply only to
enclosed atoms. Declarative atom prompt (`@...`), target (`#...`), and exclude
(`~...`) metadata is carried into generated action request maps. Embedded Flow
values inside supported projections, including nested `if` expressions, are
lowered into lazy generated callbacks, and generated projection spreads merge
their object sources in source order.

### Static `@schema` subset

Precompiled builds support a deliberately narrow schema path: declare a schema,
require the built-in `schema` bundle, and call its `Name.validate` action directly
in the top-level pipeline. The builder emits a static validator action and filters
the compiler/materializer bundle from runtime registration:

```nflow
@require schema
@schema Profile {
  Name! string `json:"name" default:"guest" validate:"min=2"`
  Age uint8 `json:"age" default:"18" validate:"gte=0"`
  Active bool `json:"active" default:"true"`
  Metadata any `json:"metadata"`
}
Profile.validate
```

Build and run it with an object payload:

```sh
nflow build docs/examples/precompiled-schema.nflow --precompiled -o ./bin/precompiled-schema
./bin/precompiled-schema --json '{"name":"Ada"}'
```

Supported field types are built-in `string`, `int`/`uint` integer types,
`float32`/`float64`, `bool`, `any`, `interface{}`, `duration`, and `secret`;
pointers (`*T`), slices (`[]T`), maps (`map[string]T`), `@enum` fields, and
nested or embedded schemas are also lowered, including nested schemas imported
through an `@include` alias. The only supported field tags are `json`, `default`,
and `validate`. Defaults apply only when a JSON key is absent; an explicit empty
string, zero, `false`, or `null` is preserved. Typed and symbol-backed defaults
are resolved at build time. A `!` field marker requires key presence only, while
`validate:"required"` also uses the validator's non-zero rule. Type checks, enum
membership, pointer nullability, secret normalization, and validation tags use
the same parser-free runtime implementation as ordinary source validation.
`any` defaults retain the source behavior: parse valid JSON, otherwise keep the
raw string.

The static path accepts plain `Name.validate` calls with the current input
object, and now also lowers the generic `schema.validate` action with its
compiled schema registry. When `schema.validate` omits `payload`, it validates
the current input. It rejects direct-input overrides, extra field tags, struct
fields that do not resolve to a declared `@schema`, and schema pipeline boundary
modifiers. Each unsupported declaration fails the build at its field position.
These limits are intentional rather than silently ignored behavior.

Typed `@pipeline` signatures use the same generated schema subset. A declaration
such as `@pipeline handle(request: Request): Response` lowers request
defaulting/validation and response validation into the generated program, and
binds the named request parameter into the pipeline body. Prefix a request or
response type with `!` to reject unknown fields at that boundary, and use
`[]Type` / `![]Type` for array contracts. Output-only pipelines use `()` and
declare only the response type. Request/response schemas outside the generated
field subset, direct-input pipeline calls, and the removed legacy boundary
modifiers are rejected at build time with source-positioned diagnostics.

### Static `@on_error` subset

Precompiled builds support static `@on_error` routing for the whole pipeline.
The short form and an `else`-only block remain unconditional catch-all routes.
Conditional blocks support ordered `when` rules with conditions from the same
direct-Go expression subset used by precompiled projections. Conditions can read
`error.kind`, `error.message`, `error.cause`, `error.details`, and `input`, use
string kind symbols such as `xerr.KindTimeout`, boolean/comparison/string
operators, array membership, and source-local `@func` declarations supported by
the generated expression subset:

```nflow
@on_error {
  when error.kind == xerr.KindTimeout -> error.info
  when error.kind == "NotFound"      -> error.passthrough
  when error.message contains "invoice" && error.kind != xerr.KindValidation -> error.info
  else                                 -> error.passthrough
}
runtime.fail(kind: "Validation", message: "example failure")
```

The runnable copy is `docs/examples/precompiled-on-error.nflow`:

```sh
nflow build docs/examples/precompiled-on-error.nflow --precompiled -o ./bin/precompiled-on-error
./bin/precompiled-on-error --json '{"request":"demo"}'
```

The generated wrapper uses the same recovery implementation as source execution:
it does not recover caller cancellation, invokes the target with the original
pipeline request, exposes the recovered error to `error.info` and `error.reraise`,
and joins a recovery failure with the primary error. Rules are checked in source
order and the first matching condition wins. The `else` clause is optional; if no rule
matches and no `else` target exists, the original error propagates unchanged. The
selected targets must be available in the generated action registry. Evaluation
errors or non-boolean condition values behave as a non-match, matching source
execution. Expression nodes or functions outside the generated subset fail at
that rule's source position instead of being evaluated at runtime. Exact
`error.kind == ...` rules lower to typed kind/target values; other conditions
lower to direct Go predicate functions. The generated runtime does not include
the directive parser or expression VM.

The postfix expression guard `expr ? on_error { xerr.KindTimeout -> ..., else -> ... }`
and its short form `expr ? on_error target` are lowered as well. Each recovery arm
is a generated action and receives the same error environment as source execution,
including error metadata and the original request.

### Compile-time `@macro` expansion

Precompiled builds expand `@macro` declarations and macro invocations during
compilation before lowering the resulting Kernel graph. Macro declarations are
compile-time-only and are not linked into the generated runtime. An expansion is
subject to the same generated subset checks as handwritten source, so an
unsupported expanded construct fails with its source-positioned diagnostic.

### Compile-time `@pipeline` lowering

Precompiled builds lower `@pipeline` declarations into their generated Kernel
calls. A pipeline call runs in a fresh expression scope whose `input` is the
pipeline call input, matching source materialization; nested pipeline calls are
lowered recursively and recursive cycles are rejected with a source-positioned
error. Typed `@pipeline` signatures are lowered for the generated schema subset:
request types apply defaults and validate before the body, the request parameter
is bound in the body scope, response types validate without defaults, `!`
enforces per-boundary unknown-field rejection, and `[]Type` / `![]Type` select
array contracts. Pipeline declaration/call modifiers and argument-bearing
pipeline calls are lowered to generated Kernel modifier and explicit-request
actions. Imported namespaced pipelines (such as
`module.pipeline.name`) are not yet lowered and are rejected at build time.

Precompiled builds also lower the Kernel-owned action and pipeline modifiers from
`modifiers_meta`, `modifiers_core`, and `modifiers_auth`: metadata
(`:name`, `:desc`, `:description`, `:example`, `:status`, `:tag`, `:scope`,
`:read_only`, `:audit`, `:debug`, `:deprecated`, `:strict`, `:lenient`),
execution policies (`:timeout`, `:retry`, `:concurrency`, `:cache`, `:coalesce`,
`:dedup`, `:idempotent`, `:rate_limit`), and identity guards (`:auth`, `:role`,
`:perm`, `:feature`). `@hook` names are preserved in generated metadata and
attached through the generated runtime bundle. Other modifiers, including
`resilience`’s `:circuit_breaker`, remain outside the generated subset.

Precompiled programs also lower ordered `match` expressions (subject
expressions, equality/predicate/relational arms, default arms, and symbol
literals in arm bodies) and the `all`, `any`, `none`, and `one` collection
predicate builtins. `@profile` declarations and `@const` / `@const.load`
directives are resolved at compile time; their expanded modifiers and values are
baked into generated code without linking their Flow directive bundles.

### File-local `@symbols` subset

Precompiled builds preserve top-level file-local namespaces whose values are
identity strings, explicit strings, or typed `string`, `int`, `float64`, `bool`,
and `duration` scalars. These values may be used in supported static pipeline
values and action arguments, including nested maps and arrays. The generator keeps
typed values as native Go values rather than converting them to text:

```nflow
@symbols policy {
  role: "reviewer"
  attempts: int = 3
  rate: float64 = 1.25
  enabled: bool = true
  timeout: duration = 5s
}

runtime.noop(value: {
  role: policy.role,
  attempts: policy.attempts,
  rate: policy.rate,
  enabled: policy.enabled,
  timeout: policy.timeout,
})
```

Generated metadata contains only the declared local namespaces, and the
parser-free `symbols` runtime wrapper installs them through the same local-symbol
context used by source execution. A local `@include` may reference a declaration-only
child module containing `@symbols` (and may itself include further declaration-only
modules); the generated build hashes the child graph and preserves each namespace.
Executable child Flow bodies and `bundle://` imports are rejected at their source
positions rather than being flattened into a different scope.

The builder rejects unresolved references and expressions, object spreads, dynamic
direct input, unsupported modifiers, custom Flow pipeline declarations, unsupported
source imports, flags, and other unsupported directives rather than silently
omitting them. TCLI command routing is not retained. `@require` supports both
in-process native bundles and external local or remote modules (including loose
`./bundles/*` packages): external bundles are resolved through the cached
harness during compilation and mounted in the generated binary through their
runtime-only bundle subset. `@version`, `@description`, and the compile-time
`@nflow_version` check are supported.

Lowering coverage across the repository's self-test fixtures can be inspected with
`task parity:precompiled` (or
`go test ./builder -run '^TestPrecompiledSelftestLoweringParity$' -count=1 -v`).
The runner reports the percentage of eligible fixtures that lower to
syntactically valid generated Go, separates fixtures that cannot compile under
the shipped native bundle set (for example those needing selftest-only
bundles), and fails if the lowered count regresses below its checked-in
baseline.

`@assert` directives are lowered at build time to direct Go checks using the
generated expression subset. They run after the program completes against the
same result environment as source execution (`result`, `__root__`, top-level
result fields, `duration_ms`, `actions`, local `@symbols`, and supported
`@func` calls), preserve source-mode assertion output, and exit with status 1
when an assertion fails. Ad-hoc `--assert=...` CLI expressions remain rejected
in precompiled executables.

Inline `assert(condition, message)` guards are also lowered to generated actions
with source-mode condition evaluation, static or expression messages, and
`Validation` errors on failure. A pipeline consisting only of a literal or
projection value is supported and returns that generated value.

Stream pipelines are lowered into parser-free generated stream actions: stream
sources (for example `fs.walk` and `io.stdin`), stream operators (`fs.filter`,
`fs.read`, `fs.sort`, `stream.*`, and the other registered operators in allowed
runtime bundles), and the `collect` boundary are emitted as a generated stream
segment rather than unary actions. Operator modifiers and arguments (such as
`:ext="txt"`, `:by="rel_path"`, `:path="..."`, `:concurrency=2`) are passed to the
parser-free operator constructors. Ordinary actions from the same bundles remain
supported.

The precompiled runtime bundle allowlist is currently `runtime`, `goactions`,
`progress`, `console`, `fs`, built-in `external`, `io`, `stream_ops`, `on_error`,
`symbols`, and `hook`; compile-time-only requirements (including `syntax`,
`projection`, `func`, `schema`, `require`, `description`, `flow_version`, `include`,
`config`, `macros`, `assert`, `pipeline`, `modifiers_core`, `modifiers_meta`,
`modifiers_auth`, `retry`, `constants`, `scope`, `match`, `loop`, `approval`, `embed`, and
`pool`) are filtered from the generated runtime configuration. When a supported
schema validator is used, the generated program links only
`extensions/schema/runtime` for its static action. The `external` entry exposes
Flow's built-in `external.exec` and `http.request` actions. External local or
remote `@require` modules and loose local packages are resolved during the
compile stage through the cached harness, then mounted in the generated binary
through `compiler.RuntimeBundleFromBundle`, which keeps only the runtime library,
hooks, file resolvers, argument schemas, event specs, pipeline wrappers,
services, and shutdowns while dropping compile-time directives, modifiers,
primaries, operators, materializers, and fixtures. Native-only generated builds
use the `flow_precompiled` build tag. External-precompiled builds instead set
`flow_external_precompiled` for built-in registration files, leaving the normal
build tags visible to third-party adapters unchanged. Any tags already set in
`GOFLAGS` are merged into the explicit build-tag list. The generated binary integration test checks that their
full `Bundle` factories and embedded fixture roots are absent from its symbol
table; runner tests exercise the mounted runtime actions, stream sources,
operators, and expression-backed stream configuration. The `symbols` wrapper
installs generated file-local namespace metadata without parsing source.

Control-flow lowering also covers `loop`/`each`, `race`, `let`, `@scope`,
`@approval` (including suspension and durable resume with `--approval`),
`@pool`, `@config.load`, and `@enum`. These behaviors depend on compiler
contributions and metadata that the generated program preserves without linking
the Flow parser.

Runtime registration does not widen the generated language subset: operators,
sources, modifiers, and other syntax not lowered by the builder still fail
closed. Ordinary source builds use the untagged registration files, preserving
full fixture filesystems and source-only metadata for `@require` resolution. The
generated graph is assembled from Go and reused across executions; action
capabilities still use the normal per-execution resolver and runner lifecycle.
This removes runtime Flow parsing and compiler-based graph reconstruction for
the supported subset. Source-embedded builds remain available with
`--embedded` when the full language, `summary`, or ad-hoc runtime `--assert`
expressions are required.

Precompiled executable options and boundaries:

| Option or input | Behavior |
|---|---|
| `--json` | Suppress the version banner; successful run output is JSON. |
| `--suppress-output` | Suppress the runner's final result on stdout. Direct writes by workflow actions remain visible. |
| `--info` or first argument `info` | Print the generated program's retained description and action names without running it. No TCLI routing occurs. |
| `-v`, `-vv`, `-vvv`, `--verbose` | Print timings and a payload-free execution trace. |
| `--journal-dir DIR`, `--execution-id ID` | Use the runner's durable journal and resume identity behavior. |
| `--approval TOKEN` or `--approval=TOKEN` | Grant named `@approval` gates, or all gates with `all`. |
| `--help`, `-h`, `help`; `--version`, `version` | Print generated-runtime help or binary metadata. `help <command>` and `<command> --help` print that command's flags, positionals, defaults, and usage. These are built-in commands, not workflow routes. |
| `--assert=EXPR` or `--assert EXPR` | Rejected: generated builds do not include Flow assertion evaluators. |
| `--preserve-stdin` | Accepted. Generated executables do not consume stdin as workflow input, so piped input remains available to actions or transports such as `io.stdin`. |
| Workflow flags | Declared statically from `@flag.NAME` references, `@config` fields carrying `:cli="alias,..."` metadata, and request-schema fields carrying `cli:"alias,..."` metadata. A command's `@flag` references and schema flags are scoped to that command; `@config` flags are shared. Definitions are emitted as Go structs; argv is bound without a Flow parser using transport/tcli rules (`--flag=value`, `--flag value`, `-alias value`, booleans, repeats, and `--`). |
| Positional values | Accepted for `@arg.N` references and request-schema fields tagged `cli:"positional"` or `cli:"args"`; missing required arguments and unexpected extra positionals are rejected. JSON-looking tokens are bound as positionals after an explicit command while it still accepts one; before any explicit command they remain JSON payload, and `--` forces one into a default command's positional. Slice fields split comma-separated values for both flags and positionals; pass such values through JSON when commas are part of one element. |
| Unknown flags | Rejected with `unknown flag: -NAME`; the CLI binder package is linked only when the workflow declares `@flag`, `@arg`, or `:cli` metadata. |

Input is supplied as a JSON object argument, static workflow flags, and
declared positional arguments. `@flag.*`, `@arg.N`, and `@config.*` values
remain strings. A `@config` field with `:cli` aliases uses its declared default
unless a matching flag overrides it at run time. Request-schema fields are
coerced before validation: booleans, signed and unsigned integers, floats,
durations, string and typed slices, and enum wire strings are supported. For a
command whose pipeline declares a typed request schema, explicitly supplied CLI
values override JSON payload members, which override schema defaults; required
request fields are checked after this merge. Assertion evaluation and
application-specific features outside the generated subset require `--embedded`
or `nflow run`.

The generated help output lists the statically baked flags, commands, and
positional arguments directly. Pipeline `:cli="command|alias:description"` and
`:cli-root="description"` annotations are emitted as static command definitions;
a declared command token is accepted by the generated binder (and a declared
`version`/`--version` command suppresses the built-in version shortcut). Every
declared command's target pipeline is lowered into the generated executable and
selected at run time, regardless of whether the command pipeline is top-level.
The top-level AST is not executed when commands are declared, so a listener such
as `tcli.listen` does not need to be lowered for `:cli` routing. One command may
be marked as the default with `:cli-root`; without a match or a default, the
generated CLI requires a command. Unsupported command request shapes, such as an
array request schema, fail the build with a diagnostic.

Build options:

| Flag | Effect |
|---|---|
| `-o FILE` | Output path. Defaults to the source filename without extension. |
| `--debug`, `-d` | Keep debug symbols. |
| `--no-trimpath` | Keep full source paths in the built executable. |
| `--all-bundles` | Link all native bundles, not only those selected for the workflow. |
| `--embedded` | Opt out of precompiled generation and embed the `.nflow` source instead. Supports the full language, `summary`, and ad-hoc runtime `--assert`. |
| `--precompiled` | Explicitly select the default source-free Go generation for the supported subset above; applies the generated-only runtime registration tag. |

Build flags may precede or follow the input path. `--output FILE` and
`--output=FILE` are also accepted; an empty or missing output value is an
error. The output must not refer to the source workflow, including via a
symlink or hard link.
The default build runs `go build -mod=mod` in a temporary directory containing
generated Go and a generated `main.go`; `--embedded` stages the embedded source
instead of the generated program. Go resolves modules during this build;
dependency-resolution errors stop it. It defaults to the host platform; for
cross-compilation, set `GOOS` and `GOARCH` when invoking `nflow build`.
The temporary build directory is removed when the command returns.

For reproducible release-mode binaries, set `SOURCE_DATE_EPOCH` to the same
non-negative Unix timestamp (whole seconds) for each build. This overrides
inherited build-time metadata. Reproducibility also requires the same source,
Go toolchain and target settings, and pinned versions for remote `@require`
modules; an unpinned branch or moving selector can resolve to different code.

---

## List and show capabilities

```sh
nflow list
nflow list fs
nflow list --json > catalog.json
```

`list` prints every atom, source, operator, modifier, and directive the
compiler knows about. A pattern filters by substring on name,
description, or tag. `--json` emits the catalog in machine-readable
form. `--flow FILE` loads `@require` bundles from `FILE` before listing,
so the surface matches what that flow sees.

```sh
nflow show fs.walk
```

`show` prints details for one capability: description, tags, scope,
typed request and response fields, and the example payload if the
bundle declares one. It accepts the same `--flow` flag.

`nflow show example` documents the JSON syntax for source-defined request
samples. Add `:example='{"account_id":"acct-demo"}'` to an action or pipeline
declaration, then use `nflow explain flow.nflow` to see the sample with the
source. Typed action requests and typed `@pipeline` signature examples are
validated during compilation; the sample is metadata, not a runtime payload,
and applying it does not execute the action.

```sh
nflow catalog > catalog.json
```

`catalog` is `list --json` without the rendering path. Use it when
you want the full surface as JSON.

---

## Self test

```sh
nflow self test
```

Every bundle ships its own coverage: inline features and `.nflow`
fixtures. `self test` runs them all in-process and reports a pass/fail
line per feature:

```
▸ MACROS  13 features
  ✓  basic expansion                    1.02ms   126c 10r
  ✓  parameterless expansion            0ns      125c 10r      macros/nflows/basic.nflow
  ...
```

Narrow with one or more case-insensitive substring filters:

```sh
nflow self test macros           # features whose section or name contains "macros"
nflow self test loop assert      # OR of both filters
```

Options:

| Flag | Effect |
|---|---|
| `--verbose` | Print the DSL for failing features |
| `--json` | Emit a machine-readable report instead of the live checklist |
| `--save-baseline` | Write `.nflow_selftest_baseline.json` for regression detection |
| `--no-color` | Disable ANSI output |

Exit code is 1 when a selected feature fails and 2 when no features match.
Explicitly skipped features do not make the CLI return a failure; the
repository's `TestAllNFlowConformance` gate below additionally requires zero
skips and a passing result for every discovered feature.

When changing fixture discovery, inventory wiring, or parser syntax in this
repository, these focused Go checks exercise the corresponding gates without
running the full repository suite:

```sh
go test ./native ./cli/selftest -run '^(TestSelftest_|TestAllNFlowConformance$)' -count=1 -v
go test ./extensions/embed -run '^TestHostRootNFlowFixture$' -count=1
go test ./compiler -run '^Test(Parse|Parser|SubParse|ApplyAll|ValidateModifier|ModifierTable|NewModifierTable|DiscoverFixtures)' -count=1
```

Run them from the repository root with the Go version specified in `go.mod`.
`TestAllNFlowConformance` executes the same native/optional-bundle fixtures as
`nflow self test`, and additionally rejects skipped or missing results. The
separate embed test supplies the host filesystem root that its fixture needs.
Use `task specs` to execute integrated acceptance scenarios and `task lint:nflow`
for their static lint gate.

---

## Benchmark built-in scenarios

```sh
nflow self bench [filter...] [--path FILE_OR_DIR] [--iterations N] [--warmup N] [--profile] [--cpu-profile FILE] [--json] [--list]
```

`self bench` measures whole `.nflow` scenarios, reusing the sampling and
latency-summary primitive used by `bench.run`; it does not benchmark the
`bench.run` action itself and is not a correctness gate. Use `nflow self test` for feature-correctness coverage.
Benchmarks run locally and the built-in scenarios do not call external services.

With no `--path`, the command discovers embedded scenarios recursively from
`cli/selfbench/scenarios`, including every `*.nflow` file. Add a scenario there
as a `.nflow` file (or nested folder) to include it in the built-in set; rebuild
the CLI for that embedded change to take effect. Alternatively, `--path` selects
a single file or a directory on disk and **replaces**, rather than extends, the
default embedded set. Custom scenarios can therefore be benchmarked without
rebuilding:

```sh
nflow self bench --path ./bench-flows
nflow self bench --path ./bench-flows/parse.nflow parse
```

Zero or more filters match case-insensitive substrings in scenario paths,
relative to the selected scenario root; multiple filters are ORed. For example,
`nflow self bench parse setup` selects paths containing either `parse` or
`setup`. `--list` prints the selected scenarios without compiling or executing
them.

| Option | Default and behavior |
|---|---|
| `--path FILE_OR_DIR` | Use one custom `.nflow` file or recursively discover `*.nflow` files below a directory instead of embedded scenarios. |
| `--iterations N` | Number of measured warm iterations; default `50`, allowed range `1..1000000`. |
| `--warmup N` | Number of unreported warmup iterations; default `3`, allowed range `0..1000000`. |
| `--profile` | Add a nested action call tree for measured warm runs, including calls, final errors, retries, inclusive wall time and self wall time. Hook overhead is included in those timings. |
| `--cpu-profile FILE` | Save a Go CPU pprof file for measured warm runs and print a readable `go tool pprof -top` summary without attaching the action-tree hook; select exactly one scenario. An existing file at `FILE` is replaced. |
| `--json` | Emit the benchmark report as JSON. |
| `--list` | List matching scenario paths and do not execute them. |

For each scenario, `compile_ms` measures in-process compile/setup time and
`first_run_ms` measures its first execution. **`first_run_ms` is not an OS or
process cold-start measurement.** Warm-run metrics exclude warmup and report
minimum, maximum, mean, p50, p95, and p99 latency, runs per second (`rps`), and
errors. The text report graphs time for compile, first run, and average measured
warm execution, alongside Go heap allocation counts and bytes for compile, first
run, warmup runs, and measured warm runs. These are cumulative allocated bytes,
not live heap size or process
RSS; phase counters are process-wide deltas and include a small amount of bench
harness bookkeeping.

With `--profile`, the report shows a nested tree of action and stream invocations.
`total_ms` is inclusive wall time, including descendants. `self_ms` subtracts the
union of direct child spans, so overlapping siblings are not double-subtracted;
it is **exclusive wall time, not exclusive CPU time**. Calls count observed action
starts; errors count invocations whose final completion callback reports failure,
and retries count retry callbacks. Timing hooks add overhead, so compare profiled
runs with other profiled runs rather than treating them as uninstrumented latency.

`--cpu-profile FILE` starts Go's process-wide CPU profiler around measured warm
iterations without enabling action-span hooks, writes a standard pprof artifact, then invokes `go tool pprof -top`
for the text summary. The profile comes from the same process running the
scenario, which lets it reveal CPU work inside composite actions. The summary can
be unavailable if the Go tool or symbols are missing; the pprof file is still
saved. CPU profiling adds overhead and profiles only the warm measured window,
not process startup, compilation, or first-run setup. This profiling slice is
CPU-only; it does not collect a heap profile.

Allocation counts and bytes remain process-wide phase deltas (cumulative Go heap
allocations, not live heap or RSS); they are not apportioned to individual actions.
The profile covers registered actions and streams, not every expression operator
or internal compiler step. Each scenario is compiled once; repeated executions
reuse its compiled program and any retained cache/state, but receive fresh payload
maps and execution identities. Timed samples include the normal runner execution
wrapper; they are not isolated action-call timings. `@assert:` directives are
checked by scenario tests, not in the timed benchmark loop. The JSON report schema
is version `2`. Baseline comparisons and threshold gates are not part of this
profiling slice. A benchmark failure returns exit code **1**. Invalid flags, an
ambiguous CPU profile selection, or no matching scenarios return **2**; a
successful run or `--list` returns **0**.

Treat custom `.nflow` files as untrusted code: like `nflow run`, benchmarking a
custom flow may cause arbitrary effects allowed by its actions. Warmup and
measured iterations repeat the scenario, so flows that call external services,
write files, or trigger other side effects may do so many times; use only flows
you trust and account for those effects. Scenario file discovery rejects
symlinks. Custom flows use the capabilities linked into the current binary;
`self bench` does not build a new `@require` harness. In JSON mode, scenario
stdout is redirected to stderr to keep the report parseable.

---

## Update project version references

```sh
nflow update --dry-run   # list what would change
nflow update             # rewrite the project to the running nflow version
nflow update ./flows     # limit the scan to a directory
```

`update` walks the current directory (or the supplied paths) and rewrites
NFlow version references so they name the version of the running `nflow`
build. With `nflow` v0.139.1 the project is moved to `0.139.1`:

- `@nflow_version` constraints become `==0.139.1`-style pins. The leading
  comparison operator and optional `v` prefix of the first term are
  preserved (`>=0.127.2` becomes `>=0.139.1`, `>=v0.120.0` becomes
  `>=v0.139.1`); upper bounds (`<`, `<=`) become an exact `==` pin, and
  multi-term constraints collapse to their first operator.
- Versioned `@require` selectors of modules owned by
  `github.com/nexssp/flow` (for example
  `github.com/nexssp/flow/extensions/embed@v0.139.0`) move to the running
  version. Other modules and unversioned requirements are left alone; use
  `nflow require update` to move third-party `@require` selectors to their
  providers' latest versions.
- `nflow.lock` pins are rewritten to the running release.

Hidden directories (`.git`, `.vscode`, ...), `node_modules`, and `vendor`
are skipped. `--dry-run` (`-n`) reports the changes without writing any
file. Files are written atomically and keep their permissions; review or
revert the result with your version control system. `@require`
selectors are rewritten through the parsed directive spans, so quotes,
attached selectors, aliases, and option blocks are preserved; sources
that cannot be preprocessed still get a line-based rewrite of flow-owned
selectors and `@nflow_version` lines.

`update` needs a release build of `nflow` to know which version to apply;
development builds report an error instead. The command never bumps or
pushes release tags — see [releases.md](releases.md#release-process) for
the release workflow.

---

## Update the CLI binary

```sh
nflow self up
```

`self up` downloads the latest stable release archive for the current
platform from GitHub Releases, verifies it against the published SHA-256
checksum manifest, and atomically replaces the running `nflow`
executable (`--force` reinstalls even when already up to date).
Development, dirty, or pseudo-version builds are always installed
because they cannot be compared reliably. Progress is reported on
stderr, for example `updating nflow v0.139.0 -> v0.139.1...` followed by
`✓ updated nflow: v0.139.0 -> v0.139.1 (<path>)`, or
`nflow v0.139.1 is already up to date (latest v0.139.1).` when nothing
needs to change. Use `nflow version check` to
only report availability. During development, pass `--from-source` to
rebuild from the local source tree with VCS metadata embedded (`$GOBIN`
or `$GOPATH/bin`).

---

## Shell completion

```sh
nflow completion bash > ~/.local/share/bash-completion/completions/nflow
nflow completion zsh  > "${fpath[1]}/_nflow"
nflow completion pwsh | Out-String | Invoke-Expression
```

Completion scripts are static: they list commands and flags, not
registry contents. For capability completion, use `nflow list` and feed
the output into your editor's completion source.

---

## Version

```sh
nflow version
```

Prints version, commit hash, build time, Go version, and platform. When
the binary was installed with `go install` or built without linker
flags, the values come from the module and VCS metadata Go embeds
automatically. This command and its `--version` / `-v` aliases stay offline.

```sh
nflow version check
```

Explicitly queries the [latest stable GitHub release](https://github.com/nexssp/flow/releases/latest)
using the public Releases API (10-second timeout). Prints current/latest versions
and, only when a newer stable release is found, prints the exact `go install`
command using its tag.

For a version-neutral installation instead, use:

```sh
go install github.com/nexssp/flow/cmd/nflow@latest
```

Go's `@latest` follows module version selection and may differ from GitHub's
latest stable release. Go installs into `GOBIN` or `GOPATH/bin`; check that this
is the `nflow` on your `PATH`. To install the exact release reported by the
check, use the tag in the command it prints.
Prebuilt-binary users can instead download and verify the matching
[release archive](releases.md#download-and-verify), or run `nflow self up`
to replace the running binary with the latest stable release (checksum
verified). GitHub's latest published stable release is the source,
not unreleased tags or prereleases.

Development, pseudo-version, git-describe, and unknown builds are identified
without claiming an update is available. A network/API failure (including rate
limits), absent release, or invalid release response prints `Latest: unavailable`
and explains that availability could not be determined; exit status is **1**.
A completed lookup returns **0**, whether or not an update is available or the
current build can be compared. Invalid usage returns **2**.

---

## Limitations and direction

There is no first-class `nflow mcp <file.nflow>` command yet; that direction is
deferred while the Flow-to-transport dependency boundary is unresolved. The
transport-agnostic `--preserve-stdin` and `--suppress-output` flags are the
interim path. Use `nflow run` with both flags for local testing, or build a
standalone server and launch it from the MCP client for production.

## Extension bundles

A `.nflow` file loads external code with `@require`:

```nflow
@require github.com/example/fancy@v1.2.3
@require ./local/helpers { prefix: "DEMO" }
```

If any required module is not linked into the current binary, `run`,
`lint`, `list`, `show`, and `explain` build a harness binary that
links exactly the declared modules. The cache key tracks linked-code inputs,
not runtime `@require` option values: changing only an option reuses the same
binary, and the new option map is applied when that process starts. A module
version/provider or source change, native bundle-set change, driver change, or
effective Go build-setting change selects a different cached runner. Batch
format, lint, and LSP invocations with conflicting options for one bundle fail
closed because their shared process cannot safely apply two configurations at
once.

Harness runners are cached per key; the LRU budget defaults to 10 GiB and is
controlled by `NFLOW_HARNESS_CACHE_MAX_BYTES`. Optional age-based cleanup is
controlled by `NFLOW_HARNESS_CACHE_TTL`. Use `nflow cache info` to inspect
the cache and `nflow cache clean [--harness|--toolchains|--all]` to reclaim space.

For external-module `nflow run` calls, the CLI may use a thin runner when
the command is exactly `nflow run FILE [JSON_OBJECT] [--json]`, stdin is a
terminal, and either stdout is redirected or `--json` is present. A plain
interactive run without `--json` stays on the full CLI harness so terminal
output keeps its existing pretty, colored rendering. With `--json`, terminal
stdout is eligible for the thin runner and both paths emit compact JSON. The
fast path is not selected for piped stdin, other subcommands, or additional
flags such as `--assert`, `--info`, `--journal-dir`, `--execution-id`,
`--approval`, or verbosity options; those use the full CLI harness. This
conservative stdin check intentionally sends even an empty pipe to the CLI
harness so input is never silently ignored. If a thin runner detects
unsupported conditions, it exits with the fallback sentinel and the CLI
retries through the full harness.

The fast path uses the same execution-failure heading and positioned source
snippet as the CLI. Verbosity flags are outside the fast-path boundary and use
the full CLI harness; as with a normal CLI run, `-v` or higher enables the
execution trace.

To repeat the thin-versus-CLI harness measurements, run `task bench:harness`.
The cold-build benchmark uses the same tiny `@require ./helpers` flow for
both modes, gives each mode a fresh runner cache and a separate empty Go
build cache, and reports binary size. The warm-run benchmark starts each
already-built harness 50 times and reports per-process latency. The module
download cache is shared, so first-time network downloads are not part of
the cold-build comparison. `NFLOW_HARNESS_TIMINGS=1` reports preparation
and resolution separately from generated-module setup and Go build; the
reported phase sum excludes cache lookup/locking and process execution.

Previously measured on the `nexssflow` adapter (with module downloads
excluded): a cold Go cache and fresh runner cache took 62.914 s for the CLI
harness and 29.946 s for the thin harness; with a matched warm Go cache and
fresh runner cache, builds took 7.401 s and 5.206 s; warm run medians were
7.707 ms and 5.966 ms, respectively. The parent CLI was prebuilt for those
measurements. The benchmark command reports current binary sizes for its
own repeatable helper fixture.

On the current helper fixture, one isolated cold build measured 28.409 s
for thin (15,953,262-byte binary) and 73.234 s for CLI (43,476,371-byte
binary). Across 50 warm launches, the mean process startup was 7.049 ms for
thin and 9.074 ms for CLI. Treat these as machine- and fixture-specific
baselines; compare modes from the same run rather than comparing absolute
times across hosts.

Bundle options declared in `{ ... }` are validated by the bundle. An
unrecognized key is a compile error:

```
@require ./helpers { preifx: "DEMO" }
  error: @require ./helpers: unknown option "preifx" (accepted: prefix)
```

See [extensions.md](extensions.md) for the bundle contract.

---

## Manage requirements

The `require` commands inspect and edit direct `@require` selectors in the named source file:

```sh
nflow require check flows/client.nflow
nflow require update flows/client.nflow --package 'github.com/acme/*'
nflow require pin flows/client.nflow --package github.com/acme/client
nflow pin flows/client.nflow  # alias for require pin
nflow require reset flows/client.nflow
```

`check` is read-only and reports each selected remote requirement's current canonical selector and the latest available version. `update` queries latest for selected direct remote requirements. `pin` resolves and canonicalizes each existing selector (branch, tag, hash, or `latest`); a selector omitted from a remote requirement resolves to `latest` only when no local/workspace provider supplies it. Local, workspace, and built-in requirements are skipped. `--package` accepts an exact import path or a glob; without it, every direct requirement in the named file is selected. Included files are never edited. See [Managing requirements](requirements.md) for backup behavior and matching semantics.

### Compiler-version guard

Declare `@nflow_version ">=0.38.0"` in a flow to require a compatible compiler. This is a compatibility range, not an engine selector. The generic `nflow` CLI checks file-based commands before compiling; if its installed release is outside the range, it selects the newest official stable release satisfying the range, downloads the platform archive, verifies its published SHA-256 checksum, and caches the verified core. If the installed release already satisfies the range, no download occurs. A development or unknown build also resolves a declared constraint to a matching stable release because it cannot establish compatibility itself. For equality-only version constraints, a verified cache hit is hash-checked and reused without contacting the release API; range constraints still query online for the newest compatible release. Offline resolution uses only a previously verified compatible cache. With no source constraint, development/unknown builds keep running unchanged; an exact `nflow.lock` or `--nflow-version` selection is honored whether the launcher is a development or release build.

For source-file execution (`nflow file.nflow` or `nflow run file.nflow`), the launcher reports an actual core switch on `stderr` before execution. A switch reports both the current and selected release; a development launcher selecting a released core reports `NFlow current dev -> selected v<version>`. When the current core is selected, the `using NFlow <version>` notice is shown only with `LOG_LEVEL=debug`; actual switches remain visible at every log level. Notices include `@nflow_version`, `nflow.lock`, or `--nflow-version` details when they determine selection. They do not alter workflow output on `stdout`; formatter, lint, and info commands do not print runtime notices.

For reproducible projects, pin the current stable release in `nflow.lock`:

```sh
nflow toolchain pin
```

This writes only `nflow.lock` in the current directory, containing the current
stable release tag; it does not edit `.nflow` source. To select a different exact
release, set `FLOW_VERSION` to a tag listed on the Releases page and use either
form below. The one-off selector does not change the lock:

```sh
nflow toolchain pin "$FLOW_VERSION"
nflow --nflow-version "$FLOW_VERSION" run flows/client.nflow
```

When a lock or explicit selector is present, the exact official release is used and must still satisfy every declared `@nflow_version` range. The launcher passes command arguments directly (without a shell), preserves standard streams and exit status, and marks the child process to prevent repeated resolution. If offline, it uses only a previously verified compatible cache; otherwise it reports that no verified cache is available. `nflow lsp` and `nflow fmt --stdin` have no source path at startup, so use an explicit selector or `nflow.lock`; editor clients should run them from the project directory.

The previous directive spelling is no longer supported. The constraint grammar remains whitespace-separated comparisons (`=`, `==`, `>=`, `<=`, `>`, `<`) with AND semantics; it does not add OR, wildcard, caret, or tilde ranges.
