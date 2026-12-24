# The `.nflow` language

A `.nflow` file is a graph of actions with typed policies and reusable
patterns. This page is a syntax walkthrough. For the authoritative,
implementation-backed language and runtime reference, see
[language-reference.md](language-reference.md). For a compact reference, see
[syntax-cheatsheet.md](syntax-cheatsheet.md); for practical recipes, see
[cookbook.md](cookbook.md). For the CLI, see [cli.md](cli.md).

The snippets demonstrate syntax and control-flow behavior. Examples that call
capabilities such as `http.request`, `service.primary`, or `distribute.map`
require the corresponding bundle or host registration; they are not all
standalone programs for the stock CLI. For a concrete runnable example, use a
fixture under `extensions/<name>/nflows/` or a linked example from the
[README](../README.md). A basic local run is:

```sh
nflow run my-flow.nflow
```

---

## 1. Pipeline syntax

The pipeline is the flow. These forms cover its operators and structured expressions:

| Form | Meaning |
|---|---|
| `a -> b` | Pass the output of `a` into `b` |
| `a \|\| b` | Run `b` if `a` fails |
| `(a & b)` | Run `a` and `b` concurrently, gather both |
| `parallel { label: expr, ... }` | Run branches concurrently and gather results under explicit labels |
| `race { expr, ... }` | Run candidates concurrently and return the first successful result |
| `if (condition) { expr } else { expr }` | Run the selected branch for a canonical `bool` condition; `else if` is supported and an omitted `else` passes the input through |
| `list -> each :concurrency=4 { expr }` | Map a block over list items, returning outputs in input order |
| `{ key: expr, ... }` | Project a new object from the current input |
| `a ? b : c` | Conditional: `b` when `a` is truthy, else `c` |

`->` is the only sequential pipeline operator. A single `|` between Flow steps
is rejected; replace it with `->`. This does not change `|` inside expressions
(such as array transformations), or the meanings of `&` and `||`.

`if` is reserved syntax supplied by the standard `syntax` bundle; it is not a
bare action or identifier name. Conditions are evaluated in order and lazily.
Known non-boolean conditions are compile errors, while unknown/interface values
are checked at runtime and must produce a boolean. Branch-local bindings do not
leak out of their branch.

`each` is provided by the `loop` bundle. It accepts a slice or array; inside
the block, `.` is the current item, earlier `as` bindings remain visible, and
each item's local bindings stay isolated. Results are returned as a list in
input order, including an empty list for empty input. Lists are limited to
100,000 items. The default concurrency is 4 (capped at 256). A worker error
cancels sibling work, waits for launched actions to finish, then propagates;
dynamic non-list inputs fail at runtime, while statically known scalar inputs
fail during compilation.

```nflow
[1, 2, 3]
-> each :concurrency=2 {
  { doubled: . * 2 } -> pick(field: "doubled")
}
```

The output is `[2, 4, 6]`. `@scope` follows the usual source-line inheritance
rules: modifiers on the `each` expression apply to the fan-out, while modifiers
on body-action lines apply to each item action. A scope spanning both can apply
at both levels. See the [scoped-modifier fixture](../extensions/loop/nflows/each_scoped_modifier.nflow).

The smallest pipeline:

```nflow
noop
```

A pipeline that produces a scalar literal:

```nflow
"hello"
```

A pipeline that shapes the input:

```nflow
{ id: .user.id, name: .user.name }
```

A pipeline that fans out and gathers:

```nflow
(
  "left"
  &
  "right"
)
```

Result: `{ "literal#1": "left", "literal#2": "right" }`.
Parallel branches key their output by the branch action's canonical name;
repeats get `#1`, `#2`, and so on in source order.

Use `parallel` when the result needs stable, intentional keys rather than
action-name-derived keys:

```nflow
parallel {
  profile: "profile-ready",
  metrics: "metrics-ready",
}
```

