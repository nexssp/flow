# Flow language and runtime reference

This is the implementation-backed reference for `.nflow` source in this Flow checkout. It describes the parser, compiler, runner, standard CLI bundle set, and extension-dependent features as implemented—not a proposed grammar. The exact capabilities visible to a flow depend on the bundles mounted by its host. The shipped CLI's standard set is defined centrally in [`native/native.go`](../native/native.go#L68-L124); `@require` and host code can add further extensions.

Use `nflow list --flow FILE`, `nflow show NAME --flow FILE`, or `nflow catalog --flow FILE` to inspect the live registry for a particular source. This matters: an extension directory in the repository does not by itself make that extension available to every host.

## How a Flow runs

A `.nflow` file is preprocessed first (directives, included sources, constants and bundle requirements), then parsed using the active operator and keyword-primary registries, then compiled against the active action and modifier registries. Compilation resolves action names and declared capability references; execution evaluates projections, applies runtime policies, invokes actions, and validates values at runtime where the feature requires it. The compiler and its extension tables are in [`compiler/`](../compiler/); standard CLI registration is in [`native/native.go`](../native/native.go).

The syntax below is a composition language for registered actions. It is not a promise that every arbitrary identifier names an action or that every expression is checked against external service data before a run.

## Identifier tokens

The core lexer recognizes bare identifiers using ASCII characters only: the
first character is an ASCII letter, `_`, `.`, `/`, `~`, or `*`; later
characters may also include ASCII digits and `-`. The `->` sequence is
recognized as the pipeline operator instead. This is a lexical rule; individual
declarations may impose narrower name rules. A non-ASCII rune is emitted as an
invalid token and rejected by parsing, not accepted as part of an identifier.
See the [lexer](../compiler/lexer.go#L337-L352) and
[parser](../compiler/parser.go) for the implementation.

## Actions, arguments, and data

An action call uses a canonical action name, optional modifiers, and named arguments in parentheses:

```nflow
orders.fetch :timeout=3s (order_id: .order_id)
```

Named arguments accept typed literals and expressions. Quote text; unquoted names, paths, function calls, and calculations evaluate against the current input (`.`), original request (`input`), and visible pipeline `as` bindings. For example, `label: "ready"`, `display: input.name`, and `next: .count + 1` need no expression wrappers. Parentheses are optional for grouping. A bare field such as `name` remains shorthand for a same-name input reference (`name: .name`). Schema-declared capability-reference slots and known symbols keep their data-position meanings. Duplicate argument names are errors. A `... .defaults` entry spreads an object into the call or a nested object; the spread must resolve to an object. Spreads merge in source order, with later spreads overriding earlier ones; explicit arguments override spread values. `ArgString`, `ArgInt`, `ArgFloat`, and `ArgBool` schemas reject incompatible literal values at compile time (`ArgInt` rejects fractional numbers; `ArgFloat` accepts integers and floats). Dynamic references and expressions remain the receiving action's responsibility at runtime; an unknown unquoted name is not silently treated as a string. Unknown action names, invalid modifiers, and unresolved declared capabilities are compile-time errors. For the introductory syntax walkthrough, see [`docs/language.md`](language.md); see also the [argument schema/compiler tests](../compiler/arg_schema.go).

For ordinary action calls, Flow starts the explicit argument payload with the current input map and overlays the action's arguments; argument expressions still evaluate against the original input. Named calls to declared pipelines use their named arguments as the complete request instead. An action with a closed request contract can opt into the same isolation by implementing `compiler.ActionInputIsolation` and returning `true` from `IsolateActionInput()`; its argument expressions remain input-aware, but unrelated input fields are not copied into the request. See [action input isolation](extensions.md#42-action-input-isolation).

`null` is also a structured data value. In ordinary argument values, a bare name such as `person` or path such as `person.name` resolves as an expression when it is in scope; an unknown name fails compilation rather than becoming text. A same-name argument entry such as `name` remains shorthand for the current input field. Declared capability references and known symbols follow their data-position rules. A qualified `@func` call is also a regular expression value. See the `@func` section below.

Double-quoted strings in Flow runtime values use expr-lang's string grammar consistently in direct literals, projections, nested action-argument data, runtime modifier values, `@symbols` string values, and `@enum` wire values. For example, `"line\nbreak"` decodes to a line break in projection or action-argument data. Use a backtick-delimited raw string (for example, `` `line\nbreak` ``) when literal backslashes are needed. Malformed or unsupported escapes are rejected. Single-quoted forms retain their existing literal behavior. Separate compile-time, configuration, path, metadata, and schema-tag syntaxes keep their own parsing rules. See [`string_escape_data.nflow`](../extensions/syntax/nflows/string_escape_data.nflow) and the [`q`](../extensions/syntax/nflows/invalid_expr_escape_q.nflow), [`hex`](../extensions/syntax/nflows/invalid_expr_escape_hex.nflow), and [`Unicode`](../extensions/syntax/nflows/invalid_expr_escape_unicode.nflow) expected-error fixtures.

Flow expressions support interpolation with a lowercase `f` prefix on single- or double-quoted strings: `f"hello ${name}"`. Interpolated expressions evaluate with the normal Flow expression scope and are formatted as strings. Use `\$` for a literal dollar sign; `$` not followed by `{` remains literal. The rewrite is expression-level only, so comments and ordinary quoted strings are unchanged.

The old `action @{ ... }` spelling is a compile error with a direct replacement
hint; use `action(key: value)`. The distinct `action(key=value, ...)` spelling
remains accepted for existing flows. Runtime `const` is no longer a keyword or
generator: use a direct typed value for a scalar or an object projection for a
shaped value. A `const(...)` call has no special wrapper behavior and resolves
like any other action. Compile-time `@const` declarations remain available for
named constants.

Action argument details are assembled in [`compiler/parser.go`](../compiler/parser.go),
[`compiler/at_brace.go`](../compiler/at_brace.go), and
[`compiler/ast_build.go`](../compiler/ast_build.go).

Flow has twelve reserved runtime keyword actions that map to canonical capabilities and cannot be shadowed by a bundle:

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

The keyword map is in [`compiler/reserved.go`](../compiler/reserved.go). Compile-time `@const` is a separate directive for named constants; it is not a runtime action.

Literals and compile-time references can start a pipeline directly. Quoted text
stays a string, and numeric, boolean, `null`, array, and object forms keep their
written types. For example, `"42"` is text, `42` is an integer, and
`[1, 2, 3]` is an array. `@config.*`, `@flag.*`, and `@arg.N` references yield
text; they are never guessed to be numbers, booleans, `null`, or JSON. Convert
only where the receiving schema and intended data type are known. Use direct
typed values for scalars and an object projection for a shaped value. No
runtime `const` keyword or special `const(value=...)` / `const(val=...)` scalar
wrapper remains. Compile-time `@const` continues to declare named values.

### Migration: make conversions explicit

In the typed syntax, `@config.retries`, `@flag.*`, and `@arg.N` produce strings,
even when their contents look numeric. Do not carry `coerce: true` forward as a
generic cast: its legacy behavior also parses booleans, `null`, JSON objects and
arrays, and leaves unrecognized strings untouched. Check the old output type
before replacing a `value`/`val` wrapper, and choose an explicit conversion
only when the receiving field is known to require that type.

Write `@config.retries` directly as the pipeline value. It remains text, making
the source type visible rather than inferred from the reference's contents.

Atoms can also carry extension-consumed annotations: `#target1,target2`, `~excluded1,excluded2`, and `@prompt` add target, exclusion, or prompt data to the action request when the action supports it. `@config` on an atom is a special configuration-injection marker for configurable stream sources/operators; it is not the same as the `@config` directive. These annotations have no universal effect independent of the consuming action; see the parser's [`Atom` fields](../compiler/ast.go#L35-L49) and builder [argument assembly](../compiler/ast_build.go#L840-L875).

## Expressions, projections, and symbols

A projection transforms the current value into a new object. Inside it, `.field` means a field on the current input; `...` spreads the current object, while `... .state` (with a space) spreads a nested path from that current value. A spread may appear before, between, or after explicit fields, including inside a nested object:

```nflow
{ name, email }
{ id: .user.id, display_name: .user.name }
{ name, email, label: .profile.display_name }
{ ..., status: "ready" }
{ ... .state, .current.attempt.attempt_id, status: "ready" }
{ ...input.state, status: "ready" }
{ status: "starting", ... .state, status_note: "copied", ...input.metadata }
{ profile: { ... .profile, display: .name } }
```

`...input.state` (with no space after `...`) instead spreads that path from the original pipeline input, even after earlier pipeline steps have changed the current projection value. `...input` spreads the whole original pipeline input. Visible pipeline `as` bindings, typed pipeline input names, and projection-local `let` names can also be spread directly, including nested paths such as `...ctx.nested`; the roots are distinct, so `... input.state` is rejected and `... .state` keeps its existing current-value meaning. When a binding shares a name with a current-input field, `...ctx` spreads the binding and a bare object entry `{ ctx }` returns that lexical binding; `.ctx` and `... .ctx` explicitly select the current payload field. Entries merge from left to right: a later spread or explicit field overrides an earlier value with the same key, while repeating an explicit key is still a compile-time error. See the runnable [spread-position fixture](../extensions/projection/nflows/spread_positions.nflow), the [input-rooted spread fixture](../extensions/projection/nflows/input_path_spread.nflow), the [current-value spread fixture](../extensions/projection/nflows/path_shorthand_spread.nflow), and the [binding/input spread fixture](../extensions/projection/nflows/binding_spread.nflow).

`merge(map1, map2, ...)` merges maps from left to right into a JSON-style `map[string]any` with string keys; later values win on duplicate keys.

In projection object-entry position, a bare field name first resolves to a visible lexical name, such as an `as` binding, typed input, or projection-local `let`. If no such binding exists, it shorthand-copies the same key from the current payload, so `{ name }` is then equivalent to `{ name: .name }`; use `.name` to select the payload explicitly when names overlap. A path entry such as `.profile.city` derives the final key `city` and copies that nested path. `input.profile.city` derives the same final key from the original request, while `request.profile.city` does so only when `request` is the named input declared by a typed pipeline signature. The last path segment is always the inferred output key. Shorthand entries can be mixed with explicit `key: value` entries; duplicate output keys are rejected after key inference. Action calls also accept their existing current-input path shorthand, such as `action(.user.id)` for `action(id: .user.id)`; typed-input path shorthand is projection-only. Duplicate action-argument keys are rejected too.

In a projection `key: value`, unquoted names and dotted paths are expressions; an unknown name fails instead of silently becoming a string. The roots are explicit: `.path` reads the current payload, `input.path` reads the original request, and `request.path` reads the named typed pipeline input when the pipeline signature declares `request` as its input name. A typed input name is not inferred from an ordinary `as` alias; existing ambiguity errors for aliases remain. Visible pipeline `as` bindings, projection-local names, and known symbol namespaces otherwise resolve in scope. Use quotes for literal text. Parentheses can group an expression but are not required to make it evaluate. The same expression behavior applies to ordinary action-argument values, except for schema-declared capability-reference slots and known symbols.

The extension self-test runs fixtures for [shorthand-only](../extensions/projection/nflows/shorthand.nflow), [explicit-only](../extensions/projection/nflows/explicit_projection.nflow), [mixed member expressions](../extensions/projection/nflows/mixed_shorthand.nflow), and [shorthand with spread](../extensions/projection/nflows/shorthand_spread.nflow).

Projection expressions and runtime condition expressions are evaluated using `expr-lang`, with Flow's leading-dot input notation rewritten for the evaluator. For example, supported fixtures use arithmetic, comparisons, boolean operators, object construction, and expression-library functions such as `filter` and `sortBy`; the accepted functions depend on the evaluator environment. Do not confuse this expression language with the literal/action-argument parser. Projection implementation and fixtures: [`extensions/projection/`](../extensions/projection/); expression preprocessing: [`compiler/expr.go`](../compiler/expr.go).

Payload field names do not need to avoid expression builtins: `.count > 4`, `.type == "invoice"`, `.len > 0`, and `.min < 10` refer to input fields, while `count(items, # > 0)`, `type(value)`, `len(items)`, and `min(3, 8)` remain function calls. Ordinary paths keep their established rewrites (`.name` to `name`, `.user.name` to `user.name`); only leading fields that collide with the installed expr builtin registry, expression keywords, or Flow's `__root__` binding are root-qualified. A later segment such as `.user.count` remains a member lookup. Quote keyword object keys when necessary, for example `{ "and": 7 } -> { value: .and }`. See the [exhaustive builtin regression tests](../compiler/preprocess_collisions_test.go) and [executable fixture](../extensions/projection/nflows/reserved_fields.nflow).

The standard projection bundle validates statically known projection bodies during compilation, so `nflow lint` can reject malformed expressions before actions run. Loop, assertion, match and error-handler conditions also compile their expressions before execution. If a failed expression actually resolves a bare name such as `count` to a builtin value, its diagnostic suggests `.count` for payload access. This is a hint on an existing compile failure, not a blanket ban on builtin names or function values. Dynamic payload types, missing fields and projection bodies supplied dynamically to an action still require runtime checks; compilation cannot prove all data-dependent behavior.

`@func` declares a pure, file-local helper for Flow expressions. Its signature follows Go's name-then-type style. The compact `= expression` form remains supported. A braced body may contain ordered, semicolon-separated expr-lang `let` bindings followed by a final expression. Bindings are local to the function and may use parameters or earlier bindings; the final expression supplies the function result and is checked against its declared type:

```nflow
@func pricing.totalMinor(subtotal_minor int, discount_minor int, tax_rate_percent int) int {
  let taxable_minor = subtotal_minor - discount_minor;
  let tax_minor = taxable_minor * tax_rate_percent / 100;
  taxable_minor + tax_minor
}
{ total_minor: pricing.totalMinor(1250, 50, 10) }
```

Supported parameter and result types are `int`, `int64`, `float64`, `string`, and `bool`, plus `any`, arrays `[]T`, and objects `map[string]T`; the element type `T` may itself be any supported type, including nested arrays and objects. Use `any` only for deliberately dynamic JSON values. An `int` parameter accepts integral numeric input; collection parameters are converted recursively to their declared element or value types, and results are checked against the declared collection type.

```nflow
@func events.appendLine(lines []string, event map[string]any) []string =
  concat(lines, [replace(toJSON(event), "\n", " ")])
```

Calls use a qualified name, may refer forward to other visible functions, and are checked for argument count and scalar types; collection and `any` arguments are coerced to their declared types and validated at call time. Duplicate names, invalid bodies/results, unknown body variables, and recursive cycles fail compilation. Bodies are expr-lang, not Go: only pure calculations are allowed; they cannot perform I/O or invoke actions, and the nondeterministic `now()` builtin is disabled. Functions are available in projections, match/loop/assertion/error conditions, and action-argument expressions without extra grouping parentheses. A function remains local to its source module; importing that module with `@include "fees.nflow" AS pricing` exposes a declaration named `commerce.shippingFeeMinor` as `pricing.commerce.shippingFeeMinor`. Nested include aliases compose in the same way. Functions package calculations only—they do not define request/response fields or defaults, which remain the job of schemas and pipelines. See the [practical `@func` example catalog](../extensions/func/nflows/README.md), including the [reusable shipping fixture](../extensions/func/nflows/reusable_shipping_fee.nflow).

`@symbols NAME { ... }` declares a file-local namespace of string values. In expression positions, refer to them as `NAME.member`; in data positions, an unquoted known symbol resolves to its declared string. Local namespaces shadow same-named global namespaces; current input values take precedence on collisions in expression environments. An included module's public namespace is addressed through its import qualifier, for example `billing.queues.review`; its unqualified declarations remain local to that module. See [`docs/symbols.md`](symbols.md) and [`extensions/symbols/`](../extensions/symbols/).

`@enum NAME { member, other = "wire-value" }` declares a file-local closed
string type. Refer to members as `NAME.member`; omitted wire values equal the
member name. Enum wire values must be unique, nonempty, and whitespace-free.
An included enum is addressed through its explicit module alias, for example
`billing.OrderStatus.member`. See [`docs/schema.md`](schema.md).

## Pipeline operators and control flow

The core parser obtains operators from the active table. In the shipped standard set, the supported pipeline operators include:

| Form | Meaning |
|---|---|
| `left -> right` | Pass the left result as the right action's input. |
| `left || right` | Run the right side if the left side returns an error; it catches errors generally, not only one named error kind. |
| `(left & right)` | Run branches concurrently and gather their results. Repeated canonical action names receive numbered result keys. |
| `parallel { label: expr, ... }` | Run labeled branches concurrently and return their results by label. Labels must be unique and nonempty. |
| `race { expr, ... }` | Return the first successful candidate; cancel outstanding work after a winner. If all candidates fail, the race fails. |
| `if (condition) { expr } else { expr }` | Evaluate a canonical `bool` condition and run only the selected Flow expression. `else if` is supported; without a matching condition and no `else`, the current input passes through unchanged. |
| `list -> each :concurrency=N { expr }` | Run the block for each list item and return its results in input order. |
| `condition ? yes : no` | Conditional expression; the else arm is optional. |

`if` branches are Flow expressions, not inline expression-language calculations. In a projection, `condition ? yes : no` chooses between values by a condition, while `value ?? fallback` uses the fallback only when `value` is null; these are distinct operators.

Each parallel branch receives its own copy of map and slice input containers, including nested containers, so mutations to those values do not affect sibling branches or the caller's input. Other Go values—such as pointers and custom objects—retain their identity and must be treated as immutable while parallel branches run.

`->` is the only sequential pipeline operator; `left | right` is rejected. Use
`->` instead. This applies only to Flow steps: `|` inside expressions is
unchanged, as are `&` and `||`.

Operator and keyword parsing is registry-driven: consult [`extensions/syntax/`](../extensions/syntax/) and [`compiler/operator.go`](../compiler/operator.go). The `parallel`, `race`, and `if` forms are supplied by the standard `syntax` bundle, while `loop` and `each` are supplied by the `loop` bundle. `if` is a reserved syntax keyword, not an action or identifier name. Its condition must produce canonical `bool`: a statically known non-boolean (including a defined named-bool type) is a positioned compile error, while an unknown or interface-typed value is checked at runtime and a non-boolean result is a validation error. Condition evaluation errors propagate with their cause. Branches execute in order and lazily; each branch gets an isolated child expression scope with outer bindings visible. Unlike a ternary, an omitted `else` returns the current input unchanged. Unlike `match`, `if` does not skip a condition that errors. Parallel branch failure propagates without a partial result map. A race may take longer to return if a launched branch does not cooperate with cancellation. Further syntax discussion is in [`docs/language.md`](language.md) and exact fixtures are in [`extensions/syntax/nflows/`](../extensions/syntax/nflows/).

Append `as name` to a pipeline step to give its successful output an additional lexical name for later steps:

```nflow
request -> ai.cost.estimate as estimate
  -> { known: estimate.Known, original_request: input.query, current_known: .Known }

request -> ai.decide as decision
  -> { choice: decision.Answers[0].Choice, original_request: input.prompt }
```

The alias names the immediately preceding step's output; it does not wrap or rewrite the value passed by `->`. A binding is immutable, must be one identifier, and is visible only to later expressions in that pipeline invocation. Duplicate names in one pipeline fail during compilation. The initial request remains available as `input`. In projection object entries, a visible lexical name takes precedence over a same-named current-payload field; otherwise bare-name shorthand copies from the current payload. `__root__` and `__state__` remain current-payload roots. For a typed pipeline signature, its declared input name is also a distinct root after request validation and defaults; for example, `request.path` selects that named typed input, while `.path` remains rooted at the current payload and `input.path` at the original request. A binding is not added to the pipeline result: return it explicitly in a projection if callers need it. Declared pipelines receive fresh scopes, so their names do not leak to callers. Loop iterations get fresh body-local scopes; they can read earlier outer bindings, but body bindings do not escape the loop. A later `? on_error` handler can read aliases from successful earlier steps; a step that fails does not create its own binding. See the runnable [typed-input root fixture](../extensions/projection/nflows/typed_input_path_roots.nflow), the built-in-action example [`named_bindings.nflow`](../extensions/syntax/nflows/named_bindings.nflow), and the [decision-router adaptation](examples/named-bindings-from-decision-router.md).

#### Selection binding `as name {new: old, keep}`

Append a selection block to `as name` to slim the step result at bind time — both the binding and the flowing payload `.` carry only the selected fields:

```nflow
@pipeline charge_payment(req: !CheckoutRequest): !PaymentResult {
  payments.charge(amount: req.amount, currency: req.currency) as payment {id, status}
}
```

Each entry is `new: old` (left side is the new name, right side is a field on the step result) or a bare `keep` name. Only top-level field names are allowed — no expressions inside the braces; assembling values stays in projections. The compiler checks every selected field against the producing step's known output type: an unknown field is a compile error on that line (with a close-match suggestion), and downstream steps see the slimmed shape, so selecting a field the binding exposes but a later step does not use is fine, while using a field you did not select fails compilation. On a dynamic (untyped) result the check defers to runtime: a missing field is a runtime error naming the field and listing the available fields. A last-step selection satisfies a strict `!` output schema exactly when the slimmed fields match — `!` still blocks extras loudly and never drops them silently.

Selection does not merge multiple bindings into one value. Assembling one output from several bindings still needs a final projection:

```nflow
payments.charge(amount: req.amount, currency: req.currency) as payment {id, status}
  -> { payment_id: payment.id, status: payment.status }
```

Plain `as name` (no braces) is unchanged: the exact typed result by reference, no copy. With a selection block, typed struct results are read through compile-time field indexes and map results by key — exactly one slimmed value is allocated per binding execution, shared by the binding and `.`; there is no JSON round-trip and no copy of the full result.

#### Payload merge `:as=name`

The modifier `:as=name` on an atom step keeps the step's result **inside the flowing payload** under `name`, instead of replacing the payload:

```nflow
{ id: 1, text: "hi" }
  -> ai.decide :as=decision
  -> { id: .id, decision_text: .decision.text }
```

On success the step result (any type, including `nil`) is stored under `name` in a copy of the input map; all other keys are preserved and the caller's map is never mutated. If `name` already exists as a payload key it is overwritten (a refresh, not an error). On error nothing is merged and the error propagates untouched — the merge wraps outside `:retry`, so it runs exactly once, on the final success.

Postfix `as` and `:as=` are different namespaces with different lifetimes:

| | Postfix `as name` | Modifier `:as=name` |
|---|---|---|
| Result lives | Outside the payload, as a lexical binding | Inside the payload, as key `name` |
| Read as | Bare `name` | `.name` |
| Payload after the step | Replaced by the step result | Input map plus key `name` |
| Copy | None (exact value by reference) | One shallow map copy per successful step |

One result, one name: combining `:as=name` with postfix `as` (plain or selection form) on the same step is a compile error. The same `:as=` name twice in one pipeline is also a compile error. `:as=` creates no lexical binding, so it never collides with postfix names.

The payload flowing into a `:as=` step must statically be a `map[string]any` payload (exactly what projections produce). A statically typed struct payload — or any other map type such as `map[string]string` — is a compile error naming the remedy: use postfix `as` for a typed result, because merging must never convert or flatten a typed value. `:as=` is supported on action and projection steps only; on a `parallel { ... }` block it is a compile error (bind the result with postfix `as` or merge it in a following step):

```nflow
@pipeline p(req: !OrderRequest) {
  payments.charge :as=receipt   // compile error: :as=receipt needs a map payload; use `as receipt` instead
}
```

This replaces the manual state-preservation idiom — bind the state, then re-project it around each replacing action:

```nflow
// Before
. as state
  -> ai.decide
  -> { ...state, decision: . }

// After
ai.decide :as=decision
```

### Preserve state across payload-replacing actions

Every action output becomes the next pipeline payload. `{ ... }` spreads that current output, not the state from earlier steps, and an `as name` binding does not change that. When a pipeline keeps a state object while calling dynamic actions, bind the incoming state first and merge it explicitly after each action that proves or validates its output:

```nflow
@pipeline parse {
  . as state
  -> json.parse(text: state.raw)
  -> { ...state, parsed: . }
}
```

Use `state.field` when an earlier value is needed after a payload-replacing action, and return the complete state from helper pipelines that will feed a loop. The compiler warns with `state-replaced` when a later projection reads `.field` that an earlier payload-replacing action may have dropped.

For a named pipeline, `pipeline.NAME(field: value, ...)` passes its named fields as the complete request object. Argument values such as `.search_text` and `.` are evaluated at runtime against the incoming state; request-schema defaults and validation then apply to the resulting object. This differs from a generic action call such as `action(field: value)`, which merges its fields into the incoming object. The existing `{ ... } -> pipeline.NAME` form is unchanged. The old `pipeline.NAME @{...}` spelling now fails compilation with a direct replacement hint; use `pipeline.NAME(field: value, ...)`. See the executable [`named_args_runtime_refs.nflow`](../extensions/pipeline/nflows/named_args_runtime_refs.nflow) fixture.

`match` chooses the first matching arm. It accepts predicate arms against the current input, or a subject expression with literal/pattern arms; subject-relative relational arms (`>`, `>=`, `<`, `<=`) compare the evaluated subject with the arm expression. `_` is the default arm:

```nflow
match {
  .danger && .level > 3 -> "critical",
  .danger               -> "warning",
  _                     -> "nominal"
}
```

The example above is the executable [`match_predicates.nflow`](../extensions/match/nflows/match_predicates.nflow) fixture. Predicate evaluation errors are skipped while scanning for a matching arm; see [`extensions/match/conditions.go`](../extensions/match/conditions.go). Subject-relative example: `match(.peak) { > 90 -> "HIGH", _ -> "NORMAL" }`.

`loop(body) until(condition)` is also an extension-provided keyword. Its condition is evaluated against the value produced by the body and must return a boolean; evaluation errors and non-boolean results fail immediately rather than silently retrying the body. The compiled loop is bounded to 15 body executions; it is not an unbounded `while` loop. Example: [`extensions/loop/nflows/basic.nflow`](../extensions/loop/nflows/basic.nflow), implementation [`compiler/ast_build.go`](../compiler/ast_build.go#L825-L862).

`each { expr }` maps a Flow block over a current list; `each :concurrency=N { expr }` sets a positive per-item concurrency limit (default 4, capped at 256). It accepts slices and arrays, preserves input order, and returns the block outputs directly as a list; an empty list produces an empty list. Lists are limited to 100,000 items. Inside the block, `.` is the current item, the original pipeline `input` and earlier `as` bindings remain visible, and bindings created in one item do not leak to another. A statically known non-list input is a compile error; dynamic inputs are checked at runtime. On the first item error, `each` cancels sibling work, waits for already-started actions to finish, then propagates the error; an action that ignores cancellation can delay return. Scope modifiers follow source-line inheritance: modifiers on `each` apply to the fan-out; modifiers on body-action lines apply to each item action. A scope spanning both can apply at both levels. See the runnable [ordered and scoped example](../extensions/loop/nflows/each_ordered_scope.nflow), [scoped-modifier fixture](../extensions/loop/nflows/each_scoped_modifier.nflow), [empty-list fixture](../extensions/loop/nflows/each_empty.nflow), and [error fixture](../extensions/loop/nflows/each_action_error.nflow).

### Error routing and assertions

There are two standard runtime assertion forms:

- `assert(condition, message)` is a runtime expression in the pipeline. It checks the current value and fails that execution if the condition is false. The optional message can be a quoted string or an expression evaluated only on failure; the expression must return a string. For example, `assert(.score == .expected, "expected " + string(.expected) + ", got " + string(.score))` includes both values in the error. Without a message, the error reports the condition and whether it was false, non-boolean, or could not be evaluated.
- `@assert: expression` records a post-run assertion evaluated against the completed result. Object results expose their top-level fields directly (for example, `ok`); use `result` for a whole-value check such as `result == nil`. The assertion context also includes `duration_ms` and `actions`. The CLI reports failures and exits nonzero. `nflow run --assert=EXPR` adds the same kind of post-run check from the command line.

For frequent checks, `@assert {` starts a multiline block with one assertion per non-empty, non-comment line, and `@assert: { expr1, expr2, ... }` is a compact list. Each expression is evaluated independently in source order; commas inside strings, nested calls, or collections do not split the compact list. Expressions use the existing expr-lang evaluator (for example, `len(items) > 0` or `all(items, # != "")` for an object result). Use `result` when the assertion concerns the complete returned value, including a nil result. Failure output identifies the assertion's source file and line. The original single-expression form is unchanged.

These are runtime checks; neither is a compile-time input schema. See [`extensions/assert/`](../extensions/assert/), [`runner/assertions.go`](../runner/assertions.go), and [`extensions/assert/nflows/`](../extensions/assert/nflows/).

The `nflow test` command additionally mounts the opt-in [`extensions/test/`](../extensions/test/) bundle. It provides `@test` with the same post-run syntax and result context as `@assert`; it is not in the stock bundle set, so ordinary `nflow run` does not recognize it.

For recovery, `? on_error ...` wraps one expression and provides an error environment to its handler; `@on_error ...` wraps a whole pipeline and invokes its handler with the original request. Block forms can route by error kind; short forms select one target. Without a matching case/default, the error propagates. Neither form recovers standard caller cancellation. `||` is separate and catches a failing left branch. See [`docs/on-error.md`](on-error.md) and [`extensions/on_error/`](../extensions/on_error/).

`@approval NAME { role: ..., reason: ..., expires: ... }` declares a runtime approval gate used as `approval.NAME`. The gate suspends unless the run context contains a matching token; durable pause/resume requires a suspension-capable journal. The CLI's file journal supports this workflow, but a token is only a gate-name match—not identity verification. See [`docs/approval-resume.md`](approval-resume.md) and [`extensions/approval/`](../extensions/approval/).

## Directives and declarations

Directives are preprocessed declarations, not ordinary action calls. The stock CLI's registered directive handlers come from the bundles in [`native/native.go`](../native/native.go#L84-L124). The following list is the stock language surface in this checkout; extension bundles may add their own directives.

| Directive | Form and effect |
|---|---|
| `@description` | `@description "text"`; descriptive metadata. |
| `@assert` | `@assert: ok == true`, `@assert { ... }`, or `@assert: { expr1, expr2 }`; post-run assertions, evaluated after execution in source order. |
| `@func` | `@func namespace.name(arg Type, ...) Result = expression` or `Result { expression }`; the braced form may span lines but remains one pure expression. |
| `@pipeline` | `@pipeline NAME[(name: Input)][: Output] { ... }` — header modifiers (same-line or on indented colon-only lines) precede the `{`, the body is a Flow expression, and `}` closes the block; declares callable `pipeline.NAME`. The optional request name becomes an immutable lexical binding in the body. Input and output types are optional; use `()` for output-only signatures. A stray `@end` is an error: run `nflow fmt --migrate` to convert legacy sources. |
| `@go action` | `@go action NAME ... @end` — opaque foreign-language block; its body is verbatim Go source, so it keeps `@end` instead of braces. |
| `@scope` | `@scope :timeout=5s :retry=3 {` newline, scoped source, then `}`; applies inheritable modifiers within its source span. An atom's own modifier wins; nested scopes override by name. |
| `@profile` | `@profile reliable` with same-line or indented colon-only modifier lines; reusable policy set, optionally inheriting `:parent=NAME`. Define it before use; unknown/cyclic profiles fail compilation. |
| `@macro` | `@macro greet(name: Expr) { ... }`, invoked locally as `@greet("value")` or through an ordinary include alias as `billing.@greet("value")`; compile-time expression substitution, including complete entries at argument-map positions. Calls require exact arity; optional, case-sensitive kinds are `Identifier`, `String`, `Integer`, `Expr`, and `ActionRef`. `ActionRef` validates one bare/qualified capability name syntactically; the normal compiler resolver checks registration after expansion. Bodies cannot emit declarations. Duplicate names, recursive definitions, bodies above 32 KiB, and expansion nesting beyond 16 are rejected. |
| `@require` | `@require MODULE [VERSION] as ALIAS` with an optional options block; loads a registered Go extension bundle. Exact module/version/options support depends on the loader and bundle. |
| `@include` | `@include "relative/path.nflow" [AS namespace]` imports a local source module; `@include alias:path/in/bundle.nflow [AS namespace]` imports an exported module from an `@require` bundle. |
| `@config` | `@config:key=value` or a block such as `@config { strict: true }`; compile/runtime configuration strings. `strict=true` enables runtime request validation on typed actions unless overridden by `:lenient`. |
| `@config.load` | `@config.load:path="settings.json" [:prefix="app"] [:required=false]`; loads configuration at preprocess time and flattens nested keys into the compile-time config map. Relative paths use the source base directory. JSON and a limited TOML subset work in the stock bundle; YAML needs the optional `config_yaml` bundle. |
| `@const` / `@const.load` | `@const NAME = VALUE` substitutes compile-time constants. `@const.load "settings.json" as settings [:schema=Settings]` loads JSON into a constant namespace and can validate it against a previously declared schema during preprocessing. The reserved built-in `${nflow.compile.version}` expands to the compiler version used for preprocessing; source code cannot redefine it with either directive. Unversioned source builds expose `"dev"`. |
| `@nflow_version` | `@nflow_version ">=0.37.0 <0.40.0"`; compile-time compiler-version constraint on `MAJOR.MINOR.PATCH`. Whitespace-separated terms are combined with AND: every comparison must hold. Supports `=`, `==`, `>=`, `<=`, `>`, `<`, or a bare equality version, including a space after an operator. An optional `v` prefix is accepted and pre-release/build suffixes are ignored for comparison. No OR, wildcard, caret, tilde, or hyphen range syntax. Development/unknown compiler builds retain the existing bypass of constraint validation and comparison. This checks compatibility; use `${nflow.compile.version}` when source needs the compiler's version string. |
| `@symbols` | `@symbols NAME { key: "value" }`; file-local expression/data namespace. |
| `@enum` | `@enum NAME { member, other = "wire-value" }`; file-local closed set of wire strings, available as `NAME.member`. |
| `@schema` | `@schema NAME { fields }`; declares a runtime payload schema. Field syntax and tags are shown below. |
| `@hook` | `@hook:hook.verify,observe.metrics`; attaches registered Kernel hooks to the compiled program. Names must exist in the active Kernel registry or materialization fails. |
| `@pool` | `@pool workers [action.a, action.b] { strategy: "failover" }`; declares a dispatcher `pool.workers`. Strategies are `round_robin` (default), `failover`, and `hash`; `hash` requires `key: ".field.path"`. |
| `@approval` | `@approval review { role: reviewer, reason: confirm, expires: 1h }`; declares an approval gate. |
| `@on_error` | `@on_error TARGET` or a block with `when condition -> target` and optional `else -> target`; routes runtime failures. It does not recover standard caller cancellation. |

`@require` normalizes a leading `nexssp/` to `github.com/nexssp/`, so
`@require nexssp/transport/tcli@v0.28.0` is equivalent to
`@require github.com/nexssp/transport/tcli@v0.28.0`. Versions, aliases, and
options are unchanged by this expansion. The conventional `/nexssflow`
adapter is appended during resolution and does not need to be written in the
directive unless selecting a named variant. Relative requires resolve from
the directory of the source file containing the directive.

For a required source bundle, the qualifier before `:` is its local `@require` alias, while `AS` still controls the included module's namespace. For example, `@require github.com/nexssp/si-ai v1.2.3 as ai` followed by `@include ai:nflows/lib/critic.nflow AS critic` imports the critic pipeline as `critic.pipeline.*`. Bundle modules must be listed explicitly in `compiler.Bundle.ExportedModules`; see [Bundle source modules](bundle-source-modules.md) for the API and privacy rules.

### Multiline header modifiers

```nflow
@profile reliable
  :timeout=2s
  # blank lines and comment-only lines are trivia
  :retry=4
@pipeline fetch_user {
  :profile=reliable
  :tag="api"
  http.request(url: "https://api.example/users/1")
}
```

A continuation line must begin with indentation (spaces/tabs) deeper than the directive line and contain only one or more modifiers. Blank lines and whole-line `#`/`//` comments may separate header lines. After the final modifier, the first other significant line permanently begins the body—even a macro invocation; later colon-prefixed lines belong to the body. Trivia after the final modifier also belongs to the body, not the header. Same-line modifiers remain valid. Modifier values may be flags or values, compact or spaced, and support single-, double-, and backtick-quoted strings with escapes; unquoted values stop at colon, whitespace, `#`, or `//` (quote URLs/routes containing these characters). No source rewriting/folding is done. A modifier-only header that is malformed reports an error at its source line.

`@include` is a source-based module import, not textual expansion or a metadata merge. One ordinary include exposes pipelines (`billing.pipeline.charge`), schemas (`billing.StatsRequest`), symbols (`billing.output.text`), and macros (`billing.@stats_config(tree_only)` in an expression) under the same alias; no macro-only import form is needed. Without `AS`, the filename stem is the namespace. An imported clean body is retained as the compiled module body and invoked at its import site; declaration-only imports add no execution atom by themselves. Each module has its own declaration environment and resolver: child pipelines resolve their local pipeline/symbol references locally, while the parent keeps its own declarations. Nested imports compose their own qualifiers. Reusing a leaf name across distinct namespaces is allowed because qualified references disambiguate it; repeated aliases within one source are compile errors. Duplicate declarations report the first declaration location. Constants and profiles retain their existing local/preprocessor behavior and are not exported. `@require` remains a separate extension-loading directive and is not affected by module imports.

An imported enum is visible only by its include-qualified type and members, such as
`billing.OrderStatus` and `billing.OrderStatus.paid`; the unqualified child enum
name is not imported into the parent.

Constants and profiles are local to their declaring module. Pipelines, schemas, enums, symbols, and macros from an ordinary include are available under its namespace; macro expansion remains expression-only and does not emit declarations. Directive syntax and behavior are implemented in [`extensions/`](../extensions/) by the corresponding directive handlers; tests and embedded `.nflow` fixtures under each extension directory are the accepted examples. The introductory walkthrough of reusable pipelines and macros is in [`docs/language.md`](language.md).

The compiler-version directive is spelled `@nflow_version` only; the previous spelling is no longer registered. This is a breaking syntax change. The extension package remains `extensions/flow_version`.

`@config.load` and `@const.load` are different: the former writes flattened values to compile-time configuration; the latter creates a named JSON symbol and can validate it against `@schema`. YAML loading via `@config.load` requires the optional `config_yaml` bundle to be added with `@require` or mounted by the host. See [`extensions/config/load.go`](../extensions/config/load.go), [`extensions/config/load_test.go`](../extensions/config/load_test.go), [`extensions/flow_version/library.go`](../extensions/flow_version/library.go), and [`extensions/flow_version/library_test.go`](../extensions/flow_version/library_test.go).

The YAML decoder is registered when the optional `config_yaml` bundle is
instantiated, not merely because its package is linked into a host. Registration
is process-global and remains active for the host's lifetime once enabled.

### Extension-dependent directive

`@embed NAME "relative/path"` is supplied by the optional `embed` bundle, not by `native.Bundles()`. The bundle must be mounted with an explicit filesystem root (there is no implicit process-working-directory root); it validates the path, applies a byte limit (16 MiB by default), and exposes the asset reference as `embed.NAME`. The asset bytes remain behind the file resolver rather than being copied into Flow metadata. See [`extensions/embed/library.go`](../extensions/embed/library.go) and [`docs/static-embed.md`](static-embed.md).

## Schema declarations and validation boundaries

`@schema` is implemented and is the right construct for declarative input shape/validation. The accepted declaration forms are `@schema NAME { ... }` and `@schema NAME struct { ... }`. Fields use `Field Type` and optional Go-style backtick tags; append `!` to a field name (`Name! string`) to require its JSON key. Embedded schemas must be declared earlier. An empty body is valid and represents a zero-property object, including a tool that accepts no arguments. Supported scalar categories include strings, signed/unsigned integers, floats, booleans, and `any`/`interface{}`; slices, maps, pointers and struct-shaped values are recognized by the schema parser. Field names default to a lower-cased initial letter for their JSON key; `json:"..."` overrides it. Declaration syntax, names, tag syntax, defaults, duplicate names and references to unknown schemas are checked before a run.

An earlier `@enum` may be used as a schema field type. Enum fields automatically
validate against the complete wire-value set and include that set in JSON Schema.
An enum `default` must explicitly name a member of that exact enum, and enum
`oneof` operands may narrow only to members of the same enum. Plain string fields
keep the existing `oneof` behavior.

```nflow
@schema Request {
  Name! string `json:"name" default:"standard"`
  Depth int    `json:"depth" default:"1" validate:"gte=1"`
}

@pipeline handle(request: Request) {
  noop
}
```

This declaration/header pattern is exercised by [`extensions/schema/nflows/pipeline_boundary.nflow`](../extensions/schema/nflows/pipeline_boundary.nflow). At invocation, the request type applies defaults and validates the incoming payload before the first action. A response type validates the returned value without applying defaults and returns that exact value unchanged; response schemas containing any `default` tag are rejected before execution. Prefix a type with `!` to independently reject undeclared JSON-visible fields at that boundary. The compiler checks declarations and schema references; it cannot validate a future request or response payload at compile time. Runtime behavior is tested in [`runner/schema_boundary_test.go`](../runner/schema_boundary_test.go) and implemented in [`extensions/pipeline/materialize.go`](../extensions/pipeline/materialize.go).

The complete signature form is `@pipeline create_order(order_req: !CreateRequest): !CreateResponse`. The request parameter may use any valid, non-reserved identifier; inside the body it is an immutable lexical binding to the validated request value, including request defaults. It is an ordinary expression in projections and action arguments, so `name: order_req.name` and `{ name: order_req.name }` need no wrapper parentheses. Parentheses are only for grouping compound expressions. `input` remains the original invocation payload, while `.` is the current pipeline value. Use `()` with no request type for output-only contracts, or omit the output type for input-only contracts. A body-level `as` binding in the same pipeline scope cannot reuse the request parameter name. The `!` marker applies strictness per boundary, and `->` remains the dataflow operator.

Important schema rules:

- Fields are optional by default. A trailing `!` on the field name requires the key to be present, while `validate` expresses value constraints such as `email`, `gte=1`, `oneof=...`, or `dive,required`; `required` after `dive` applies to list elements, not the field key.
- The field marker checks presence only, so a present `0`, `false`, or `""` is accepted unless another constraint rejects it. For compatibility, a root-level `validate:"required"` still uses the validator's non-zero-value semantics.
- Empty validation-tag segments (leading, trailing, or doubled commas) are compile-time errors with a field source position; they are never silently discarded.
- Defaults apply only when a key is absent. Explicit `null`, zero, `false`, or an empty string is not replaced; composite defaults replace the whole value rather than deep-merging.
- Extra input keys are allowed and preserved unless that request or response boundary uses the `!` strictness marker.
- Pipeline request and response boundaries are declared only in the typed `@pipeline` signature. The legacy `:schema`, `:in-schema`, `:out-schema`, `:request-schema`, and `:response-schema` modifiers were removed. A direct `NAME.validate` action provides an explicit mid-pipeline validation step.
- `@const.load ... :schema=Name` validates loaded compile-time JSON during preprocessing, not a future runtime request.

The implementation proof is [`extensions/schema/directive.go`](../extensions/schema/directive.go), schema materialization and the `NAME.validate` action are in [`extensions/schema/materialize.go`](../extensions/schema/materialize.go) and [`extensions/schema/action.go`](../extensions/schema/action.go), and pipeline boundary application is in [`extensions/pipeline/materialize.go`](../extensions/pipeline/materialize.go). Full tag/default behavior is in [`docs/schema.md`](schema.md).

A separate runtime strict mode is also available: `@config:strict=true` or `:strict` attaches the validation hook to typed action requests; `:lenient` suppresses it for that atom. This validates typed action request structs that carry validation tags. It is runtime request validation, not static payload checking and not a replacement for a named pipeline input schema. See [`compiler/strict.go`](../compiler/strict.go), [`compiler/ast_build.go`](../compiler/ast_build.go#L35-L55), and [`compiler/strict_test.go`](../compiler/strict_test.go).

Compile-time type strictness is separately opt-in with `--types=strict` (on
`run` and `lint`). It requires request and response schemas on every invoked
`@pipeline`, rejects statically unknown values flowing into typed contracts,
validates object-form pipeline inputs and nested required fields, and turns
unknown named arguments on non-strict schemas into compile errors. Runtime
input at the top-level entrypoint and explicitly dynamic schema fields remain
allowed; runtime coercion and validation still run normally. See
[Compile-time strict types](validation.md#compile-time-strict-types).

## Modifiers and policy

An atom can carry modifiers as `action:flag` or `action:key=value`; multiple modifiers may be written together: `service.call:timeout=5s:retry=3`. They can decorate atoms, parenthesized expressions, projections, or supported keyword expressions. Each modifier name/value is interpreted by the active modifier table and extension advisors. Unknown names, invalid value types, and invalid registered values are compile-time errors; runtime effects belong to the Kernel action builder or extension.

Flags and valued modifiers may be mixed on one line, for example `service.call :rate_limit=50 :idempotent :dedup :coalesce (status: "ok")`; `status` is an ordinary object field in this typed call. A colon immediately followed by a modifier name starts the next modifier whether or not that name has `=value`; it is not part of the preceding value. Quoted strings preserve spaces, commas and colons, for example `:desc="Maks: ingest, Julia: verify"`. The existing ternary convention is unchanged: a separator colon followed by whitespace belongs to `condition ? yes : no`, not to a modifier. This is a boundary fix, not a new atomic-scalar-only grammar; existing comma-valued modifiers remain supported. See [`compiler/parser_modifier_boundary_test.go`](../compiler/parser_modifier_boundary_test.go).

The stock CLI includes these principal groups:

- Kernel policy: `timeout`, `retry`, `concurrency`, `cache`, `coalesce`, `dedup`, `idempotent`, `rate_limit`.
- Userland policy: `circuit_breaker`.
- Payload merge: `as` (`:as=name`; see [Payload merge `:as=name`](#payload-merge-asname)).
- Identity guards: `auth`, `role`, `perm`, `feature`.
- Metadata: `name`, `desc`/`description`, `status`, `tag`, `scope`, `read_only`, `audit`, `debug`, `deprecated`, `strict`, `lenient`.
- Schema extension: `schema` (see the distinction above).
- Optional, non-stock resilience extension: `circuit_breaker`. When mounted, its adviser also consumes selected Kernel policy modifiers; see [`docs/resilience.md`](resilience.md).

The metadata modifier `:scope` accepts `public`, `internal`, or `system` (case-insensitively); any other value is a compile-time error. The actual stock modifier contract is in [`extensions/modifiers_core/modifiers.go`](../extensions/modifiers_core/modifiers.go), [`extensions/modifiers_auth/modifiers.go`](../extensions/modifiers_auth/modifiers.go), [`extensions/modifiers_meta/modifiers.go`](../extensions/modifiers_meta/modifiers.go), and [`compiler/modifier.go`](../compiler/modifier.go). Retry and resilience behavior is in [`docs/retry.md`](retry.md) and [`docs/resilience.md`](resilience.md); resilience is not in the ordinary `native.Bundles()` set in this checkout.

Reusable policies are applied by scopes and profiles. Atom-local settings take precedence over inherited settings; local pipeline-header modifiers override profile-provided modifiers of the same name. Use `nflow explain FILE --ast` to inspect effective modifiers and their origins.

Profile modifiers may appear on the declaration line, for example `@profile reliable :timeout=2s :retry=4`, or on indented modifier-only continuation lines. Both declaration headers and action modifiers support readable multiline formatting; the first body expression ends declaration-header collection.

## Bundles, extensions, and hooks

The standard CLI bundle set includes core syntax/runtime, projections, symbols, match, loops, assertions, schema, pipelines, scopes, profiles, macros, include/require, pools, approval, error handling, retry, stream operators and other registered action libraries. The exact source of truth is [`native.Bundles()`](../native/native.go#L77-L128). `native.SelftestBundles()` adds fixtures/test-only or optional in-tree bundles; that does not make them available to ordinary flows. Optional bundles include `config_yaml`, `decide`, `resilience`, `template`, `nodes_bench`, `render`, `bytes`, `realtime`, and `data`. Polyglot language keywords are provided by the standalone `github.com/nexssp/lang/nexssflow` adapter and loaded through external `@require`; they are not part of Flow's native bundle set. The `embed` extension requires a host/bundle that mounts it. See [`native/native.go`](../native/native.go#L130-L168), [`docs/static-embed.md`](static-embed.md), and [`docs/template.md`](template.md).

The default `external` bundle provides `external.exec` and `http.request`; `external.wasm` is opt-in through `@require github.com/nexssp/flow/extensions/external/wasm@<Flow-version>`.

The `nodes_bench`, `render`, `bytes`, `realtime`, and `data` bundles are also opt-in. They provide the `bench.*` actions, `render.markdown` operator, `bytes.concat` action, real-time stream/actions, and `@data`/`@datause` plus `data.*` stream operations, respectively. Load any of them explicitly, for example:

```nflow
@require github.com/nexssp/flow/extensions/bytes
@require github.com/nexssp/flow/extensions/data
@require github.com/nexssp/flow/extensions/nodes_bench
@require github.com/nexssp/flow/extensions/realtime
@require github.com/nexssp/flow/extensions/render
```

`@require` makes extension capabilities explicit for the CLI's build harness; a custom Go host may mount bundles directly. Bundles can contribute actions, directives, modifiers, operators, keyword primaries, symbols, hooks, preprocessors and materializers. A directive or operator supplied by an extension is valid only when that extension is active. The extension contract is described in [`docs/extensions.md`](extensions.md).

`@hook` requires one or more comma-separated hook names. An empty directive and unknown names fail during compilation rather than silently becoming no-ops. The hook bundle resolves names against the Kernel registry and attaches them to the compiled program. The built-in `hook.verify` is a test/example hook, not a universal application hook. See [`extensions/hook/directive.go`](../extensions/hook/directive.go) and [`extensions/hook/library.go`](../extensions/hook/library.go#L55-L73).

## Compile-time checks versus runtime behavior

| Checked before execution | Checked or performed at execution |
|---|---|
| Preprocessing and parse errors; malformed directives; duplicate declarations; `@func` signature/body/result checks and recursion detection; macro cycle/size/depth limits; `@nflow_version` comparison and compile-time `@include`/`@config.load` file loading. | Action calls and external effects; projections and conditions against current values; action failures and error routing. |
| Action, operator, keyword-primary and modifier resolution against active registries; declared capability-reference resolution; response-schema default declarations are rejected. | Pipeline request defaults and validation plus response validation via typed `@pipeline` request and response types; `!` independently rejects extra fields at either boundary; `NAME.validate`; `@assert`, `assert(...)`, and command-line `--assert`. |
| Schema declaration/tag/default syntax and declared schema-name references; `@const.load` schema checks and opt-in `@embed` asset/path checks. | Strict typed-request hooks; timeout/retry/concurrency/cache/idempotency policies; approval pause/resume; parallel/race cancellation. |
| Bundle requirement parsing and extension option validation where the bundle declares its accepted options. | Remote-service availability, credentials, payload semantics beyond the active schema, and host-specific capability behavior. |

`nflow lint` checks source against the live registry without executing the Flow. A successful lint does not prove that a payload will pass runtime schema validation, that a service is available, or that a side effect will succeed. Likewise, schema declarations are compile-time checked but request values are validated only when the pipeline is invoked.

## CLI invocation

Typical use:

```sh
nflow run path/to/flow.nflow '{"order_id":"A-42"}'
nflow lint path/to/flow.nflow
nflow explain path/to/flow.nflow --ast
nflow list --flow path/to/flow.nflow
```

`nflow run FILE [JSON_PAYLOAD]` executes a Flow; command help lists verbosity, post-run assertions, info-only mode, journal/resume, and approval flags. The shipped CLI also exposes `init`, `build`, `lint`, `explain`, `expand`, `catalog`, `list`, `show`, `completion`, `require`, `pin`, `info`, `self test`, and version/help commands. See [`docs/cli.md`](cli.md) and the command definitions in [`cli/help.go`](../cli/help.go).

### Explicitly unsupported or limited in this checkout
- The supported `if (condition) { expr } else { expr }` form is provided by the syntax bundle and described above; the grammar has no general statement-style `if/else` block or arbitrary unbounded `while` construct. For other branching, use the implemented ternary, `match`, bounded `loop`, `||`, or error-routing forms described above.
- The language is registry-driven: a syntax feature found in a non-default extension is not universally available. Check the active registry instead of inferring availability from a package directory or documentation example.
- The stock schema feature does not statically type-check future request payloads, reject unknown keys, or enforce application-specific semantics that are not declared as validation tags. Keep those checks in the appropriate runtime action or business rule.

Flow `parallel`, `race`, and `match` expressions may also appear as projection property values. They remain real Flow AST children: they are analyzed and built through the active registry, and each receives the projection’s incoming root as input. Sibling values do not form a sequential dependency chain. The surrounding object expression is still evaluated by expr-lang, so conditional branches remain lazy; control-level `parallel`/`race` use Kernel cancellation and joining, while ordinary object fields are not implicitly concurrent. Typed errors and cancellation propagate. An expr-lang iterator item (for example `#` in `map` or `filter`) is not automatically rebound as the Flow control input: controls use the projection root. Ordinary action-argument values are expressions, not string interpolation; quote text, and use parentheses only when expression grouping is needed. Schema-declared capability-reference slots retain their static meaning.

## Implementation references

The introductory walkthrough remains in [`language.md`](language.md); detailed schema, error, resilience, approval, extension, CLI, and symbol behavior is linked throughout this reference. Host developers can inspect the implementation and executable fixtures in the Flow repository when they need source-level conformance details.


## Projection input and binding name collisions

In projection object-entry position, a bare name matching a visible `as` binding resolves to that binding, even when the current input has a same-named field; without a binding, `{ name }` remains shorthand for the current field. Use `.name` for a current-input field and `input.name` for the original request. Outside object-entry shorthand, an ordinary bare expression name that could refer to either a current-input field or a same-named `as` binding remains ambiguous: when the input shape is known, compilation fails; for dynamic inputs, Flow reports a value-free conflict before evaluating the projection. Unused name overlaps are allowed.
