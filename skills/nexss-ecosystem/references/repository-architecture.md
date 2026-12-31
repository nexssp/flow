# Nexss repository architecture index

Use this index to choose where to investigate across the owner-listed Nexss GitHub repositories. It records the source areas present in each repository’s current architecture map; it is not a substitute for reading implementation, tests, host wiring, or the [package catalogue](package-catalogue.md).

## Source and scope

Each entry was inspected with srcpack’s `#arch` profile and a remote selector without `?ref`, so srcpack resolved that repository’s current default revision. The profile maps declarations and signatures, not implementation bodies or comments. It can guide source selection, but it does not prove runtime behavior, bundle registration, or deployment availability. Re-run the selector before relying on a moving source detail; use [Source investigation with srcpack](source-investigation.md) for deeper checks.

This index and the package catalogue cover the same full 22-repository set supplied by the owner. The catalogue gives package purposes and integration cautions; this index summarizes source areas for investigation.

To refresh one repository’s architecture map, pack it separately:

```sh
srcpack pack 'github:nexssp/auth#arch' -o /tmp/auth-arch.md
```

The complete 22-selector set exceeds srcpack’s current 1.1M-token selection guard when packed in one invocation; use one repository selector per invocation. Do not add `?ref=`, a tag, or a commit unless a task explicitly needs historical or reproducible source.

## Repository map

| Repository | Current `#arch` source areas and noteworthy surfaces |
|---|---|
| [kernel](https://github.com/nexssp/kernel) | `action`, `ai/dag`, `broadcast`, `node`, `observe`, `ringbuf`, `secret`, `stream`, `timing`, `xctx`, `xerr`, `xfile`, `xfs`, and `xtest`. See the package catalogue for package roles. |
| [flow](https://github.com/nexssp/flow) | `builder`, `cli`, `cmd`, `compiler`, `extensions`, `formatter`, `internal`, `native`, and `runner`. See [Flow repository guidance](flow-repository-guide.md) and the language/runtime references for behavioral details. |
| [flow-extras](https://github.com/nexssp/flow-extras) | `fsstats` and `poolctx` helper packages, each with a package-local `nexssflow` adapter; runnable `@require` examples. Optional/retired helpers stay outside the Flow module; see the [package catalogue](package-catalogue.md). |
| [srcpack](https://github.com/nexssp/srcpack) | `bundles`, `cmd`, `nexssflow`, `nflows`, and `parser`; source packing, parsing, CLI, and Flow adapter surfaces. |
| [ai](https://github.com/nexssp/ai) | `engine`, `gateway`, `memory`, `retrieval`, `weights`, `extensions`, `nexssflow`, `nflows`, and `cmd`; the map also contains skill assets. |
| [transport](https://github.com/nexssp/transport) | `thttp`, `tcli`, `tbus`, `tmsg`, `tworker`, `cron`, `bus`, `codec`, `identity`, `message`, and `internal`; adapter-specific Flow packages also appear under transport areas. |
| [transportnats](https://github.com/nexssp/transportnats) | `tnats` and `nexssflow`; NATS transport and its Flow adapter. |
| [testkit](https://github.com/nexssp/testkit) | Module-root test helpers plus `chaos` and `rpc`. |
| [transportai](https://github.com/nexssp/transportai) | `ta2a`, `tmcp`, and `nexssflow`; A2A/MCP transports and Flow facades. |
| [transportquic](https://github.com/nexssp/transportquic) | A small `tquic` surface: a `Transport` wrapping `thttp.Transport`, `AltSvcMiddleware`, and a Flow bundle. The architecture map is deliberately narrow; inspect current source before assuming additional QUIC APIs. |
| [validation](https://github.com/nexssp/validation) | Root validation APIs, `validate`, and action/hook/regex helpers. |
| [storage](https://github.com/nexssp/storage) | Root storage contracts plus `blobref`, `memory`, `postgres`, `redis`, `sqlite`, and `nexssflow`. |
| [cost](https://github.com/nexssp/cost) | Root accounting/ledger surface, `adapters`, `nexssflow`, and `testkit`. |
| [observability](https://github.com/nexssp/observability) | Root instrumentation plus `actionhook`, `dbtrace`, `events`, `httptrace`, `llm`, and `nexssflow`. |
| [sandbox](https://github.com/nexssp/sandbox) | Root contracts, `docker`, `podman`, `internal`, and `nexssflow`. See the package catalogue for the host-boundary cautions. |
| [repo](https://github.com/nexssp/repo) | Root provider API, `cmd/repo`, `cmd/repopeek`, and `nexssflow`. |
| [lang](https://github.com/nexssp/lang) | `core`, `extract`, `contract`, `languages`, `cmd/nexss-lang`, and `nexssflow`. |
| [ops](https://github.com/nexssp/ops) | `analyzer`, `backendgen`, `deploygen`, `flowstudio`, `observability`, `pprof`, `sourceprofile`, and `cmd`. |
| [auth](https://github.com/nexssp/auth) | Authentication service and stores; browser sessions, JWT, OAuth providers, HTTP routes/request boundaries, RBAC/tenant features, MFA, and `security` controls (rate limits, fail2ban, distributed locks); includes a `nexssflow` bundle and NFlow route modules. Treat integrations and security policy as host-configured, and inspect implementation/tests before advising on behavior. |
| [ssh](https://github.com/nexssp/ssh) | `bundles/ssh` covers profiles, OpenSSH configuration/key setup, host-key handling, command execution, and output/time limits; `bundles/sftp` covers bounded file transfers; `nexssflow` exposes the bundle and profile-provider seam. Inspect current safety and host-key behavior before using it. |
| [db](https://github.com/nexssp/db) | The map shows a `nexssflow` SQL bundle, driver placeholder rewriting, and a `.nflow` quickstart. Do not infer additional standalone Go packages or driver support from this small map; verify current source and host wiring. |
| [desktop](https://github.com/nexssp/desktop) | File/folder picker contracts, loopback listener, logging, shortcut parsing/platform hooks, and persisted window placement; includes a `nexssflow` adapter and NFlow examples. The map shows platform-specific implementation files, so check the target OS before relying on an operation. |

For package purposes, installation notes, and Flow availability cautions across all 22 repositories, use the [package catalogue](package-catalogue.md). For task-oriented combinations of already-defined srcpack views, use the [Nexss srcpack view catalogue](srcpack-views.md); this index does not define or claim new saved Flow views.
