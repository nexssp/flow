# Flow symbol namespaces

Use symbols for domain values that must stay consistent across routing, output construction, and assertions. Declare each file-local value once, then reference it by an unquoted `namespace.name` expression.

```nflow
@symbols invoice {
  clear: "CLEAR"
  needs_review: "NEEDS_REVIEW"
  review_queue: "ap-exceptions"
  report_file: "reconciliation-report.json"
}

{ status: invoice.needs_review, queue: invoice.review_queue }
@assert: result.status == invoice.needs_review
```

For identity-valued symbols such as operation names or status labels, use bare
names instead of repeating each value:

```nflow
@symbols memory { search, put, chat_turn }
# The comma-free form is also valid:
# @symbols memory { search put chat_turn }
```

Each bare name resolves to the same string as its name (`memory.search` becomes
`"search"`). Bare names may be mixed with the existing explicit `name: "value"`
form. Commas are optional between bare names; names may be on one line or
separate lines.

## Declaration and scope

- Namespace and symbol names are identifiers: letters or `_` first, then letters, digits, or `_`.
- Values declared by `@symbols` are strings. Quote values containing spaces or punctuation.
- A namespace and each member may be declared only once in one source module. Duplicate declarations fail preprocessing rather than silently choosing a winner.
- `@include "payments.nflow" AS billing` keeps the included declarations in their module; use `billing.queues.review` to access an exported symbol. Without `AS`, the file stem supplies the qualifier (`payments.queues.review`). An included unqualified `queues.review` does not enter the parent's local scope, so parent and child may each have a local `queues` namespace.
- Duplicate declarations in the same module are errors with diagnostics pointing to both the duplicate and original source locations. The same local declaration name in distinct modules is not a duplicate.
- File-local declarations never mutate the process-global registry. A local namespace completely shadows a global namespace of the same name, including for direct data-value resolution.

Extensions can provide process-global namespaces through `compiler.RegisterNamespace` or build-scoped namespaces through `Bundle.Symbols`. `BuildConfig` carries bundle namespaces in its compile options and runtime context; it does not register or replace them in the process-global registry. `RegisterNamespace` remains strict for global callers, while `ReplaceNamespace` explicitly replaces a global namespace.

## Where symbols resolve

The same global, build-scoped, and file-local environment is available in action data, `match` and projection expressions, `loop(... ) until(...)`, the `assert(...)` keyword, `@assert:` checks, and error-routing conditions. For DSL data positions, a known bare `namespace.name` is replaced with its declared value. In expression positions, it is a variable/member lookup.

Schema `default` and `validate` tag values can also refer to symbols, for example
`default:"memory.search"` and `validate:"oneof=memory.search memory.put"`.
Declare the namespace before the schema; the compiler substitutes the symbol's
string value and reports an unknown member within a declared namespace. See
[NFlow schemas](schema.md) for the typed validation example.

Unquoted pipeline-header modifier values also resolve exact symbol references
before the modifier's existing type validation. For example,
`:status=http_status.created` can use a declared string value such as `"201"`;
the status modifier still validates that value as an integer. Quote a value to
keep it literal. Imported symbols must use their explicit include alias, and
unresolved values are left for the modifier to validate as ordinary text.

Outside those explicitly supported contexts, symbols are not interpolated into
quoted strings, embedded Python/Go source, shell text, or arbitrary external
files. When a separate worker must use the same value, pass it as an argument or
through a structured input from Flow. For example, a Python worker can read
status values from `sys.argv` rather than carrying another copy of `"CLEAR"` and
`"NEEDS_REVIEW"` in its code.

## Precedence and collision guidance

Expression environments are assembled in this order:

1. Registered global namespaces.
2. Bundle namespaces attached to the current build, replacing a same-named global namespace.
3. File-local namespaces, replacing a same-named bundle or global namespace.
4. The current input/result environment, which takes precedence on a key collision.

Avoid naming an input field the same as a symbol namespace. This keeps expressions deterministic and makes the symbol declaration the single source of truth for the domain value.

`BundleConfigChecked` rejects duplicate symbol namespace names within one build. The same bundle namespaces can be used by multiple independent `BuildConfig` calls without changing global state. `RegisterNamespace` rejects an existing global name; callers that intentionally replace a global namespace must use `ReplaceNamespace` directly.
