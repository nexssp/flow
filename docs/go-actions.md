# Go actions

`@go action` lets a Flow file provide a Go implementation compiled into a standalone executable by `nflow build` or a cached harness by `nflow run`. Local `@schema` declarations generate the handler's input and output structs, so the handler uses typed values rather than `map[string]any`.

```nflow
@schema NormalizeInput {
  Name string `json:"name"`
}

@schema NormalizeOutput {
  Name string `json:"name"`
}

@go action normalizeUser
import (
  "context"
  "strings"
)

func NormalizeUser(ctx context.Context, input NormalizeInput) (NormalizeOutput, error) {
  input.Name = strings.TrimSpace(input.Name)
  return NormalizeOutput{Name: input.Name}, nil
}
@end

{ name: "  Ada  " } -> go.normalizeUser
```

The action name is a Go-style identifier. Its generated handler name is the action name with its first character uppercased; the runtime action is mounted as `go.<name>`. The handler signature must be:

```go
func HandlerName(ctx context.Context, input InputSchema) (OutputSchema, error)
```

Input and output schema names must resolve in the action's source-module namespace: declare them in that module or refer to a visible included schema by its include alias, such as `memory.ChatTurn` from the root. A handler block may contain imports and exactly one function declaration. Put additional helpers in a separate Go package/module and import it; arbitrary package-level declarations inside the block are not supported.

The names are derived consistently: `@go action normalizeUser` generates the exported Go handler `NormalizeUser`, and Flow calls it as `go.normalizeUser`.

Schema presence markers and value rules are separate: `Items!` requires the key, while `validate:"min=1,dive,required"` requires a non-empty list and validates each item. Numeric `gt`/`gte` and string `oneof` constraints are supported by the schema runtime. Input defaults are applied before handler invocation; output schemas are validated but output defaults are not applied. Schema violations are reported as validation errors with structured details from the schema runtime.

The handler receives the execution's `context.Context`. It must pass `ctx` to cancellation-aware I/O and check `ctx.Err()` in long CPU loops when early cancellation matters; the runtime does not forcibly interrupt arbitrary Go code. The action contract is one input object and one output object per invocation; there is no Go-action streaming signature.

### Trust, imports, and state

Go actions are trusted-code-only. Handler code and resolved Go dependencies execute with the process's operating-system permissions. Import validation checks Go import paths and whether their modules are present in the generated build; it is not an import allowlist or sandbox. There is no per-action capability marker or default-deny policy. Do not run untrusted `.nflow` sources or unreviewed `@include`/`@require` dependencies in a privileged process; use operating-system or container isolation when untrusted execution is required.

An action block cannot declare package variables, helper functions, or a mutex. Shared Go logic belongs in an imported package, included in the generated build through resolved `@require` dependencies. Direct requirement versions can be pinned, but pinning a direct selector does not freeze the full transitive dependency graph. Imported package state is process-local, not durable; any shared mutable state must be synchronized, and ledgers or caches that must survive runs belong in an external store.

### Caching, diagnostics, and editor support

