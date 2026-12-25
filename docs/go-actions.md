# Go actions

`@go action` lets a Flow file provide a Go implementation that is compiled into a standalone executable by `nflow build`. The local `@schema` declarations are the source of the generated Go input and output structs, so action handlers use typed values rather than `map[string]any`.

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

Both schema names must be declared locally in the same root `.nflow` file. A handler block may contain imports and exactly one function declaration. Put additional helpers in a separate Go package/module and import it; arbitrary package-level declarations inside the block are not supported.

## Schema field types

The generator maps schema fields to Go types for strings, booleans, integer widths (`int`, `int8` through `int64`, and unsigned integer widths), `float32`/`float64`, `time.Duration`, `any`, and locally declared nested schemas. Enum fields use their string wire value. Slices and pointers are retained when expressed by the schema declaration. Generated Go fields are exported by uppercasing the first character of the schema field name; the JSON tag retains the schema's wire name even when no `json` tag was written. Explicit JSON and other schema tags are copied. Runtime input and output cross the action boundary as JSON.

Map fields and slices of pointer elements are currently rejected with a source-oriented error. Unsupported schema field types are rejected rather than silently made dynamic.

## Build and runtime behavior

Use `nflow build flow.nflow` to create the standalone executable. `nflow build --precompiled flow.nflow` is supported as well; both modes include the generated action library. The generated implementation runs in those built executables. `nflow run flow.nflow` also supports Go actions by preparing or reusing a cached runner harness that compiles and mounts the generated handler. Direct in-process use of the generic runner without generated Go-action code still mounts an unavailable placeholder. Precompiled builds do not yet support `@enum` or `@assert` directives. Their Go-action schema generation also rejects pointers, collections, embedded fields, enums, and nested schemas; use the normal build mode when an action needs those shapes.

The [typed-shape fixture](../extensions/goactions/nflows/typed_shapes.nflow) exercises distinct input and output schemas, nested and slice fields, scalar/pointer/duration/`any` values, a constrained status string, input and output validation, and handler error propagation through source-run and normal builds. The existing [basic](../extensions/goactions/nflows/basic.nflow) and [duration](../extensions/goactions/nflows/duration.nflow) fixtures cover normal and precompiled builds for the currently supported simpler fields.

Go actions must be declared in the root source file; actions inside included source modules are not supported yet. The action source is compiled as part of the executable build, so Go compile and link errors are reported by the build.

Handler imports may use the Go standard library or a module already included in the generated build module (Flow's build dependencies and modules brought in by resolved `@require` directives). A project `go.mod` beside the `.nflow` file is not merged into the generated build. If an action imports a module that is not included, the build reports the import's `.nflow` source position and asks you to include it through a resolved `@require` or another build dependency.
