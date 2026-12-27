# AGENTS.md — Nexss Flow

## 1. Nexss ecosystem-first reuse

Before adding capability code, search the existing owner-listed `nexssp/**` repositories for a current contract—not only Kernel and Flow. Use [`docs/REUSE_INDEX.md`](docs/REUSE_INDEX.md) for Flow-owned behavior and the Nexss [package catalogue](skills/nexss-ecosystem/references/package-catalogue.md) and [repository architecture index](skills/nexss-ecosystem/references/repository-architecture.md) to find likely owners; these are discovery maps, not proof. Use `rg` for known symbols or phrases in a bounded checkout, then verify candidates in the owning repository's current source, tests, and any Flow adapter or host wiring.

Follow this order:

1. Find the existing owner for the capability across `nexssp/**`; Kernel is the owner for domainless runtime primitives, Flow for its language/compiler/runner behavior, and focused Nexss packages for their domains.
2. Reuse the existing API or extend its owning repository. Do not move ownership into Flow or an application just because it is the current consumer.
3. When NFlow needs the capability, reuse or extend the owner's Flow adapter/bundle (for example, its `nexssflow` package) and consume it through `@require` where appropriate. Verify that the target host resolves and registers the bundle; a Go package or repository alone is not an NFlow capability.
4. Keep workflow composition, application orchestration, and workflow policy in NFlow. Use `@include` for NFlow source modules and `@require` for Go bundles.
5. Propose a focused new `nexss_*` bundle/repository only when no existing owner fits. Never duplicate capability logic in an application- or service-local implementation; an embedded host should wire the owning APIs/bundles rather than copy their behavior.

Use Kernel primitives whenever available for the domainless contracts it owns:

- `action.New`, `action.NewStream`, `action.NewOperator`;
- `action.Dynamic`, `action.InvokeAny`, typed action builders;
- `action.Registry` and `action.Library`;
- Kernel retry, timeout, cache, coalescing, streams, and composition;
- `xerr` for classified errors;
- `xctx` for typed context values and async scope isolation;
- `xfs` for path validation, rooted filesystem access, and atomic writes;
- `observe.Hook` and `observe.Sink` for lifecycle telemetry;
- `stream` and `ai/dag` instead of local stream/DAG implementations;
- `xtest` / `xtest/ktest` instead of local assertion or synchronization helpers.

Do not duplicate an existing owner's behavior in Flow nodes, runner code, transports, extensions, or app/service code. If a reusable domainless primitive is missing from Kernel, first verify that no other existing Nexss owner fits; then propose the smallest Kernel change or RFC.

## 2. Architecture boundaries

This repository is one Go module with package boundaries, not nested release modules.

- `compiler/` owns the compiler engine, parsing, AST, compile contracts, and the NFlow spec frontend.
- `extensions/` owns pluggable language features, adapters, `@require` integration, and extension-contributed self-test/conformance cases.
- `runner/` owns Flow execution assembly, capability resolution, lifecycle wiring, and cleanup.
- `builder/` owns standalone binary builds, external-module harness builds, and build metadata.
- `cli/` and `cmd/nflow/` provide the thin CLI frontend and dispatch to `builder/`.
- `native/` defines the shipped default bundle catalog/preset while preserving package discovery and tree-shaking.
- The root [`spec/`](spec/README.md) tree owns assembled app-level acceptance scenarios that cross package boundaries.
- `compiler/contracts/` owns execution-context bridges shared by runner and extensions.
- `nexssp/ai`, `nexssp/cost`, and other sibling packages own their domain logic.

Do not put AI, filesystem, provider, transport, or cost policy into the compiler or Kernel core.

## 3. Extension rule

Every new DSL feature must use the existing extension/bundle mechanism. Use the appropriate contribution point rather than modifying unrelated compiler code:

- directive: directive extension;
- modifier: modifier extension;
- primary/keyword: primary extension;
- reusable action/stream/operator: Kernel `action.Library`;
- compile-time advice: existing compiler advisor contract;
- pipeline behavior: existing wrapper/materializer contract;
- external capability: `@require` and a bundle package.

A new extension must include wiring tests and a runnable `.nflow` fixture for
every DSL feature it contributes: action, source, operator, directive, modifier,
or keyword primary. `nflows/` is the single source of truth for DSL correctness.
Any feature expressible as a `.nflow` program and assertable with `@assert:` must
be tested there, not only through Go code. `SelfTest()` and direct-action tests
cover parser internals, wiring, and behavior a fixture cannot express (live
network, subprocess isolation, host filesystem root); each such case must
document why it cannot be a fixture. Do not create a second registry, parser,
runner, or hook system.

