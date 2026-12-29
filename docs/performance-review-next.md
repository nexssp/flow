# Performance review — next steps

Status after the 2026-12-29 session. The performance review work is complete;
remaining items below are follow-up hardening/optimization opportunities.

## Completed and guarded by tests

- Statement-based flattening of generated projection/dynamic expressions, with
  `TestGenerateKernelProgramHasNoImmediateExpressionClosures` guarding against
  reintroducing immediately-invoked expression closures.
- Shared generated pipeline action helpers, generated schema registry, include
  preprocessing cache, imported `@func`/macro reuse, source-index caching, and
  generated schema descriptors.
- Shared structural projection proxy types for `reflect.StructOf` reuse.
- Allocation/caching reductions in projection sequences, builtins, dynamic
  collections, generated environments, lexical binding, parallel-input cloning,
  embedded asset scopes, and symbol/scope merging.
- Runtime type split: `flowruntime` now owns `Position`, `SourceLine`,
  `SymbolNamespace`, `TypedSymbolValue`, source-line metadata helpers, the
  expression scope runtime/context helpers, and expression name constants;
  `compiler` aliases or forwards them for compatibility.
- Fixed nested dynamic map/slice statement target names so nested generated
  payloads cannot shadow each other.

## Follow-up hardening / optional next steps

1. Optionally move the remaining runtime-only helpers (environment building,
   symbol namespace merge, generated runtime metadata access) out of `compiler`
   into `flowruntime`, leaving compatibility wrappers where needed.
2. Remove remaining `compiler` imports from runtime `runner` files so generated
   binaries do not link the expr parser/checker/VM.
3. Continue allocation review only where measurable; run benchmarks before
   additional claims. Remaining candidates include projection callback
   environments and bind-action overhead.
4. Final production validation:
   - Run `go test ./...` with package timeouts long enough for the full
     `builder`/`cli` suites (the last run hit the 10-minute package timeout).
   - Re-run `go test ./builder -short` and the precompiled parity fixtures.
   - Confirm `golangci-lint run ./...` and `go vet ./...` are clean.
   - Investigate or explicitly document the pre-existing Windows CLI failure
     `TestGoActionSourceRunTypedFixtureAndFailures/accumulated-total-overflow`
     (source-run error is empty; likely command-line payload/length related).

## Release note

Release tags cut during this session: `v0.139.14` and the follow-up patch tag.
