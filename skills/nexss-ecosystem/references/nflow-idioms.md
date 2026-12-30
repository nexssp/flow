# NFlow idioms and reuse

Read this before writing or explaining nontrivial `.nflow` syntax. Recheck the current Flow language reference, actual extension fixtures, and active host registry whenever compiler behavior or bundle availability matters.

## Use real syntax evidence

Treat `extensions/**/nflows/*.nflow` as the primary fixture source for syntax and extension behavior, and `spec/**` as integrated acceptance scenarios for workflows that combine bundles or local actions. Check the current files: the top-level Flow `examples/README.md` may only redirect to the separate examples repository, not contain runnable Flow fixtures. Do not describe a fragment as runnable unless its paths, declarations, required bundles, and host match the example.

The language reference documents the current parser and compiler behavior; the active flow registry determines which capabilities actually resolve. A valid keyword or operator does not make every canonical action available in an arbitrary custom host.

## Treat the language as domainless composition

A flow composes registered actions and expressions; it does not define a fixed business vocabulary. The action namespace identifies a capability's owner, but a name is valid only if the active host has registered it. Do not infer DSL syntax from a Go package name, a README heading, or a directory under `extensions/`.

Use this discovery order before inventing a missing feature:

1. Inspect the actual flow's registry with current `nflow list`, `nflow show`, or `nflow catalog` CLI forms; use `nflow explain` to inspect effective modifiers when relevant.
2. Check its `@require` declarations and host wiring; the default CLI and a custom host may expose different bundles.
3. Search current extension NFlows, integrated specs, bundle source, and tests for the exact action name, argument shape, directive, modifier, or operator.
4. If the capability is absent, first check whether existing actions can be composed. Add the smallest bundle capability only when composition/reuse is inadequate.

## Apply the concision rule

Choose the shortest supported expression that preserves meaning and readability. Follow the existing repository/user style; for this user's Nexss projects, prefer `->` over `|`. Both operators compose pipeline steps, so this is a style preference rather than a claim that `->` is universally more idiomatic.