For NFlow examples and specs, prefer `->` for sequential steps, same-name
projection shorthand, and `@assert { ... }` with direct map-result fields
(no redundant `result.`); omit parentheses around simple field arguments, using a
leading `let` when needed to avoid projection-entry ambiguity.

## 4. Duplicate and overwrite policy

Nothing silently overwrites or silently loses a registration.

- Duplicate action, stream, operator, directive, modifier, primary, bundle, transport, or binding names must return an error or fail loudly at construction.
- Missing canonical targets must return an error.
- Invalid options must return an error; never silently use a default when the user supplied an invalid value.
- `Library.Overrides` is the only explicit shadowing mechanism and must be limited to documented test/harness use.
- Do not add new short aliases to `action.Library.Aliases`.
- Prefer one canonical, qualified name such as `fs.read`, `transport.request`, or `ai.route`.
- Existing aliases must never shadow canonical names. New code must not depend on aliases.
- `@require ... as name` is a file-local namespace choice and is acceptable; it must not mutate the source library or global registry.

When changing registration code, add tests for:

1. duplicate canonical names;
2. duplicate aliases;
3. alias versus canonical collision;
4. alias pointing to a missing canonical name;
5. repeated mounts;
6. caller-owned library remaining unchanged.

## 5. Errors and context

- Compile/preprocess errors: `compiler.SourceError` with source file and line.
- Runtime/user errors: `xerr` (`BadRequest`, `Validation`, `NotFound`, `Forbidden`, `Conflict`, `Unavailable`, `Timeout`, `RateLimit`, `Internal`, as appropriate).
- Do not leak bare `errors.New` or unclassified `fmt.Errorf` across package boundaries.
- Context keys must use `xctx.NewKey[T]`; never string keys.
- Preserve trace, tenant, user, scope, and execution metadata.
- For work that outlives the request, use `xctx.CloneForAsync(ctx)` when the child can access or modify request scope.
- Always propagate cancellation and close resources deterministically.

## 6. Filesystem and external execution

- Validate untrusted paths with Kernel `xfs` and rooted filesystem APIs.
- Reject absolute paths, `..` traversal, and symlinks escaping the permitted root.
- Use `xfs.WriteFileAtomic` for durable state.
- Do not put Sandbox-specific behavior into generic `@embed`; embedding is a compile-time asset feature, while Sandbox is one possible consumer.
- External processes, WASM, HTTP, NATS, databases, and provider calls belong in adapters/extensions, not compiler.

## 7. Performance and concurrency

- Keep hot paths typed and avoid reflection after build time.
- Bound fan-out and worker creation.
- Do not add goroutines without a clear cancellation and cleanup path.
- Measure allocations before optimizing; do not claim zero allocations without benchmarks.
- Reuse Kernel composition, retry, timeout, cache, coalescing, and stream primitives.
- Avoid global mutable state and package-level execution registries.

## 8. Tests and validation

Use `xtest` / `xtest/ktest`; do not add `testify` or parallel assertion helpers.

- Do not use `time.Sleep` for synchronization; use deterministic channels, latches, or `xtest.Eventually`.
- Test duplicate registration, cancellation, cleanup, race safety, and error classification.
- Extension tests test extension behavior; Kernel runtime semantics are tested in Kernel.
- Run before delivery:

```sh
go test ./...
go test -race ./...
go vet ./...
golangci-lint run
```

Run relevant `task` targets and every affected `.nflow` example. A green unit suite is not enough when examples or CLI wiring changed.

## 9. Change discipline

- Inspect the current repository and dependency versions before editing.
- Do not apply code from an older Flow architecture without mapping it to the current package layout.
- Keep changes focused and document compatibility assumptions.
- If a core or Kernel change appears necessary, first write a short RFC describing the missing contract, alternatives considered, and why an existing extension/adapter cannot solve it.
- Update documentation and examples when public names, flags, contracts, or registration behavior changes.

## 10. Strict type discipline (mandatory)

- **NFlow (`.nflow`):** Do NOT use `any` in `@schema` fields, `@func` parameters/returns, or `@pipeline` signatures unless the test is explicitly testing `any` behavior. Use concrete types (`string`, `int`, `int64`, `float64`, `bool`, `duration`, `secret`, `[]T`, or a named `@schema`).
- **Go:** Never introduce `any` or untyped `map[string]any` parameters/fields in internal Go APIs when a concrete struct, typed slice/map, enum, or Go generic (`[T any]`) applies. Only Kernel boundaries (`action.AnyAction`, `action.Fn[any, any]`), JSON object maps, and `expr` AST evaluation returns may use `any`.
- **No silent type widening:** If a test or compiler check fails due to a type mismatch, fix the producer/consumer or add explicit coercion/validation—never weaken a schema or Go signature to `any` to make it compile.
