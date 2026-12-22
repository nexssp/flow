---
name: nexss-ecosystem
description: Help users and agents discover, understand, design, implement, test, and troubleshoot the Nexss ecosystem, especially NFlow workflows, Kernel capabilities, bundles, Go extensions, and srcpack context building. Use for Nexss onboarding, package/capability selection, NFlow syntax, source investigation, cross-repository srcpack view selection/composition, runtime behavior, or changes to Nexss code.
---

# Nexss Ecosystem

Use this skill to solve Nexss tasks from current evidence. Treat the catalogue as a discovery aid, not as proof that a package is installed, released, registered, or available in the user's host. Verify important claims against the user's checkout, current upstream sources, and the active runtime.

## Mental model

- **Kernel** supplies reusable Go execution primitives, typed actions, and runtime semantics. A Kernel API is not automatically an NFlow capability.
- **Flow / NFlow** is the language and runtime for composing registered capabilities into workflows. NFlow is domainless: its actions and features come from the active host registry and loaded bundles.
- **Nexss ecosystem ownership:** Before adding a capability to Flow or an application/service, search the existing owner-listed `nexssp/**` repositories. Use the [package catalogue](references/package-catalogue.md) and [repository architecture index](references/repository-architecture.md) to find candidates, then verify the current owner and its source/tests. Reuse or extend that owner; expose and consume it through an appropriate bundle and `@require` when NFlow needs it; keep orchestration and workflow policy in NFlow. Propose a focused `nexss_*` bundle/repository only if no existing owner fits, and never duplicate capability logic in an application/service.
- **NFlow schemas and JSON fields:** Declared `@schema` fields are JSON-visible by default, with the first letter lowercased (`Path` becomes `path`). Use `json:"-"` to omit a field; add an explicit JSON name only when you need to override the default. Use `field!` to require key presence and reserve `validate` tags for value constraints; reject malformed validation tags (for example, a leading comma) instead of silently normalizing them. Use `default` and `omitempty` only when their specific behavior is needed.
- **NFlow type discipline:** Treat pipeline and schema contracts as part of the workflow, keep `any` only at genuinely open JSON boundaries, and never weaken a contract to pass strict lint. `@func` supports scalar types, `any`, `[]T`, and `map[string]T` recursively. Projection shorthand has a limited scope; in particular, arbitrary `as` bindings do not support dotted path shorthand. See [NFlow type discipline](references/nflow-type-discipline.md).
- **Bundles and adapters** expose Go capabilities to a Flow host. A repository, directory, Go package, or embedded `.nflow` file is not available to a flow unless the host loads and registers it.
- **Executable CLI entrypoints** can stay in one `.nflow` file: use a transport adapter such as TCLI to bind commands to pipelines, then use `nflow build` to package that same workflow and its required modules. Do not add a separate Go/TCLI wrapper by default; see [NFlow build and TCLI entrypoint](references/nflow-build-and-tcli.md).
- **`@include`** imports NFlow source modules; **`@require`** loads extension bundles. Do not conflate them.
- **srcpack** builds focused, provenance-preserving source context; it reads source and does not edit repositories. It is a separate CLI, not installed by this skill: check `command -v srcpack` before relying on it. If missing and installation is permitted, inspect srcpack’s current `go.mod` and use the latest stable Go toolchain it supports to run `go install github.com/nexssp/srcpack/cmd/srcpack@latest`; ensure `GOBIN` or `GOPATH/bin` is on `PATH`, and verify with `srcpack --help` and `srcpack list`. Otherwise use focused repository-native tools.

## Operating rules

1. **Orient before advising.** Identify the user's goal, repository and working tree, branch, relevant host/runtime, supported Go toolchain, and local instructions. Check the current tree and changes before editing. Ask only for missing information that materially changes the answer.
2. **Verify, don't infer.** For language behavior, prefer the current implementation-backed Flow language reference and confirm it against compiler source and real `.nflow` fixtures/specs; when a walkthrough or example conflicts, do not copy unsupported syntax. For capability availability, inspect the target host's registry, bundle requirements, and wiring. For Go behavior, inspect the owning implementation and tests. A package name, README snippet, or successful lint is not runtime proof.
3. **Reuse before creating.** Search existing owner-listed `nexssp/**` repositories for the capability (use the [package catalogue](references/package-catalogue.md) and [repository architecture index](references/repository-architecture.md) as maps), then verify candidates in current source and tests. Reuse or extend the owning repository; expose or consume its capability through an appropriate bundle and `@require` where NFlow needs it. Keep orchestration and workflow policy in NFlow. Propose a focused `nexss_*` bundle/repository only if no existing owner fits, and never duplicate capability logic in an app/service. Then compose registered capabilities; write scalar values as direct typed literals and shaped values as projections; use only runtime keywords documented by the current Flow reference (for example, `noop` for pass-through), not names inferred from older examples. Use `@func` for pure expression calculations, macros for repeated source patterns, pipelines for named workflow composition, and `@include` for source modules. Add Go only for missing action-level behavior that cannot reasonably be composed or reused.
4. **Review NFlow at workflow scale.** For a nontrivial workflow change, inspect the whole entrypoint and simplify its dataflow and structure before editing line by line. Look for redundant state-copying projections, one-use pass-through pipelines, nested matches used only for fail-fast validation, duplicated view/report branches, and oversized inline templates. Apply the verified patterns in [NFlow idioms](references/nflow-idioms.md), especially `input`/`.`/`as` scope, projection and parenthesized named-argument semantics, `assert`, `@func`, and `@include`. Preserve behavior and readability; do not stop at token-level shortening or compress logic into obscure expressions.
5. **Treat performance as evidence-based.** Avoid needless allocations and copies. Prefer zero heap allocations in measured hot paths when practical, but do not optimize blindly or make zero-allocation a universal requirement. Benchmark representative work before adding atomics, lock-free algorithms, custom buffers, or other complexity.
6. **Respect side effects and boundaries.** Before running examples or tests, identify external calls, writes, notifications, account changes, secrets, and other side effects. Protect credentials and review generated context before sharing it. Use retries only when repeating the operation is safe or idempotency is enforced by the provider.
7. **Validate focused changes first.** Format the changed source, run the smallest relevant lint/static check, then focused tests and a safe runtime fixture when behavior requires it. Do not run the full suite for every edit; reserve broad gates for pull requests, releases, broad changes, or elevated risk. Static checks do not execute actions or prove external-service behavior. For exact Flow repository commands and gates, read [Flow repository guidance](references/flow-repository-guide.md); elsewhere follow that repository's current instructions.
8. **Report evidence and uncertainty.** Give the recommended answer, current source links, exact checks run and outcomes, host/config prerequisites, and remaining uncertainty. Distinguish verified facts from inference and “not found in inspected sources” from proof that no implementation exists. Never claim an API, test result, or successful run without evidence.
9. **Avoid unnecessary churn.** Make the smallest reviewable change, preserve unrelated code and useful comments, and do not restructure for cosmetic reasons. Do not pin moving Nexss code to tags or commits in reusable guidance; use the current checkout/default branch unless the user needs a historical reproduction.