The runner-harness cache identity includes the sorted requirements and resolved providers, fingerprints of local modules and workspace inputs, selected native bundles, Go runtime and build configuration, Flow/driver identity and source, and the generated Go-action files (including generated schemas and handler source). Editing a handler or schema therefore selects a different harness identity. The published cold/warm figures in the [CLI guide](cli.md#limitations-and-direction) use a small `@require ./helpers` fixture, not Go actions; there is not yet a Go-action-specific performance baseline.

The generator emits `//line` directives for handler source so Go compile diagnostics can point to the original `.nflow` file. Runtime panics are recovered as internal errors with stack capture; the resulting runtime trace is not a stable editor/source-map interface. `nflow fmt` preserves opaque `@go` bodies verbatim and does not run `gofmt` on them. There is no embedded-region `gopls` integration; format or edit the Go body with ordinary Go tooling where practical.

`nflow lint` emits a non-fatal extraction suggestion when an `@go` body exceeds 100 source lines. This is a heuristic only: keep Flow as the graph and orchestration layer, use inline actions for leaf logic, and extract reusable or domain-heavy Go code into packages.

## Schema field types

The generator maps schema fields to Go types for strings, booleans, integer widths (`int`, `int8` through `int64`, and unsigned integer widths), `float32`/`float64`, `time.Duration`, `any`, and locally declared nested schemas. Enum fields use their string wire value. Slices and pointers are retained when expressed by the schema declaration. Generated Go fields are exported by uppercasing the first character of the schema field name; the JSON tag retains the schema's wire name even when no `json` tag was written. Explicit JSON and other schema tags are copied. Runtime input and output cross the action boundary as JSON.

Map fields and slices of pointer elements are currently rejected with a source-oriented error. Unsupported schema field types are rejected rather than silently made dynamic.

## Build and runtime behavior

A file holds one top-level chain; join its steps with `->`.

Output validation is strict about arrays: a nil Go slice encodes as `null` and fails with `must be an array (got null)`. Return an empty slice such as `[]T{}` instead.

Precompiled builds (the default; `--embedded` opts out) accept inline and block `@config`, including `@config.load`. Values are fixed at build time unless exposed with `:cli` metadata, and `strict=true` still validates typed requests at run time.

Use `nflow build flow.nflow` to create the standalone executable (precompiled by default), or add `--embedded` for a source-embedded build. Both modes include the generated action library for supported declarations. `nflow run flow.nflow` supports Go actions by preparing or reusing a cached runner harness that compiles and mounts the generated handler. Direct in-process use of the generic runner without generated Go-action code still mounts an unavailable placeholder. Precompiled builds support local, declaration-only included modules (including nested includes) containing `@symbols`, supported `@schema` declarations, `@enum`, and `@go action` handlers, and lower `@assert` directives to direct Go checks. Included `@require` and executable child Flow bodies remain unsupported; external local or remote `@require` modules and loose local packages are supported via the cached compile harness and runtime-only bundle extraction. Go-action schemas use the same generated Go types and validation in precompiled builds as in normal builds, including nested schemas, slices, pointers, enums as strings, durations, and `any`; maps and slices of pointer elements remain rejected in both modes. The narrower static `<Name>.validate` action subset applies only when a schema is used as an explicit validation action, not when it is used solely by a Go action.

The [typed-shape fixture](../extensions/goactions/nflows/typed_shapes.nflow) exercises distinct input and output schemas, nested and slice fields, scalar/pointer/duration/`any` values, `required`, `min`/`dive`, `gt`, `gte`, `oneof`, input/output validation, handler errors, and checked `math.MaxInt64` arithmetic in source-run, normal builds, and precompiled builds. The [basic](../extensions/goactions/nflows/basic.nflow) and [duration](../extensions/goactions/nflows/duration.nflow) fixtures cover normal and precompiled builds as well.

Included sources retain separate namespaces. Root handlers can use a schema through its include alias, and included files can define `@go action` handlers callable through that namespace—for example, `memory.go.score`. Code generation gives each source module an isolated Go package, so same-named schema and action declarations in the root and child remain distinct. The [included-schema fixture](../extensions/goactions/nflows/included_schema_root_handler.nflow) and [included-action fixture](../extensions/goactions/nflows/included_action.nflow) execute in source-run, normal-build, and precompiled-build tests. `nflow lint` compiles the generated harness for sources that declare Go actions, so handler-body type errors are reported before building the standalone executable; executable builds still compile the action source as well.

In source-run and normal builds, an included module's own `@pipeline` may call its local Go action without an include qualifier, such as `go.score`; the local alias shadows a same-named base action only inside that module and is not re-exported. The [diamond include fixture](../extensions/goactions/nflows/included_pipeline_diamond.nflow) verifies public calls such as `left.go.score` and both child modules' unqualified `go.score` calls alongside the root `go.score`. It is not part of `--precompiled` coverage: that mode continues to reject executable child Flow bodies, although declaration-only nested includes are supported.

Handler imports may use the Go standard library or a module already included in the generated build module (Flow's build dependencies and modules brought in by resolved `@require` directives). A project `go.mod` beside the `.nflow` file is not merged into the generated build. If an action imports a module that is not included, the build reports the import's `.nflow` source position and asks you to include it through a resolved `@require` or another build dependency.