Commas are required between branches; a trailing comma is optional. Labels
must be unique and the block must contain at least one branch. A branch may
contain the existing parenthesized `&` form. If a branch fails, the error
propagates; as with `(a & b)`, a following pipeline step does not receive a
partial result map. If several branches fail, the error from the first failing
branch in source order is reported, even when a later branch fails sooner.

Fallback:

```nflow
fail(kind: "Unavailable", message: "boom") || "recovered"
```

`fail` raises; `||` catches and runs the right arm.

Use `race` when equivalent alternatives can run at the same time and any
successful result is acceptable:

```nflow
race {
  service.primary(region: "east"),
  service.replica(region: "west"),
}
```

The first successful candidate supplies the result; a failed candidate does
not win. Kernel runs up to 16 candidates at once and starts additional
candidates as slots become free; not all candidates launch immediately. The
default overall timeout is two minutes unless the caller's context has an earlier
deadline. Kernel cancels remaining candidates after a success and waits for all
launched candidates to finish before returning. If every candidate fails, the
race returns an error. A candidate that ignores cancellation can therefore
delay the result.

---

## 2. Native keywords

Twelve action keyword names are part of the language itself. They compile to
canonical actions at parse time and cannot be overridden by any bundle.

| Keyword | Compiles to | Meaning |
|---|---|---|
| `with` | `runtime.with` | Merge fields into the input |
| `pick` | `runtime.pick` | Select fields from the input |
| `wrap` | `runtime.wrap` | Wrap the input under a key |
| `fail` | `runtime.fail` | Raise an error |
| `noop` | `runtime.noop` | Pass through unchanged |
| `sleep` | `runtime.sleep` | Delay by `duration_ms` |
| `env` | `runtime.env` | Read an environment variable |
| `uuid` | `runtime.uuid` | Generate a UUID v4 |
| `json` | `json.clean` | Strip markdown fences and prose from a JSON body |
| `print` | `runtime.print` | Print a value |
| `debug` | `runtime.debug` | Emit debug output |
| `flatten` | `runtime.flatten` | Flatten nested values |

Each listed keyword compiles to its canonical action. The control-flow keyword
`if` is also reserved when the standard `syntax` bundle is loaded, but it does
not name or compile to a single action.

New flows can start directly with typed values and use named arguments in
parentheses:

```nflow
"hello"
42
true
null
[1, "2", true]
@config.retries
request.action(id: .id, payload: .)
```

Quoted text remains text (`"42"` is a string), while unquoted numeric,
boolean, and `null` literals retain their declared types. Config, CLI, and
positional references remain strings unless a deliberate typed conversion is
used at a known field boundary.

Old `action @{ ... }` argument blocks fail compilation with a source-located
replacement hint; write `action(key: value)` for named arguments. The runtime
`const` keyword and generator have been removed: use a direct typed value for a
scalar or an object projection for a shaped value. For example, `"42"` returns
text, not the number `42`. `@const` remains a separate compile-time directive
for named constants.

A call spelled `const(...)` is now ordinary action syntax; it has no special
value-wrapper or coercion behavior and must resolve like any other action.

An object can be written directly as a projection:

```nflow
{ name: "Julia", active: true }
```

As before, a projection emits only listed fields; bare names copy same-named
fields from the current input.

---

## Optional polyglot execution

The optional `github.com/nexssp/lang` module provides a Flow adapter with
language keywords such as `py`, `go`, and `js`. Load its adapter through the
existing external `@require` harness; the examples pin the current released
version `v0.2.0`. The language tag itself has no `@` prefix:

```nflow
@require github.com/nexssp/lang/nexssflow@v0.2.0
{ "x": 2, "y": 3 } -> py"import json, sys; v=json.load(sys.stdin); print(json.dumps({'value': v['x'] + v['y']}))"
```