Prefer only runtime keyword forms documented by the current Flow language reference when they are equivalent and clear (for example, `noop` for `runtime.noop`). They compile to canonical action IDs; use a qualified ID when an API requires it or when discussing registry details. The current mapping is maintained in [`compiler/reserved.go`](https://github.com/nexssp/flow/blob/main/compiler/reserved.go); do not infer keyword support from an action name, earlier guidance, or a walkthrough that conflicts with the implementation. A keyword does not make its target capability available in every custom host.

### Concision checklist

Prefer the right-hand form when the stated condition holds:

| Expanded form | Concise form | When equivalent |
|---|---|---|
| `runtime.noop` | `noop` | The active Flow host provides the keyword's canonical target. |
| `{ name: .name }` | `{ name }` | The output key is the same as the input field name. |
| `{ id: .user.id }` | `{ .user.id }` | The desired output key is the final path segment, `id`. |
| `@symbols roles { reviewer: "reviewer", operator: "operator" }` | `@symbols roles { reviewer, operator }` | Each identity value is exactly its member name. |
| `expr ? on_error { else -> error.passthrough }` | `expr ? on_error error.passthrough` | One unconditional recovery target handles every error; keep the block for typed branches or other logic. |
| Pipeline request/response contracts in header modifiers | `@pipeline create(request: !CreateRequest): !CreateResponse` | Use a named typed signature; its request name is available in the body. |

A leading-dot path in a projection derives its output key from the final path segment; a bare nested name such as `user.id` is not path shorthand. Use an explicit `key: value` entry when the desired output key differs.

### Review a workflow as a whole

For a substantial application flow, read the complete entrypoint and follow its payloads before changing individual lines. Prefer these patterns when they preserve the behavior:

- **Use the right state source.** `input` is the original request for the current pipeline; `.` is the payload currently flowing between steps. Do not add `noop as app` only to copy fields from those sources. Use `input.field` or `.field` directly, and use `as name` only when a step's result is reused. An `as` binding is lexical; it does not add a field to the payload. If `app` is only an alias of the current map, replace `{ cli: app.cli, config: app.config }` with `{ .cli, .config }` and omit the unnecessary alias.
- **Avoid field-by-field copies.** In projections, use same-name shorthand such as `{ cli, config }`, path shorthand such as `{ .user.id }`, typed-request root shorthand such as `{ request.target, request.ext }` instead of `{ target: request.target, ext: request.ext }`, and whole-input spread such as `{ ..., status: "ready" }`. Arbitrary `as` bindings do not support projection shorthand. In action arguments, `action(name: value)` is a structured argument list: `name` and `.name` refer to the current atom input. Visible typed request and `as` bindings are ordinary expressions in both projections and action arguments: write `{ path: request.target }` and `action(path: request.target)` without wrapper parentheses. Parentheses only group compound expressions. Let the intended payload keep flowing; use `noop` only when an explicit pass-through step is useful.
- **Validate in sequence.** For ordered fail-fast checks, chain `assert(condition, "message")`; each successful assertion returns its input unchanged and a failed assertion returns a validation error. Reserve `match` for real branching or selection rather than nesting it to emulate sequential guards.
- **Assert against the result directly.** In `@assert { ... }` and compact `@assert: { ... }`, object result fields are exposed directly (`ok == true`, `checks.matched == ...`) and `.` selects the current result. Use `result` only for whole-value checks such as `result == nil` or `len(result) > 0`; avoid an unnecessary `result.` prefix on every field.
- **Share the real repeated work.** If several views differ only in selected data, template, or failure text, use one shared collect/render/report path instead of near-duplicate pipelines. Use `@func` for repeated pure calculations such as status labels or color codes. Move long static templates to an `@include`d NFlow module when that makes the entrypoint clearer; verify the target build packages the included source.

- **Preserve state explicitly across payload-replacing actions.** Each action output becomes the next payload; `{ ... }` spreads the current output, not an earlier state object. Bind the incoming state first and merge it after a dynamic action:

  ```nflow
  @pipeline parse
    . as state
    -> json.parse(text: state.raw)
    -> { ...state, parsed: . }
  @end
  ```

  Reference `state.field` for earlier values and return the whole state from helper pipelines used inside a loop. `state-replaced` compiler warnings identify reads that may have lost fields after a payload-replacing step.

After a refactor, compare the full dataflow and observable output with the original. Add or run a host-matched fixture that checks the rendered result and error path; syntax or lint success alone will not catch a wrong payload or a literal returned in place of a bound value.

### Other compact forms and readability choices

- Bind a step's output with postfix `as name` when later expressions need to refer to it. The binding is pipeline-local and does not change the value passed to the next step or add a result field; do not insert a projection solely to carry the output forward.

  ```nflow
  request -> ai.decide as decision
    -> { choice: decision.Answers[0].Choice }
  ```

- Use projection-local `let` bindings when an intermediate calculation is reused. They reduce repeated expressions, though they are not automatically shorter:

  ```nflow
  { let total = .price * .quantity; ..., total: total, tax: total * 0.2 }
  ```

- In `match`, `_` is the documented default arm; the parser also accepts `default`. Prefer `_` when the shorter spelling is useful.
- Choose `parallel { label: expr, ... }` when stable, descriptive result keys matter. It is a readable labeled form, not necessarily a shorter replacement for `(left & right)`.
- Pipeline modifiers can be written on indented lines after `@pipeline NAME`, before the body. This can keep a declaration readable; only use modifiers supported by the active bundle/host. The [LLM tool pattern](llm-tool-patterns.md) shows the schema-bound AI modifiers in this form.
- Use bare `@symbols` members for workflow-local identity strings whose value equals the name (such as `system`, `user`, or `tool`). Explicitly typed symbols, such as `created: int = 201`, are useful when a numeric or duration value is needed in a supported modifier or schema default; do not type identity labels unnecessarily.
- Use `noop` when the intended pipeline operation is to pass its input through unchanged. Do not treat it as a generic placeholder for missing behavior.
- Keep similar-looking mechanisms distinct: `@const` is compile-time substitution, not a runtime action. Current Flow has no built-in runtime `const` keyword or `runtime.const` action; write scalar values as direct typed literals and shaped values as projections. A `const(...)` call is an ordinary action lookup, not a special scalar wrapper, and requires that action to be registered by the host. Global `@config:strict=true` and per-action `:strict` / `:lenient` are also separate validation controls; see [Flow validation](https://github.com/nexssp/flow/blob/main/docs/validation.md).

For pure, file-local calculations, use `@func` rather than embedding repeated expressions or adding Go. A braced body may use ordered, semicolon-separated expr-lang `let` bindings followed by a final expression; the bindings are local, and the final expression supplies the result. Parameters and results support scalar types plus `any`, `[]T`, and `map[string]T` recursively, so collection and object shaping can be named helpers too. Use concrete collection types when known and keep `any` only for deliberately open JSON. For example, see [`extensions/func/nflows/multi_statement.nflow`](https://github.com/nexssp/flow/blob/main/extensions/func/nflows/multi_statement.nflow). Function bodies remain pure: they cannot perform I/O or call actions. The compact form and a typed schema example are in [`extensions/func/nflows/reusable_shipping_fee.nflow`](https://github.com/nexssp/flow/blob/main/extensions/func/nflows/reusable_shipping_fee.nflow). For typing and strict-lint review rules, see [NFlow type discipline](nflow-type-discipline.md).

For schema-bound AI tools, keep the model-visible argument schema separate from internal pipeline input/dispatch schemas, derive provider tool declarations from NFlow metadata, and validate a model's tool-call count before indexing. See [LLM tool patterns](llm-tool-patterns.md) for the dedicated example.

## Reuse the right construct

Use the smallest construct that matches the reuse boundary:

### Choose a module boundary

Start from the target host's active capabilities. A package or `.nflow` file is not available to an application merely because it exists in the repository.

1. Search the existing owner-listed `nexssp/**` repositories for the capability before choosing a Flow extension, new bundle, or app-local helper. Use the package catalogue and repository architecture index to find candidates, then verify the current owner in source and tests.
2. Reuse the capability or extend its owning repository; do not copy its implementation into an application or service. If NFlow needs it, use or extend the owner's Flow adapter/bundle and consume it with `@require` where appropriate. A directory or Go package alone does not register actions; verify that the target host resolves and mounts the bundle.
3. Keep workflow composition, app-specific orchestration, and workflow policy in NFlow. Use `@include` for NFlow source modules and `@require` for Go bundles. Put app-specific workflows and contracts in focused `.nflow` modules and include them from the application entrypoint.
4. Use a Flow extension only for behavior genuinely owned by Flow. Propose a focused new `nexss_*` bundle/repository only when no existing owner fits.
5. Add a fixture or host test that loads the application entrypoint and proves its includes and required capabilities resolve in the intended host.

- **`@func`**: a pure, typed expression helper for repeated calculation. It cannot perform I/O or invoke actions. It is file-local; an included module exposes it under that module's namespace.
- **`@macro`**: a short, parameterized source pattern that should expand at the call site. Use it for genuine repeated syntax; do not use it to hide a complex workflow or create an unreadable mini-language. Macros substitute source expressions and re-parse the expansion, so verify the current parameter syntax, kinds, arity, and limits.
- **`@pipeline`**: a named flow-level composition that should be invoked as a pipeline capability. Use it when readers benefit from a descriptive reusable workflow name.
- **`@profile` / `@scope`**: reusable or locally scoped policy modifiers. Check the current reference for inheritance and where profiles are accepted; a pipeline profile is not a generic action modifier.
- **`@include`**: import another `.nflow` source module with its own namespace and exported declarations. It does not textually merge constants or profiles into the parent and does not load a Go bundle.
- **`@require`**: load a Go extension bundle/module so its registered actions or compiler extensions can be used. It is distinct from `@include`. Use current resolver rules; omit version pins in ordinary moving-branch work, as required by the ecosystem's no-pinned-versions policy. For an external target with a conventional `nexssflow/` adapter directory, target the package containing that directory, not the adapter directory itself: `@require github.com/nexssp/transport/tcli@v0.28.0` resolves to `github.com/nexssp/transport/tcli/nexssflow`, and `@require github.com/nexssp/lang@v0.5.6` resolves to `github.com/nexssp/lang/nexssflow`. Append `/nexssflow` only when selecting that package explicitly or choosing a named adapter variant such as `nexssflow_dev`. Within the Nexss ecosystem, `nexssp/...` is shorthand for `github.com/nexssp/...`: `@require nexssp/transport/tcli@v0.28.0` and `@require nexssp/lang@v0.5.6` are equivalent. Relative targets such as `@require ./bundle` resolve from the directory of the source file containing the directive.

These source forms are demonstrated in the current repository:

```nflow
@require ./bundle
@include ./child.nflow AS billing
```

The `@require` line is the local bundle declaration used by integrated scenarios such as [`spec/01_order_intake/main.nflow`](https://github.com/nexssp/flow/blob/main/spec/01_order_intake/main.nflow); it is valid only when that scenario's `./bundle` is a Flow bundle. The include form is used in the extension fixture [`extensions/include/nflows/pipeline_include.nflow`](https://github.com/nexssp/flow/blob/main/extensions/include/nflows/pipeline_include.nflow). These paths are fixture-specific, not universal import paths.

When a required bundle explicitly exports embedded `.nflow` modules, load them separately with the bundle alias and `@include alias:path` form. Do not assume every `.nflow` file in a bundle is exported. Do not use angle-bracket pseudo-paths as if they were pasteable grammar.

## Do not conflate the mechanisms

| Need | Use | Does not mean |
|---|---|---|
| Short equivalent flow syntax | documented keyword or operator sugar | a new registered action in every host |
| Pure calculation reused in expressions | `@func` | an action, schema, or workflow boundary |
| Repeat a parameterized source fragment | `@macro` | a separate module or runtime function |
| Name a composed workflow | `@pipeline` | an external capability provider |
| Reuse another `.nflow` file | `@include` | loading every bundle in that repository |
| Make bundle capabilities available | `@require` | importing arbitrary Flow source declarations |
| Add low-level action behavior | existing or new Go bundle | move orchestration out of NFlow |

A CLI is an adapter over a workflow, not a reason to move workflow policy out of NFlow. For a single `.nflow` entrypoint that exposes TCLI commands and can be built into an executable, keep the command binding and listener in that flow and build the same source with `nflow build`; do not assume TCLI requires a separate Go wrapper. See [NFlow build and TCLI entrypoint](nflow-build-and-tcli.md) for the verified pattern.

## Evidence and correctness notes

- A macro is compile-time expansion, not runtime isolation. Do not mistake expansion hygiene for security.
- A bundle's internal `compiler.Bundle` fields are host integration points, not automatically user-facing NFlow syntax. Verify user syntax in extension NFlows or integrated specs.
- `@include` scopes declarations under its namespace. Pipelines, schemas, symbols, and macros can be imported; constants and profiles remain local to their source module.
- A static lint pass checks the preprocessed source and names against its registry context, but it cannot prove all dynamic payloads, runtime values, or external side effects.
- `@require` adapter selection depends on the resolver and repository layout. The current Flow resolver appends `/nexssflow` to an external target that does not already end in `nexssflow` (or a `nexssflow_*` variant); see the [extension guide](https://github.com/nexssp/flow/blob/main/docs/extensions.md#12-external-repositories). The short forms `github.com/nexssp/transport/tcli@v0.28.0` and `github.com/nexssp/lang@v0.5.6` were verified against srcpack v2. A target whose adapter lives at a nonconventional path still needs its actual package parent, and a local module may expose its bundle directly. Check the target resolver and adapter docs when layout differs.
- For compile/runtime boundaries, errors, retries, schemas, approvals, durability, and stream behavior, read [Flow runtime practices](flow-runtime-practices.md) and the linked current docs.
- Follow the current [Flow language walkthrough](https://github.com/nexssp/flow/blob/main/docs/language.md), [implementation-backed language reference](https://github.com/nexssp/flow/blob/main/docs/language-reference.md), [CLI reference](https://github.com/nexssp/flow/blob/main/docs/cli.md), and [extension guide](https://github.com/nexssp/flow/blob/main/docs/extensions.md) when details change.
