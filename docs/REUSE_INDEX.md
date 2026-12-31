# Reuse index

Use this page to find the current owner of a capability, then verify its
contract in the implementation and tests. This is a navigation aid, not a
substitute for current source or package documentation.

## Search beyond Flow

Do not treat a Flow extension, bundle, or application-local helper as the default owner. Search the existing owner-listed Nexss repositories first, using the [package catalogue](../skills/nexss-ecosystem/references/package-catalogue.md) and [repository architecture index](../skills/nexss-ecosystem/references/repository-architecture.md) to identify likely owners. These indexes are discovery aids: verify the candidate's current API, implementation, tests, and Flow adapter/host wiring. Reuse or extend the owning repository; expose and consume it through an appropriate bundle and `@require` when NFlow needs it. Keep orchestration and workflow policy in NFlow, and propose a new focused `nexss_*` bundle/repository only if no existing owner fits. Never duplicate capability logic in an application or service.

## Reusable foundations

- **Domainless runtime primitives:** [Nexss Kernel](https://github.com/nexssp/kernel) owns actions, registries, streams, retries, timeouts, caching, hooks, classified errors, typed context, and rooted filesystem operations. Check its current package API and tests before adding a Flow-local primitive.
- **Optional Flow helpers:** [Nexss Flow Extras](https://github.com/nexssp/flow-extras) owns opt-in packages extracted from Flow, such as `fsstats` (`extra.summary`) and `poolctx` (`extra.pool.names`). Each capability has its own `nexssflow` adapter; require the capability package path (for example `github.com/nexssp/flow-extras/fsstats`) without adding optional helpers back into Flow core.

## Flow-owned behavior

- **Language and compiler:** [`compiler/`](../compiler/) owns parsing, compilation, schemas, and source diagnostics. Start with the [language reference](language-reference.md) and integrated [`spec/`](../spec/) fixtures.
- **Execution and lifecycle:** [`runner/`](../runner/) assembles execution and capability resolution; verify behavior in its focused tests.
- **DSL extensions and adapters:** [`extensions/`](../extensions/) owns Flow-specific directives, modifiers, actions, transports, and adapters. Follow the [extension guide](extensions.md).
- **Default bundle catalog:** [`native/`](../native/) defines default extension wiring; the implementations live under [`extensions/`](../extensions/).
- **Standalone and `@require` builds:** [`builder/`](../builder/) owns binaries and harness builds; [`cli/`](../cli/) owns command behavior. See [requirements](requirements.md) and the [CLI reference](cli.md).
- **Cross-package acceptance behavior:** [`spec/`](../spec/) contains integrated scenarios; see its [README](../spec/README.md).

For new behavior, prefer the current owner over a duplicate helper. Keep
extension behavior in an extension, compiler contracts in the compiler, and
execution lifecycle in the runner. Use `AGENTS.md` for the repository's
architecture and validation rules.
