# Reuse index

Use this page to find the current owner of a capability, then verify its
contract in the implementation and tests. This is a navigation aid, not a
substitute for current source or package documentation.

## Reusable foundations

- **Domainless runtime primitives:** [Nexss Kernel](https://github.com/nexssp/kernel) owns actions, registries, streams, retries, timeouts, caching, hooks, classified errors, typed context, and rooted filesystem operations. Check its current package API and tests before adding a Flow-local primitive.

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
