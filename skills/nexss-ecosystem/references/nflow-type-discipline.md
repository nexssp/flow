# NFlow type discipline

Use this reference when designing or reviewing an NFlow application, auditing an existing one, or moving it toward `nflow lint --types=strict`.

## Hard rule: never weaken types

- In `.nflow`, never use `any` in `@schema` fields, `@func` parameters/returns, or `@pipeline` signatures unless the test explicitly tests `any` behavior. Use concrete types (`string`, `int`, `int64`, `float64`, `bool`, `duration`, `secret`, `[]T`, or a named `@schema`).
- In Go, never introduce `any` or untyped `map[string]any` parameters/fields in internal APIs when a concrete struct, typed slice/map, enum, or Go generic (`[T any]`) applies. Only Kernel boundaries (`action.AnyAction`, `action.Fn[any, any]`), JSON object maps, and `expr` AST evaluation returns may use `any`.
- If a test or compiler check fails because of a type mismatch, fix the producer/consumer or add explicit coercion/validation. Never widen a schema or Go signature to `any` to make it compile.

## Treat contracts as part of the workflow

- Put the request and response shape in `@schema` and name both in the `@pipeline` signature, for example `@pipeline save(req: !SaveInput): !SaveResult`. Use `()` for an explicit zero-input pipeline.
- Keep `any` only where the wire value is genuinely open-ended, such as provider tool arguments, JSON Schema, or arbitrary JSON data. Comment intentional dynamic fields and do not replace a concrete contract with `any` to silence a type-checker failure.
- Prefer reusable schemas over repeated inline object shapes. A typed response makes the next pipeline step, assertion, and consumer safer to read and change.
- Errors are part of the contract too. Make `? on_error` / branch handlers return the same shape as the success path, or normalize them before crossing a typed boundary. Two different object shapes in one expression is a real strict-mode problem, not just formatting.
- `nflow lint --types=strict` is a migration gate, not a reason to weaken contracts. Run it per independent entrypoint and fix real shape mismatches first. If projection inference reports a dynamic value for a construct whose runtime type is known, first look for an equivalent typed `@func` helper; if the limitation is in Flow itself, report a minimal repro instead of adding a loose schema.
- An application can have several independently compiled root programs. `@nflow_version` belongs on each root, not in included modules. If a workspace needs one exact runtime pin, add `nflow.lock` with the Flow toolchain pin command; keep the per-root compatibility declaration.

### Go action request contracts

- Give actions and stream sources with fixed options a concrete request struct. Use `compiler.DeriveArgSchemas(action...)` or `compiler.DeriveStreamArgSchemas(source...)` to derive scalar contracts, then add explicit `ArgSchemas` for capability references, secrets, and special kinds. Flow's bundle composition and runtime-bundle mounting validate declared field names and scalar kinds against the request structs.
- Keep `any` / `map[string]any` requests for pass-through or payload-shaped capabilities such as runtime transforms, logging, progress, and pass-through I/O. They intentionally accept arbitrary input; a struct decode would silently drop unknown fields. `Input any` or `Body any` may also be the right type for an open payload field beside a typed request struct.
- Keep source `Bundle` and parser-free `RuntimeBundle` contracts aligned—normally by deriving both from the same typed request definitions or reusing the runtime contract map.

### Audit checklist for an existing application

1. List the root entrypoints and their runtime constraints.
2. Find `any`-typed schema fields and classify each as intentional open JSON or a candidate concrete schema.
3. List pipelines without a named response type; type the public and cross-module boundaries first.
4. Search for mixed-shape error recovery, `if` branches, and `let`-heavy projections that strict mode may reject.
5. Look for long, repeated pure expressions that belong in typed `@func` helpers.
6. Check explicit self-mappings in projections (`key: .key`, `key: req.key`) for supported shorthand.
7. Check that version pins and type/strict-lint instructions in documentation match the current project.

## `@func` type surface

`@func` is for pure, file-local expression calculations. Its parameter and result types now support:

- scalar types: `int`, `int64`, `float64`, `string`, `bool`;
- `any` for deliberately dynamic JSON values;
- arrays `[]T` and objects `map[string]T`, recursively, for example `[]string`, `[]int`, `map[string]any`, `[]map[string]any`.

Collection arguments are converted and validated recursively against the declared element/value types at call time; results are checked against the declared type. Scalar argument types remain compile-time checked. Use concrete collection types when the shape is known, and `any` inside a collection only for genuinely open JSON.

```nflow
@func events.appendLine(lines []string, event map[string]any) string {
  let kept = reverse(take(reverse(lines), 500));
  join(concat(kept, [replace(toJSON(event), "\n", " ")]), "\n")
}

@func events.nextSeq(last_line string) int {
  (fromJSON(last_line).seq ?? 0) + 1
}
```

`@func` remains pure: it cannot perform I/O or invoke actions, and the nondeterministic `now()` builtin is disabled. It is local to its source module; an `@include` exposes it through the include namespace. Use a typed helper pipeline when the calculation needs actions, schemas, or workflow composition.

## Projection shorthand: exact scope

Supported concise projection forms:

| Expanded | Concise | Requirement |
|---|---|---|
| `{ name: .name, email: .email }` | `{ name, email }` | Same-name current-input fields. |
| `{ id: .user.id }` | `{ .user.id }` | Output key is the leading-dot path's final segment. |
| `{ mode: req.mode, id: req.id }` | `{ req.mode, req.id }` | `req` is a declared typed request parameter/root. |
| `... .state, status: "active"` | same style | Whole-input/path spread only in the supported forms. |

Important limits:

- **Arbitrary `as` bindings do not support dotted shorthand.** With `... as app_event`, writing `{ app_event.app }` as shorthand is not valid; keep `{ app: app_event.app, ... }` explicit. A bare nested name is not path shorthand.
- In action argument lists, remember that a bare entry such as `name` refers to the current input; do not confuse argument-map shorthand with projection shorthand.
- Choose the shortest supported form only when it preserves meaning and context. Do not compress an expression until its dataflow or error behavior is hidden.
- Prefer multi-line projections for multi-field shapes and split oversized inline route lists or repeated literal rows across lines. A named constant or `@func` is better than one unreadable line when it remains clear and reusable.

## Before enabling strict lint

- Type each public pipeline boundary and every cross-module result used by another module.
- Normalize branch and recovery shapes; do not rely on downstream projections to repair an incompatible return type.
- Replace only genuinely static values with concrete schemas; keep deliberate dynamic fields explicit and documented.
- Run the strict lint on every root after normal lint and tests; enable it in the shared CI/task lint only when all roots are green.
