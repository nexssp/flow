# Compile-time constants and runtime data

Flow has both compile-time text substitution and runtime values. They are
different mechanisms; neither is a general expression-interpolation system.

## Compile-time constants

`@const` declares a string value. During preprocessing, `${NAME}` references
are replaced textually in source lines that follow the declaration. A loaded
JSON object can be exposed as a named set of constants with `@const.load`:

```nflow
@const SUPPORT_QUEUE = "support.priority"
@const.load "settings.json" as settings

"${SUPPORT_QUEUE}"
```

If `settings.json` contains `{"queue":"support.review"}`,
`${settings.queue}` is replaced with that string. The file path is resolved
relative to the source file. `@const.load ... :schema=Settings` can validate
the loaded object against a schema declared earlier in the same source module.
Substitution is textual: quote and escape the replacement appropriately for
the NFlow syntax where it is inserted. Constants are module-local; `@include`
does not export an included module's constants into its parent.

These constants are useful for values that must be fixed in source before
compilation, including modifier values and static action arguments. They are
not runtime lookups and do not perform arithmetic or concatenate expressions.

`@config` and `@config.load` are separate directives. They populate compile-time
configuration metadata; they do not automatically become fields in the runtime
input or expression environment. Use `${...}` only where constant substitution
is intended, and pass runtime values through the pipeline input instead.

When a config key is available to the compiler, `@config.KEY` can also appear
inside an expression. The compiler replaces it with an escaped string literal
before validating and compiling the expression, so it remains a compile-time
value rather than a runtime lookup:

```nflow
@config:base="/srv/files"
{ path: @config.base + "/" + .path }
```

An expression that names an unknown config key fails compilation. Config values
are strings in expressions; quote or convert them as needed for the operation.

### Directive `from_config` binding

Directives that opt into the compiler helper can take their options from a
flattened `@config.load` section with `from_config "path"`. Load the config
before the directive that consumes it:

```nflow
@config.load:path="occ_rag.yaml" :prefix="occ"

@llm generator from_config "occ.generator" {
  timeout: "60s"
}
```

The selected section supplies the directive's option names; values written in
the directive block override them. A directive with a complete config section
may omit its block entirely. The path is a compile-time lookup in the
`@config`/`@config.load` metadata, not a runtime lookup, so this form shares the
rebuild requirements of other compile-time configuration.

`compiler.SplitFromConfigClause` parses the shared clause and
`compiler.DirectiveConfigSection` returns the selected flattened section. Each
directive still decides which option names it accepts and how it validates
them; directives that do not call these helpers reject `from_config` through
their normal option parser. This keeps the syntax and errors uniform without
forcing directives with incompatible source formats to share an option schema.

Hosts can supply the same flattened values without editing the flow:

```sh
nflow run flow.nflow --config app.yaml
```

`--config` accepts YAML, JSON, or TOML and is read on every invocation. Host
values are merged on top of `@config` and `@config.load` values, so a run flag
can override a source default; source collisions are still rejected. Host-side
runner users can pass `compiler.WithConfigMap(values)` in `runner.Config`
compile options (or install the same map with `compiler.WithCompileConfig` for
preprocessing). This is invocation-time configuration: source-mode `nflow run`
sees edits on the next invocation, while an already-built standalone binary
does not reload the file.

## Runtime data

Runtime values are supplied by the current input, action results, or runtime
capabilities. Use `.field` paths in projections, conditions, and supported
argument references; use `runtime.env` when a flow must read an environment
variable at execution time. A projection is an expression context:

```nflow
{ amount: 120, tenant_id: "acme" }
-> { subject: "audit." + .tenant_id, flagged: .amount > 100 }
```

Action calls use parentheses for their named argument list, and ordinary
argument values can be expressions too. Write `action(label: "ready")` for
literal text and `action(title: "Hello, " + .name)` or
`action(next: .count + 1)` for calculations; no extra parentheses around the
expression are needed. Parentheses are useful only for grouping when the
expression needs it. Schema-declared capability-reference slots and known
symbols retain their special data-position meanings.

## Module imports

`@include` imports a source module; it does not textually inline the file or
merge its compile-time declarations into the parent. Constants remain local to
their declaring module. Use `@include` to reuse exported module capabilities,
not as a shared-constants mechanism. `@require` independently loads extension
bundles.

```nflow
@include "payments.nflow" AS billing
@require github.com/example/transport/nexssflow@v1.2.3 as transport
```

The `@require` example is illustrative: that package must exist and be available
to the CLI harness or host. See the [language reference](language-reference.md)
for the active-bundle and runtime boundaries.