## Task workflow

1. Classify the request: onboarding, package discovery, language/syntax, capability availability, workflow/runtime design, troubleshooting, or code change.
2. Read only the relevant reference(s) below. For source work, map the repository first and then inspect the owning implementation, fixtures, and tests.
3. Verify the actual Flow surface with current CLI help and the target host's `nflow list`, `show`, `catalog`, or `explain` commands as supported. Check `@require` declarations and host wiring.
4. Choose the smallest correct layer; explain alternatives only when they affect correctness, maintainability, safety, or cost.
5. Validate proportionately and report what was—and was not—verified.

## Reference guide

- **Writing/reviewing NFlow, macros, includes, or bundle requirements:** [NFlow idioms](references/nflow-idioms.md).
- **Typing NFlow contracts and migrating to strict lint:** [NFlow type discipline](references/nflow-type-discipline.md).
- **Schema-bound LLM tools and AI pipeline metadata:** [LLM tool patterns](references/llm-tool-patterns.md).
- **Exposing NFlow workflows as CLI commands or building a standalone executable:** [NFlow build and TCLI entrypoint](references/nflow-build-and-tcli.md).
- **Retries, errors, approval, replay, schemas, configuration, streams, or test/runtime boundaries:** [Flow runtime practices](references/flow-runtime-practices.md).
- **Mapping repositories, building source context, tracing undocumented behavior, or reviewing local changes:** [Source investigation with srcpack](references/source-investigation.md).
- **Selecting or combining cross-repository srcpack contexts for REST, AI, storage, sandbox, transport, testing, or tooling work:** [Nexss srcpack view catalogue](references/srcpack-views.md).
- **Package and repository discovery within the curated Nexss set:** [Package catalogue](references/package-catalogue.md). Revalidate current paths, availability, and scope before relying on it.
- **Checking architecture across all 21 owner-listed Nexss GitHub repositories:** [Repository architecture index](references/repository-architecture.md). Its `#arch` summaries follow current default revisions and are not behavior proofs.
- **Contributing to `nexssp/flow`, adding DSL features, or choosing focused verification commands:** [Flow repository guidance](references/flow-repository-guide.md).
- **Creating or reviewing Go code, performance-sensitive code, tests, or linting:** [Go implementation standards](references/go-implementation-standards.md).

## Current source starting points

Follow links from the current repositories when paths change. Prefer official docs and implementation/tests over secondary examples.

- Flow: [implementation-backed language reference](https://github.com/nexssp/flow/blob/main/docs/language-reference.md), [compiler source](https://github.com/nexssp/flow/blob/main/compiler/), [integrated specs](https://github.com/nexssp/flow/tree/main/spec), [language walkthrough](https://github.com/nexssp/flow/blob/main/docs/language.md), [README](https://github.com/nexssp/flow/blob/main/README.md), [CLI](https://github.com/nexssp/flow/blob/main/docs/cli.md), [extensions](https://github.com/nexssp/flow/blob/main/docs/extensions.md), and installers for [Linux/macOS](https://raw.githubusercontent.com/nexssp/flow/main/install.sh) and [Windows](https://raw.githubusercontent.com/nexssp/flow/main/install.ps1). When the walkthrough or an example conflicts with the reference and current implementation/fixtures, follow the latter.
- Kernel: [README](https://github.com/nexssp/kernel/blob/main/README.md).
- srcpack: [README](https://github.com/nexssp/srcpack/blob/main/README.md), [bundled cookbook](https://github.com/nexssp/srcpack/blob/main/bundles/system/cookbook.md), [selector cheat sheet](https://github.com/nexssp/srcpack/blob/main/docs/cheatsheet.md), and [GitHub source implementation](https://github.com/nexssp/srcpack/blob/main/bundles/github_source/remote.go). The CLI and moving `main` documentation can differ by release; inspect the installed `srcpack --help` and cookbook before relying on flags or target syntax.

The catalog and this skill are reusable guidance, not a substitute for checking today's source, actual CLI, or target host.
