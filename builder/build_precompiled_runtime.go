package builder

import (
	"errors"
	"fmt"
)

// precompiledRuntimeBundles keeps generated executables on bundle packages that
// expose a parser-free runtime constructor. Syntax, projection (used here only
// to parse literal object values), schema, source-metadata, config, macros,
// assert, pipeline, Kernel modifier, retry, and resilience bundles are
// build-time-only; summary parses Flow at runtime. Other bundles remain
// unsupported until they provide the same runtime-only boundary.
func precompiledRuntimeBundles(bundles []nativeBundleInfo, allBundles bool) ([]nativeBundleInfo, error) {
	if allBundles {
		return nil, errors.New("precompiled build does not support --all-bundles because it can link runtime Flow parsers; omit --all-bundles")
	}

	runtimeBundles := make([]nativeBundleInfo, 0, len(bundles))
	for _, bundle := range bundles {
		switch bundle.id {
		case "syntax", "projection", "func", schemaExtensionName, "require", descriptionExtensionName, "flow_version", "include", generatedCLIKindConfig, "macros", "assert", pipelineExtensionName,
			"modifiers_core", "modifiers_meta", "modifiers_auth", retryExtensionName, resilienceExtensionName, "constants", scopeExtensionName, "match", "loop", generatedApprovalName, embedExtensionName, "pool":
			continue
		case "summary":
			return nil, fmt.Errorf("precompiled build does not support bundle %q because it parses Flow source at runtime; remove @require summary or use nflow build --embedded", bundle.id)
		case "runtime", "goactions", "progress", "console", "fs", "external", "io", "stream_ops", "on_error", "symbols", "hook", "events",
			"bytes", "config_yaml", "decide", "template", "render", "nodes_bench", "nodes_dispatch", "nodes_distribute", "nodes_sequence", "realtime", "nodes_supervisor", "selftestkit", "data":
			runtimeBundles = append(runtimeBundles, bundle)
		default:
			return nil, fmt.Errorf("precompiled build does not yet support bundle %q because it has no parser-free runtime constructor; use nflow build --embedded", bundle.id)
		}
	}
	return runtimeBundles, nil
}
