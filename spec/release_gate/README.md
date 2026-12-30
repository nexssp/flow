# Master release-gate flows

This directory is the fast, practical Flow-core smoke layer. It complements
`nflow self test` and the extension fixtures; it does not replace them.

## Entry points

- `master.nflow` — deterministic positive-path tour: declarations, schemas,
  enums/symbols, typed pure functions, macros, includes, config/const loads,
  state preservation, JSON clean/parse, profiles, scopes, hooks, data/streams,
  pool/dispatch/distribute, runtime.call, wrap/pick, race, parallel, match,
  each, loops, conditionals, fallback, on_error, and all assertion forms.
- `master-errors.nflow` — practical recovered-error cases: schema validation,
  classified timeout, fallback, and caught runtime assertion failure.
- `invalid/*.nflow` — expected compile-error fixtures. They are nested so
  `nflow test ./spec` does not execute them as passing entrypoints.

## Commands

```powershell
nflow lint spec/release_gate/master.nflow
nflow run spec/release_gate/master.nflow
nflow lint spec/release_gate/master-errors.nflow
nflow run spec/release_gate/master-errors.nflow
go test ./spec/release_gate -count=1
```

`nflow test ./spec` runs both master entrypoints together with the rest of the
integrated specifications.

## Deliberately separate

Expected compile failures cannot appear in a passing Flow file because
compilation stops before execution. Approval gates intentionally pause, so
pause/resume needs an approval-aware runner rather than a one-shot master.
Host-dependent features (network, filesystem roots, external providers, and
sleep/uuid/env nondeterminism) belong in dedicated host-matched tests.
