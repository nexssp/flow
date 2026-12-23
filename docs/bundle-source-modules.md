# Bundle source modules

A `compiler.Bundle` can ship reusable `.nflow` modules beside its Go actions. The source stays in the bundle's own `fs.FS`; consumers select an exported module with `@include` instead of copying it into their application directory.

## Bundle API

Use `SourceModules` for the filesystem and list every public source entry in `ExportedModules`:

```go
compiler.Bundle{
    ID:             "si-ai",
    Libraries:      []action.Library{aiLibrary},
    SourceModules:  sourceFiles,
    ExportedModules: []string{"nflows/lib/critic.nflow"},
}
```

Export paths are slash-separated paths rooted at `SourceModules`, must name existing `.nflow` files, and cannot contain traversal. Paths omitted from `ExportedModules` remain private, even if the filesystem contains them. A bundle with Go actions only can leave both fields unset.

## Importing a module

The source qualifier is the local alias from `@require` (or a simple bundle ID when no alias is specified). The path after the colon is looked up in that bundle's exported-module list and filesystem:

```nflow
@require github.com/nexssp/si-ai@v1.2.3 as ai
@include ai:nflows/lib/critic.nflow AS critic

critic.pipeline.si_ai_critic
```

`AS critic` has the same meaning as for a file include: the module's declarations stay in a separate source scope, and its exported pipeline is available under `critic.pipeline.*`. Without `AS`, the module filename stem remains the include namespace. The `ai` qualifier only selects the required bundle; it does not replace the include namespace.

The imported module is preprocessed and compiled at build/compile time. Its actions are the Go actions from the same resolved bundle instance, so the module and capabilities share one package version. This does not add a runtime source loader or change Kernel behavior.

Ordinary filesystem includes such as `@include "./local/child.nflow"` continue to resolve relative to the including file. Relative includes made by a bundled module resolve within that bundle, including private implementation files; consumers still cannot name those private files directly with `bundle:path`. An unknown or ambiguous qualifier, a missing required bundle, an invalid path, or a direct include of a private module produces a compile-time error.

Relative `@require` declarations inside an exported module use the directory corresponding to that module in the bundle package. A bundle built from an arbitrary `fs.FS` can set `SourceModuleRoot` to the on-disk directory corresponding to the root of `SourceModules`; external-package harness discovery resolves this root from the Go package directory. Synthetic `bundle://` paths remain source identities and are not filesystem bases.

That root is a physical path on the machine that discovers the bundle (for remote packages, typically the Go module cache). The generated runtime requirement metadata retains it so nested relative `@require` declarations can resolve; moving the generated harness to a host without the same source tree can therefore break those declarations. Keep the source tree available at that path, or perform harness discovery in the deployment environment.

Standalone `nflow build` rejects local `@require` declarations found inside imported bundle source modules. The generated executable cannot guarantee that the original physical source tree will remain available; use `nflow run` or make the nested dependency a versioned module instead.

## Harness API compatibility

The CLI uses graph-aware harness APIs and forwards requirements discovered inside imported bundle modules. External callers should pair `EnsureHarnessCLIContextWithRequirements` or `EnsureThinHarnessContextWithRequirements` with `ExecHarnessWithRequirementsContext` (or `RunHarnessWithRequirementsContext` when supplying streams), passing the returned expanded requirements on each run. The older `EnsureHarnessContext` / `EnsureHarnessCLIContext` followed by `ExecHarnessContext` flow does not return those graph-expanded requirements; it cannot reliably construct runtime bundles declared inside imported bundle modules. Existing callers using bundle modules with nested `@require` declarations must migrate to the `WithRequirements` path.

Go hosts that call the exported packages directly must install the shipped native wiring before invoking them: `builder.SetNativeIntegration(builder.NativeIntegration{Directives: native.Directives, PlanBuild: native.PlanBuild})` for `builder` directives and build planning, `cli.SetNativeFactories(native.Bundles, native.SelftestBundlesFrom)` for `cli` entry points, and `selftest.SetDefaultBundlesFactory(native.SelftestBundles)` for `selftest.Run` / `selftest.Sections`. `cmd/nflow/main.go` performs this wiring at startup. Generated harnesses instead pass their selected native bundle subset through `RunWithBundleFactoriesAndNative`.