The `v0.2.0` adapter also exposes `lang.extract` for source text supplied in the
Flow request. It extracts declarations or processes text in memory; `path` is a
logical filename, not a file to read. See the [source extraction example](practical_examples.md#extract-source-declarations).

Tags can also take a raw source block, for example `py { ... }`. The bundle
checks that required interpreters are available before execution. Language
blocks run arbitrary programs with the host process's permissions and are not
sandboxed; use them only with trusted flow files. See the
standalone `github.com/nexssp/lang` repository for supported runners, data
formats, and aliases. During local development, a `.nflow` file can require the
repository root directly, for example `@require ../nexssp-lang`; Flow resolves
that root to its `nexssflow/` adapter package.

To run a Python script you already have, use `py.file` with a path relative to
the `.nflow` file. The script receives the current value as JSON on stdin and
returns the next value as JSON on stdout:

```nflow
@require github.com/nexssp/lang/nexssflow@v0.2.0
{ "samples": [1.2, 1.8, 2.1] } -> py.file "./analysis.py"
```

If the script does not exist, add `:autocreate` to create it from the language
runner's declared `file_template`; the generated starter reads JSON from stdin
and writes JSON to stdout. Existing files are never replaced, and without the
option a missing script remains an error. For example:

```nflow
@require github.com/nexssp/lang/nexssflow@v0.2.0
{ "orders": [] } -> go.file "./normalize.go" :autocreate
```

Use `@include` for other `.nflow` modules; `.py` programs are run with
`py.file` instead.

---

## 3. Action arguments: `(key: value)`

Use parenthesized named arguments for new flows. Calls may put the argument list
before or after modifiers:

```nflow
request.action :timeout=3s (id: .id)
wrap(key: "payload", note: "wrapped", count: 3, active: true)
```

Argument values use typed literals and expressions. Quote text; leave runtime
values and calculations unquoted:

| Form | Meaning |
|---|---|
| `key: "text"` | String literal |
| `key: 42` | Number |
| `key: true` | Boolean |
| `key: null` | Null value |
| `key: [1, 2, 3]` | Array |
| `key: { a: 1 }` | Nested object |
| `key: .path.to.field` | Reference to the current input |
| `key: .` | The whole input |
| `name` (argument-key position) | Same-name reference to `.name` |
| `key: input.name` or `key: person.name` | Expression reading the original request or a visible `as` binding |
| `key: .count + 1` | Expression evaluated against the current input |
| `key: input.count + 1` | Expression evaluated against the original request; parentheses are optional |
| `key: pricing.echo(input.name)` | Qualified `@func` expression; it can read `input` and visible `as` bindings |
| `... .defaults` | Spread the referenced object into the argument map |
| `key: noop` | A capability reference (see §4) |

The same-name shorthand and path references read the current pipeline state—the
value flowing into this action. In a value position, an unquoted name or path is
evaluated as an expression; an unknown name is an error, not a string fallback.
Expressions can use the current input (`.`), original request (`input`), and
visible `as` bindings. Parentheses are optional grouping, not a requirement for
evaluation. Known symbols and schema-declared capability references keep their
special data-position meanings. Schemas reject incompatible literal types at
compile time; dynamic references and expressions are checked by the receiving
action at runtime where required.

Argument spreads are useful for shared defaults. Spreads merge in source order:
a later spread overrides an earlier spread with the same key, and an explicit
field takes precedence over spread values. Repeating an explicit argument name
remains an error. A spread must resolve to an object. Nested objects accept the
same spread syntax. Inside action arguments, `#` and `//` start line comments; quoted
strings keep those characters as data. Expression scanning respects quoted
delimiters and nested calls or collections.

**Old argument blocks are rejected:** replace `action @{ key: value }` with
`action(key: value)`. The `action(key=value, ...)` spelling remains accepted for
compatibility. For data values, use a direct typed value or an object
projection; quote literal text. Compile-time `@const` declarations remain
available for named constants. Do not mechanically turn `coerce: true` into a cast; choose an
explicit conversion only when the receiving field requires one.

---

## 4. Capability references

Some arguments name another capability. Write the name as a bare
identifier; the compiler resolves it:

```nflow
@require nodes_distribute
distribute.map(action: noop, items: [1, 2, 3])
```

`noop` here is a **capability reference**, not a string. It is
translated to `runtime.noop`, verified against the registry, and passed
to the handler as the canonical name. Quoting it — `action: "noop"` —
is a compile error:

```
@require nodes_distribute
distribute.map(action: "noop")
  error: use a bare capability reference, not a string literal ("noop")
```

This static meaning applies only to argument slots declared as capability
references by their action schema. In ordinary value slots, unquoted names and
paths are expressions; quote text, and expect unknown unquoted names to fail
instead of falling back to strings.

Canonical names (`runtime.noop`) are also accepted in capability
positions.

Capability-reference arguments are compile-time-only and must be supplied
in the action's parenthesized named arguments; pipeline input cannot fill a
missing binding. See [extensions.md §7](extensions.md#7-argument-schemas) for the
`ArgSchemas` contract and its optional-field behavior.

---

## 5. Projections: `{ ... }`

A `{ ... }` at the top of a pipeline reshapes the current value:

```nflow
{ id: 1, name: "Maksymilian", extra: "discard" }
-> { name, greeting: "Hello, " + .name }
```

Result: `{ "name": "Maksymilian", "greeting": "Hello, Maksymilian" }`.
A bare projection entry such as `name` copies `.name` into the output key `name`.
In a `key: value` entry, unquoted names and dotted paths are expressions;
unknown names fail instead of silently becoming strings. Visible pipeline
bindings, projection-local names, and known symbol namespaces resolve in scope;
use `.status` for the current input. Write quoted text when a string is intended.
Composite expressions, function calls, and optional parenthesized expressions
use expr-lang. Both
projections and action-argument maps accept same-name shorthand, but their
evaluation models differ: projection entries allow expr-lang expressions, while
action-argument shorthand means a reference to the current pipeline input.
Named arguments use the same shorthand inside the current parenthesized call
syntax, `action(name: value)`.

Projections can spread the whole input with `...`:

```nflow
{ id: 42, status: "pending" }
-> { ..., status: "active" }
```

Result: `{ "id": 42, "status": "active" }`.

Projections run through `expr-lang`, so array functions like `filter`,
`sortBy`, `map`, and `take` are available:

```nflow
{ items: [{ line: 30, severity: "high" }, { line: 10, severity: "low" }] }
-> { top: items | filter(#.severity == "high") | sortBy(#.line, "desc") | take(1) }
```

For a calculation reused across Flow expressions, declare a small pure
expression function. The signature uses Go-style parameter and result types.
Keep a short expression on one line after `=` or use braces for a readable
expr-lang body with ordered, semicolon-separated `let` bindings and a final
result expression. Bindings are local and may refer to parameters or earlier
bindings; the final expression supplies the result. This is not Go syntax and
does not allow `return`, I/O, or workflow actions:

```nflow
@func pricing.totalMinor(subtotal_minor int, discount_minor int, tax_rate_percent int) int {
  let taxable_minor = subtotal_minor - discount_minor;
  let tax_minor = taxable_minor * tax_rate_percent / 100;
  taxable_minor + tax_minor
}
{ total_minor: pricing.totalMinor(1250, 50, 10) }
```

`@func` calls work in projections, match/loop/assertion/error conditions, and
action-argument expressions without extra parentheses. Functions are
source-local and may call other visible functions, but recursion and side
effects are not supported. `@pipeline` remains the construct for reusing a
sequence or composition of actions. Import a function module with `@include`;
the include alias is prepended to the function's declared qualified name, so a
child declaration `@func commerce.taxMinor(...)` imported as `pricing` is called
as `pricing.commerce.taxMinor(...)`. Nested include aliases compose the same
way. Functions calculate values; they do not replace request/response schemas
or their defaults. See the [schema guide](schema.md#schemas-pipeline-arguments-and-functions)
and the practical examples in [`extensions/func/nflows/`](../extensions/func/nflows/README.md), including order pricing, shipping, refund eligibility,
invoice status, and support priority.

`{ ... }` is data. `noop` inside a projection is a variable lookup, not
a capability. Use a bare registered capability name in its declared named
argument, for example `action: noop`; the old `@{ ... }` action-argument form
is rejected with a compile error and a direct replacement hint.

Flow controls can also be values in projection fields. Each nested control is
an analyzed/built Flow AST child and receives the same incoming projection root;
sibling properties do not run as sequential field dependencies. The enclosing
object remains an expr-lang expression, so ternary branches retain short-circuit
laziness. `parallel` and `race` retain their control-level Kernel
cancellation/join behavior; ordinary object properties do not become
concurrent. Typed errors and cancellation propagate. Values such as `#item`
in an expr-lang iterator are not implicitly rebound as the input to a nested
Flow control—the control receives the projection root.

```nflow
{ peak: 98, keep: "same" }
-> {
  snapshot: .,
  branches: parallel {
    first: { peak: .peak, keep: .keep },
    second: race {
      fail(kind: "Unavailable", message: "try next"),
      { peak: .peak, keep: .keep }
    }
  },
  category: match(.peak) {
    > 90 -> "HIGH",
    _ -> "NORMAL"
  }
}
```

This example demonstrates nested controls and subject-relative relational match
arms. Ordinary action-argument values accept expr-lang calculations directly;
for example, `wrap(value: .count + 1)` needs no extra expression parentheses.

---

## 6. Directives

Directives start with `@` at the beginning of a line. They run before
the pipeline is compiled.

| Directive | Purpose |
|---|---|
| `@description "..."` | Human-readable summary; shown by `nflow info`, used as the fixture name |
| `@assert: expression` | Assertion evaluated after the pipeline runs |
| `@pipeline NAME` ... `@end` | Declare a named, reusable sub-pipeline |
| `@scope :mods { ... }` | Inline policy for the enclosed atoms |
| `@profile NAME :mods` | Named, reusable policy |
| `@macro NAME(params) { body }` | Compile-time pattern expansion |
| `@require PATH [version] [as alias] [{ options }]` | Load an external bundle |
| `@config { ... }` / `@config:key=value` | Compile-time key/value pairs |
| `@config.load:path="..."` | Load config from a JSON/TOML/YAML file |
| `@include "path.nflow" [AS namespace]` | Import another source module |
| `@symbols NAME { ... }` | Declare file-local symbolic values |
| `@on_error { when ... -> target }` | Route a runtime error to a recovery target |
| `@hook:name` | Attach a Kernel hook to the compiled program |
| `@schema NAME { Field Type `tags` }` | Runtime payload validation and defaults; see [schema documentation](schema.md) |
| `@func namespace.name(arg Type, ...) Result = expression` or `Result { expression }` | Declare a pure, typed helper; braced bodies can span lines but contain one expression |
| `@approval NAME { ... }` | Declare a named human-approval gate; see [pause and resume](approval-resume.md) |
---

`@include "payments.nflow" AS billing` imports the file as a separate source module; its pipeline is called as `billing.pipeline.charge`, a schema as `billing.StatsRequest`, and a symbol as `billing.output.text`. Macros are callable in expressions under the same alias, using `billing.@stats_config(tree_only)` (also inside an argument map), but not in declaration or modifier positions. A function declared in the child, such as `@func commerce.taxMinor(...)`, is called from the parent as `billing.commerce.taxMinor(...)`. Nested imports keep their path, so a macro in `billing` can call a nested helper as `helpers.@format(value)`, and functions in nested modules retain the composed namespace. Without `AS`, the filename stem is the namespace. Imports are not textual inlining or a metadata merger: declarations stay in their module and local references resolve there; a clean imported body remains a compiled module call rather than being pasted into the parent source. A declaration-only import contributes no execution atom. Distinct namespaces may use the same leaf name; qualify imported calls to select the intended declaration, while an unqualified call selects a local macro. Constants and profiles keep their existing local/preprocessor behavior and are not exported. `@require` continues to load bundles independently of `@include`.
For symbol declaration syntax, include behavior, namespace precedence, and supported expression contexts, see [Symbols](symbols.md).

## 7. `@pipeline` — reusable fragments

```nflow
@pipeline fetch_user
  http.request(url: "https://api.example/users/1")
  -> { id: .body.id, name: .body.name }
@end

{} -> pipeline.fetch_user
```

Named pipeline arguments can be provided at the call site. The argument values are evaluated at runtime against the current input, and the named fields alone become the pipeline's request object:

```nflow
@schema LookupRequest {
  Request map[string]any `json:"request" validate:"required"`
  Region  string          `json:"region" validate:"required"`
}
@pipeline lookup :request-schema=!LookupRequest
  { query: .request.search_text, region: .region }
@end

{ search_text: "Flow", trace: "caller metadata" }
-> pipeline.lookup(request: ., region: "eu")
```

The pipeline's `:request-schema` validates that constructed object. Generic action calls retain their existing merge behavior, and the object-to-pipeline form `{ ... } -> pipeline.NAME` remains supported; executable examples are in [`extensions/pipeline/nflows/`](../extensions/pipeline/nflows/).

Header modifiers may be written on the declaration line or on continuation lines indented farther than the directive, containing only modifiers. Blank lines and whole-line `#` or `//` comments may separate header modifiers. The first other significant line permanently begins the body (even a macro invocation); trivia after the last modifier belongs to the body. Same-line syntax remains valid, and line breaks are not rewritten. For example:
```nflow
@pipeline fetch_user
  :tag="api"
  :profile=reliable
  http.request(url: "https://api.example/users/1")
@end
```
Every `@pipeline NAME` mounts as `pipeline.NAME`. Use that name to call
it. Modifiers on the pipeline header land on the wrapper:

```nflow
@pipeline fetch_user :tag="api":status=201
  ...
@end
```

Only policy modifiers (`:timeout`, `:retry`, ...) also propagate to the
atoms inside the body. Metadata modifiers (`:tag`, `:status`, `:route`)
stay on the wrapper — see §10 for the full rule.

---

## 8. `@scope` — inline policy

`@scope :mods { ... }` applies a policy to every atom inside the block.

```nflow
@scope :timeout=5s :retry=3 {
  http.request(url: "https://api.example/one")
  http.request(url: "https://api.example/two")
}
```

Both `http.request` atoms get `:timeout=5s :retry=3`.

Nested scopes override on a per-name basis:

```nflow
@scope :timeout=2s :retry=4 {
  http.request(url: "https://fast.example")

  @scope :timeout=30s {
    http.request(url: "https://slow.example")
  }
}
```

The first call gets `timeout=2s retry=4`; the second gets
`timeout=30s retry=4` (timeout overridden, retry inherited).

An atom-local modifier always wins:

```nflow
@scope :timeout=5s {
  http.request:timeout=1s (url: "...")
}
```

That call gets `timeout=1s`.

---

## 9. `@profile` — named policy

A profile is a named, reusable `@scope`. Declare once, use anywhere. Its modifiers can likewise continue on indented colon-only lines; whole-line comments and blank lines may intervene. The first other significant line ends the header, and later trivia is body content. Example:
```nflow
@profile reliable
  :timeout=10s
  // another header setting
  :retry=4
```


```nflow
@profile reliable :timeout=10s :retry=4
@profile fast     :timeout=500ms :retry=0

@pipeline call_api :profile=reliable
  http.request(url: "https://api.example")
@end

@pipeline probe :profile=fast
  http.request(url: "https://health.example")
@end
```

A profile can inherit from one parent:

```nflow
@profile base     :timeout=10s :retry=4
@profile careful  :parent=base :timeout=30s
```

`careful` gets `timeout=30s retry=4`. Cycles and unknown parents are
compile errors:

```
@profile a :parent=b
@profile b :parent=a
  error: @profile a: profile cycle: a → b → a
```

---

## 10. Policy precedence

From highest priority to lowest:

```
action-local modifier       atom:timeout=1s
  > innermost @scope        @scope :timeout=2s { ... }
  > outer @scope
  > @pipeline local mods    @pipeline p :timeout=5s
  > @pipeline :profile
  > file-level @profile     @profile p :timeout=10s
```

**More local wins.** Later-declared (inner) scope spans override earlier
(outer) spans on the same modifier name.

Not every modifier propagates. Only **inheritable** policy modifiers
do:

```
:timeout  :retry  :cache  :dedup  :coalesce  :rate_limit  :concurrency  :idempotent
```

Metadata modifiers stay on the atom or wrapper where they're declared:

```
:tag  :status  :route  :name  :desc  :scope  :read_only  :audit  :debug  :deprecated
```

`:retry=0` is an explicit disable; it overrides any inherited
`:retry=N`. Absent means inherit.

---

## 11. `@macro` — compile-time patterns

A macro is a named expansion. The compiler substitutes parameters and
re-parses the body as if it were written at the call site. Bodies are Flow
expressions only; a macro cannot create declarations. Calls must supply exactly
the declared number of arguments. Parameters may optionally use the exact,
case-sensitive kinds `: Identifier`, `: String`, `: Integer`, `: Expr`, and
`: ActionRef`; untyped parameters retain raw substitution. `Identifier` accepts
a bare name, `String` quoted text, `Integer` an integer literal, and `Expr` any
valid Flow expression. `ActionRef` accepts one bare or qualified capability
name syntactically; the normal compiler resolver checks whether it is registered
after macro expansion.

```nflow
@macro user_card(name) {
  { name: $name } -> wrap(key: "card")
}

@user_card("Maksymilian")
```

Expands to:

```nflow
{ name: "Maksymilian" } -> wrap(key: "card")
```

### Patterns

**Parameterless:**

```nflow
@macro hello() {
  "hello"
}
@hello()
```

**Parameter substitution into a shape:**

```nflow
@macro labeled(name, amount) {
  { label: $name, amount: $amount }
}
@labeled("total", 42)
```

Macros can also splice complete named-argument entries before parsing. This
is useful when a setting name and its config key share a parameter:

```nflow
@macro stats_config(field) {
  $field: @config.stats_$field
}

runtime.with(
  @stats_config(tree_only),
  @stats_config(full_tree)
)
```

The entries expand to `tree_only: @config.stats_tree_only` and
`full_tree: @config.stats_full_tree`. Strings and comments are left untouched.

**Expanding to multiple atoms:**

```nflow
@macro fetch_and_extract(url) {
  http.request(url: $url) -> { id: .body.id, name: .body.name }
}
@fetch_and_extract("https://api.example/users/1")
```

**Reusable guards:**

```nflow
@macro require_id() {
  assert(.id != nil, "id is required")
}
{ id: "usr_1" } -> @require_id() -> { ok: true }
```

**Inside a `@pipeline`:**

```nflow
@macro constant_answer() { 42 }
@pipeline compute
  @constant_answer()
@end
{} -> pipeline.compute
```

### Limits

Three static limits protect the compiler:

| Limit | Value |
|---|---|
| Body size | 32 KiB |
| Recursion | forbidden — a cycle is a compile error |
| Expansion depth | 16 nested macros |

A recursive macro fails at declaration time:

```
@macro loop() { @loop() }
  error: @macro loop: recursion cycle loop -> loop
```

Expansion depth is bounded at parse time:

```
error: macro @m5: expansion depth exceeded (16)
```

### Error format

A syntax error inside a macro body reports three things: the actual
file line of the failing token, the macro's name, and the macro's
definition line.

```
test.nflow:3: in macro @broken (defined at test.nflow:2): unexpected token ")"
```

Nested macros chain:

```
test.nflow:9: in macro @outer (defined at test.nflow:5):
  test.nflow:2: in macro @inner (defined at test.nflow:1): unexpected token ")"
```

Both file:line positions are clickable in modern terminals.

### Hygiene

Macros are hygienic by construction. `$param` substitution is textual,
but the resulting AST enters the caller's pipeline without introducing
locals, bindings, or names — a macro cannot see or mutate the caller's
state outside the pipeline value it receives. This is not enforced by a
check; it is a property of the expansion model.

---

## 12. `@require` — external bundles

```nflow
@require github.com/nexssp/flow/extensions/macros
@require ./local/helpers { prefix: "DEMO" }
@require github.com/example/fancy@v1.2.3 as fancy
```

The CLI builds or reuses a harness binary that links the requested
modules. A local path (`./helpers`) works if the directory has a `go.mod`
ancestor or contains Go files directly. Options passed in `{ ... }` are
validated by the bundle: an unrecognized key is a compile error.

For a versioned remote requirement, Flow asks Go to resolve the selected
bundle **package path** at the requested version. A bare repository target
such as `@require github.com/example/my-repo v1.2.3` defaults to package
`github.com/example/my-repo/nexssflow`; Go determines whether that package
is provided by the root module or by an independently versioned nested
`nexssflow` module. The requested version is applied by Go to the module
that provides the package. An explicit target such as
`@require github.com/example/my-repo/nexssflow_v2 v1.4.0` selects that
package path; it may be provided by the root module or a nested module.
Flow does not guess a parent module from the path. Remote targets remain
version-pinned; an unversioned remote package path is supported only for
the existing same-module or Go-workspace subpackage case, not as a request
to use `latest`.

Nexss repositories have a reserved shorthand: `nexssp/...` expands to
`github.com/nexssp/...`, so these are equivalent:

```nflow
@require nexssp/transport/tcli@v0.28.0
@require github.com/nexssp/transport/tcli@v0.28.0
@require nexssp/flow/extensions/summary@v0.128.12
```

Versions, `as` aliases, and option blocks continue to work unchanged. Omit
the conventional `/nexssflow` suffix unless you explicitly need that adapter
package or a named variant such as `nexssflow_dev`. A relative target such as
`@require ./helpers` is resolved from the directory of the source file that
contains the directive.

---

## 13. Modifiers you'll use

The standard Kernel policy modifiers, available on any action that
supports them:

```nflow
api.call:timeout=5s:retry=3:cache=1m
```

| Modifier | Value | Effect |
|---|---|---|
| `:timeout=5s` | duration | Deadline for one call |
| `:retry=3` | int | Retry transient failures up to 3 times |
| `:cache=30s` | duration | Cache the result for 30 seconds |
| `:dedup` | flag | Collapse concurrent identical calls |
| `:coalesce` | flag | Share one in-flight call with all waiters |
| `:rate_limit=100` | int | Token-bucket admission control |
| `:concurrency=8` | int | Bound simultaneous invocations |
| `:idempotent` | flag | Idempotency-key middleware |

A bundle can define its own modifiers for its own actions; those are
listed by `nflow list`.

---

## 14. Inspecting a flow before running it

```sh
nflow lint    flow.nflow          # static check; exits 1 on errors, 0 on warnings-only or clean
nflow explain flow.nflow          # effective policies per atom
nflow info    flow.nflow          # pipeline shape
```

`nflow explain` shows what the compiler sees, with source attribution:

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

Each modifier lists the scope, profile, or pipeline that produced it.

---

## 15. Known limitations

- **Outer `@scope` does not reach into `@pipeline` bodies.** A
  `@scope` wrapping a `@pipeline` declaration only affects atoms at
  the top level. Scope inside a `@pipeline` body works as expected.
- **Profiles must be declared before use.** No forward references.
- **Macro bodies cannot reference names declared only by their
  caller.** A macro sees the top-level registry, not a caller-local
  binding.
- **Stream sources and operators ignore inheritable policy modifiers.**
  A `:timeout` on `fs.walk` has no meaning; stream semantics are
  governed by the source's own config.
- **`nflow explain` does not show `:parent=` ancestry.** A child
  profile's own modifiers are shown; the parent's are shown with the
  parent's label.
