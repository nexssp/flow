# 🌀 Nexss Flow

[![CI](https://github.com/nexssp/flow/actions/workflows/ci.yml/badge.svg)](https://github.com/nexssp/flow/actions/workflows/ci.yml)
[![Latest tag](https://img.shields.io/github/v/tag/nexssp/flow?sort=semver&label=latest%20tag)](https://github.com/nexssp/flow/tags)
[![Go Reference](https://pkg.go.dev/badge/github.com/nexssp/flow.svg)](https://pkg.go.dev/github.com/nexssp/flow)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)

Runnable examples are maintained in the central [Nexss Ecosystem Examples repository](https://github.com/nexssp/examples/tree/main/flow).

Nexss Flow is a Go runtime and language for composing `.nflow` programs from registered actions. The `nflow` CLI runs flows and inspects the active compiler surface.

Use `nflow fmt` to format Flow source from the CLI or an editor; use `nflow lint` when you need full preprocessed, registry-aware validation. See the [CLI guide](docs/cli.md#format-flow-source) for formatter modes and safety behavior.

## Install

Prebuilt CLI downloads are published on [GitHub Releases](https://github.com/nexssp/flow/releases) for Linux, macOS, and Windows (amd64 and arm64), with SHA-256 checksums. See [CLI releases](docs/releases.md) for archive details and publishing instructions.

Install the latest prebuilt release without Go on Linux or macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/nexssp/flow/main/install.sh | sh
```

On Windows, download and run the PowerShell installer; it verifies the archive and adds the per-user install directory to `PATH`:

```powershell
Invoke-WebRequest https://raw.githubusercontent.com/nexssp/flow/main/install.ps1 -OutFile install.ps1
powershell -ExecutionPolicy Bypass -File .\install.ps1
```

Both installers accept a pinned version; see [installer options](docs/releases.md#install-with-a-script).

Alternatively, install the CLI with Go:

```sh
go install github.com/nexssp/flow/cmd/nflow@latest
nflow version
```

Make sure Go's binary directory (`$(go env GOBIN)`, or `$(go env GOPATH)/bin` when `GOBIN` is unset) is on your `PATH`.

## Quick start

From the central examples checkout:

```sh
git clone https://github.com/nexssp/examples.git
cd examples
nflow lint flow/00_flow_basics/04_data_transformation.nflow
nflow run flow/00_flow_basics/04_data_transformation.nflow
```

The example projects a nested value into a new shape and prints:

```json
{
  "id": 101,
  "name": "Maksymilian",
  "status": "active",
  "summary": "Maksymilian (ID: 101) is active"
}
```

## Recommended syntax

Write new flows with the current composable syntax: pipeline operators such as `->`, projections such as `{ id, name: .customer.name }`, and named action calls such as `orders.get(order_id: .order_id)`. The older `action(key=value, ...)` form is kept only for compatibility with existing flows; do not use it as the pattern for new code. See the [syntax walkthrough](docs/language.md) and [language reference](docs/language-reference.md).

## Examples

The introductory flows are checked by CI in the central examples repository: each one must pass `nflow lint` and run successfully from the examples checkout.

- [Logging and debug](https://github.com/nexssp/examples/tree/main/flow/00_flow_basics/01_logs_and_debug.nflow)
- [Timeout and fallback](https://github.com/nexssp/examples/tree/main/flow/00_flow_basics/02_sleep_and_timeout.nflow)
- [Dynamic dispatch](https://github.com/nexssp/examples/tree/main/flow/00_flow_basics/03_dynamic_routing.nflow)
- [Data transformation](https://github.com/nexssp/examples/tree/main/flow/00_flow_basics/04_data_transformation.nflow)
- [Error handling and retry](https://github.com/nexssp/examples/tree/main/flow/00_flow_basics/06_error_handling_and_retry.nflow)
- [Parallel actions](https://github.com/nexssp/examples/tree/main/flow/00_flow_basics/07_parallel_actions.nflow)

Run the complete set locally with `task examples:nflow` from the central examples repository, or run an individual flow with `nflow run <file.nflow>`.

## Integrated specifications

The root [`spec/`](spec/README.md) suite contains deterministic, real-world workflows that combine extensions with scenario-local custom bundles. It covers order intake, support triage and safe recovery, and payment reconciliation. Run its static lint gate with `task lint:nflow` and execute its assertions with `nflow test ./spec` (or `task test:nflow`). The existing `task specs` target remains available and CI continues to run it. `task test` runs Go tests, including native extension conformance and the host-root embed fixture, but not integrated scenarios. See [focused syntax checks](docs/cli.md#self-test) for a smaller verification scope.

## Verify without running a flow 🌀

Use `nflow lint <file.nflow>` for a static check, or pass a directory or Go-style recursive target such as `nflow lint ./flow/...` to discover sources automatically. It preprocesses each file, parses its pipeline, and checks referenced atoms and modifiers against that file's active registry; it does **not** execute flows. Lint is not a substitute for exercising runtime behavior, and it does not prove every expression or input will succeed.

For local performance measurements, use `nflow self bench`; it compiles and runs the bundled benchmark scenarios in-process, with warmup excluded from the reported timings. Its text report graphs phase-level Go heap allocations; add `--profile` for per-action warm timing (including profiler hook overhead). This is separate from `nflow self test`, which checks feature correctness. See the [CLI guide](docs/cli.md#benchmark-built-in-scenarios) for filters, custom scenario paths, metrics, and safety details.

The similarly named build commands do different jobs:

- `nflow build -o ./bin/my-flow flow/00_flow_basics/04_data_transformation.nflow` creates a standalone executable using source-free precompiled generation by default. Use `--embedded` to embed the `.nflow` source and keep the full interpreter language, `summary`, and ad-hoc runtime `--assert`; see the [CLI build guide](docs/cli.md#source-free-generated-builds-default). This is a packaging/build command, not a check-only validator; the flow runs when you launch the generated executable. Build flags may precede or follow the input path; use `nflow help build` for supported options.
- `task build` compiles the repository's Go packages. It does not validate or execute `.nflow` files.
- `task test` runs the repository's short test suite. Use `task test -- ./runner` to target a package, `task test:race` for race detection, and `task ci` for the configured local Taskfile gate; it is not the complete hosted GitHub Actions suite.

## Repository workflows

Use [Task](https://taskfile.dev) for common local checks. The hosted GitHub Actions workflow also runs separate module-tidy, build, NFlow spec-lint, harness, and benchmark checks, so `task ci` alone is not a substitute for every hosted check.

```sh
task --list
task test
task test -- ./runner
task lint:nflow
task test:nflow
task test:smoke
task bench
task ci
```

### Fast development loop

`go test` and `golangci-lint` are designed to be cached. Do **not** pass
`-count=1` after every edit; reserve it for final verification. Start with the
changed package and an exact test pattern:

```sh
task test:dev -- ./compiler -run 'TestResolveArgSchema|TestBundleArgumentSchemas'
task lint:new -- ./compiler
```

`test:dev` keeps Go’s test cache, enables `-short`, and limits package
parallelism to reduce CPU contention. As the change grows, widen to affected
packages (`task test -- ./compiler ./extensions/schema`) and run the full
`task test:nocache` / `task lint` gate before merging. See
[CONTRIBUTING.md](CONTRIBUTING.md) for the complete development workflow.

## Documentation

- [Flow language and runtime reference](docs/language-reference.md) — implementation-backed syntax, validation, runtime, extensions, and CLI boundaries
- [Language syntax walkthrough](docs/language.md)
- [Symbol namespaces and single-source values](docs/symbols.md)
- [CLI and runtime](docs/cli.md)
- [Managing requirements](docs/requirements.md)
- [Extension bundles](extensions/README.md)
- [Durable runner execution](docs/runner-durability.md)
- [Approval pause and resume](docs/approval-resume.md)
- [Resilience policies](docs/resilience.md)
- [Error recovery](docs/on-error.md)
- [Schemas and validation](docs/schema.md) and [runtime validation](docs/validation.md)
- [Integrated specifications](spec/README.md)
- [Practical secure-pipeline examples](https://github.com/nexssp/examples/tree/main/flow/01_secure_pipeline/README.md)
- [Editor setup for VS Code and Zed](docs/editors.md)

## Microkernel and extensions

Nexss Flow uses a microkernel-style design: `compiler.Bundle` is the contract through which bundles contribute action libraries and compiler extensions. The CLI assembles its built-in bundles, while `@require` can load a bundle for a flow; a package's presence under `extensions/` alone does not enable it. See the [extension guide](extensions/README.md) for the current bundle model.
