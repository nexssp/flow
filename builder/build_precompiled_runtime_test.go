package builder

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestPrecompiledRuntimeBundlesExcludeCompileTimeExtensions(t *testing.T) {
	bundles := []nativeBundleInfo{
		{id: "syntax", pkg: "github.com/nexssp/flow/extensions/syntax"},
		{id: "projection", pkg: "github.com/nexssp/flow/extensions/projection"},
		{id: "schema", pkg: "github.com/nexssp/flow/extensions/schema"},
		{id: "require", pkg: "github.com/nexssp/flow/extensions/require"},
		{id: "description", pkg: "github.com/nexssp/flow/extensions/description"},
		{id: "flow_version", pkg: "github.com/nexssp/flow/extensions/flow_version"},
		{id: "include", pkg: "github.com/nexssp/flow/extensions/include"},
		{id: "config", pkg: "github.com/nexssp/flow/extensions/config"},
		{id: "macros", pkg: "github.com/nexssp/flow/extensions/macros"},
		{id: "assert", pkg: "github.com/nexssp/flow/extensions/assert"},
		{id: "pipeline", pkg: "github.com/nexssp/flow/extensions/pipeline"},
		{id: "runtime", pkg: "github.com/nexssp/flow/extensions/runtime"},
		{id: "goactions", pkg: "github.com/nexssp/flow/extensions/goactions"},
		{id: "progress", pkg: "github.com/nexssp/flow/extensions/progress"},
		{id: "console", pkg: "github.com/nexssp/flow/extensions/console"},
		{id: "fs", pkg: "github.com/nexssp/flow/extensions/fs"},
		{id: "external", pkg: "github.com/nexssp/flow/extensions/external"},
		{id: "io", pkg: "github.com/nexssp/flow/extensions/io"},
		{id: "stream_ops", pkg: "github.com/nexssp/flow/extensions/stream_ops"},
		{id: "on_error", pkg: "github.com/nexssp/flow/extensions/on_error"},
		{id: "symbols", pkg: "github.com/nexssp/flow/extensions/symbols"},
		{id: "modifiers_core", pkg: "github.com/nexssp/flow/extensions/modifiers_core"},
		{id: "modifiers_meta", pkg: "github.com/nexssp/flow/extensions/modifiers_meta"},
		{id: "modifiers_auth", pkg: "github.com/nexssp/flow/extensions/modifiers_auth"},
		{id: "retry", pkg: "github.com/nexssp/flow/extensions/retry"},
		{id: "resilience", pkg: "github.com/nexssp/flow/extensions/resilience"},
		{id: "constants", pkg: "github.com/nexssp/flow/extensions/constants"},
		{id: "scope", pkg: "github.com/nexssp/flow/extensions/scope"},
		{id: "match", pkg: "github.com/nexssp/flow/extensions/match"},
		{id: "loop", pkg: "github.com/nexssp/flow/extensions/loop"},
		{id: "approval", pkg: "github.com/nexssp/flow/extensions/approval"},
		{id: "pool", pkg: "github.com/nexssp/flow/extensions/pool"},
		{id: "hook", pkg: "github.com/nexssp/flow/extensions/hook"},
		{id: "bytes", pkg: "github.com/nexssp/flow/extensions/bytes"},
		{id: "config_yaml", pkg: "github.com/nexssp/flow/extensions/config_yaml"},
		{id: "decide", pkg: "github.com/nexssp/flow/extensions/decide"},
		{id: "template", pkg: "github.com/nexssp/flow/extensions/template"},
		{id: "render", pkg: "github.com/nexssp/flow/extensions/render"},
		{id: "nodes_bench", pkg: "github.com/nexssp/flow/extensions/nodes_bench"},
		{id: "nodes_dispatch", pkg: "github.com/nexssp/flow/extensions/nodes_dispatch"},
		{id: "nodes_distribute", pkg: "github.com/nexssp/flow/extensions/nodes_distribute"},
		{id: "realtime", pkg: "github.com/nexssp/flow/extensions/realtime"},
		{id: "nodes_supervisor", pkg: "github.com/nexssp/flow/extensions/nodes_supervisor"},
		{id: "data", pkg: "github.com/nexssp/flow/extensions/data"},
		{id: "nodes_sequence", pkg: "github.com/nexssp/flow/extensions/nodes_sequence"},
	}

	runtimeBundles, err := precompiledRuntimeBundles(bundles, false)
	if err != nil {
		t.Fatal(err)
	}
	wantRuntimeBundles := []string{"runtime", "goactions", "progress", "console", "fs", "external", "io", "stream_ops", "on_error", "symbols", "hook", "bytes", "config_yaml", "decide", "template", "render", "nodes_bench", "nodes_dispatch", "nodes_distribute", "realtime", "nodes_supervisor", "data", "nodes_sequence"}
	if len(runtimeBundles) != len(wantRuntimeBundles) {
		t.Fatalf("runtime bundles = %#v, want %d runtime bundles", runtimeBundles, len(wantRuntimeBundles))
	}
	for i, want := range wantRuntimeBundles {
		if runtimeBundles[i].id != want {
			t.Fatalf("runtime bundle %d = %q, want %q", i, runtimeBundles[i].id, want)
		}
	}

	mainSource, err := buildGeneratedMain(runtimeBundles, nil, "sample.nflow", true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(mainSource, "github.com/nexssp/flow/extensions/syntax") {
		t.Fatal("generated main imports compile-time syntax bundle")
	}
	if strings.Contains(mainSource, "github.com/nexssp/flow/extensions/include") {
		t.Fatal("generated main imports compile-time include directive bundle")
	}
	if strings.Contains(mainSource, "github.com/nexssp/flow/extensions/require") {
		t.Fatal("generated main imports compile-time require directive bundle")
	}
	if strings.Contains(mainSource, "github.com/nexssp/flow/extensions/projection") {
		t.Fatal("generated main imports the build-time projection parser bundle")
	}
	if strings.Contains(mainSource, "github.com/nexssp/flow/extensions/schema") {
		t.Fatal("generated main imports the compile-time schema bundle instead of static validation actions")
	}
	for _, compileTimePkg := range []string{"modifiers_core", "modifiers_meta", "modifiers_auth", "retry", "resilience", "constants", "scope", "match", "loop", "approval", "pool"} {
		if strings.Contains(mainSource, "github.com/nexssp/flow/extensions/"+compileTimePkg) {
			t.Fatalf("generated main imports the compile-time %s bundle", compileTimePkg)
		}
	}
	if !strings.Contains(mainSource, "github.com/nexssp/flow/extensions/progress") {
		t.Fatal("generated main omits the always-linked progress runtime bundle")
	}
	if !strings.Contains(mainSource, "github.com/nexssp/flow/extensions/console") {
		t.Fatal("generated main omits the selected console runtime bundle")
	}
	if strings.Contains(mainSource, "compiler.Bundle") || !strings.Contains(mainSource, "compiler.RuntimeBundle") {
		t.Fatal("generated main must use parser-free compiler.RuntimeBundle values")
	}
	if !strings.Contains(mainSource, "native0.PrecompiledBundle(nil)") {
		t.Fatal("generated main does not construct the runtime-only runtime bundle")
	}
	if !strings.Contains(mainSource, "native1.RuntimeBundle(nil)") {
		t.Fatal("generated main does not construct the Go-action runtime bundle")
	}
	if !strings.Contains(mainSource, "native2.RuntimeBundle(nil)") {
		t.Fatal("generated main does not construct the runtime-only progress bundle")
	}
	if !strings.Contains(mainSource, "native3.RuntimeBundle(nil)") {
		t.Fatal("generated main does not construct the selected console runtime bundle")
	}
	if !strings.Contains(mainSource, "github.com/nexssp/flow/extensions/goactions") {
		t.Fatal("generated main omits the Go-action runtime bundle")
	}
	for _, test := range []struct {
		index int
		pkg   string
	}{
		{index: 4, pkg: "github.com/nexssp/flow/extensions/fs"},
		{index: 5, pkg: "github.com/nexssp/flow/extensions/external"},
		{index: 6, pkg: "github.com/nexssp/flow/extensions/io"},
		{index: 7, pkg: "github.com/nexssp/flow/extensions/stream_ops"},
		{index: 8, pkg: "github.com/nexssp/flow/extensions/on_error"},
		{index: 9, pkg: "github.com/nexssp/flow/extensions/symbols"},
		{index: 10, pkg: "github.com/nexssp/flow/extensions/hook"},
		{index: 11, pkg: "github.com/nexssp/flow/extensions/bytes"},
		{index: 12, pkg: "github.com/nexssp/flow/extensions/config_yaml"},
		{index: 13, pkg: "github.com/nexssp/flow/extensions/decide"},
		{index: 14, pkg: "github.com/nexssp/flow/extensions/template"},
		{index: 15, pkg: "github.com/nexssp/flow/extensions/render"},
		{index: 16, pkg: "github.com/nexssp/flow/extensions/nodes_bench"},
		{index: 17, pkg: "github.com/nexssp/flow/extensions/nodes_dispatch"},
		{index: 18, pkg: "github.com/nexssp/flow/extensions/nodes_distribute"},
		{index: 19, pkg: "github.com/nexssp/flow/extensions/realtime"},
		{index: 20, pkg: "github.com/nexssp/flow/extensions/nodes_supervisor"},
		{index: 21, pkg: "github.com/nexssp/flow/extensions/data"},
	} {
		if !strings.Contains(mainSource, test.pkg) || !strings.Contains(mainSource, fmt.Sprintf("native%d.RuntimeBundle(nil)", test.index)) {
			t.Errorf("generated main omits runtime constructor/import for %q", test.pkg)
		}
	}
}

func TestPrecompiledRuntimeBundlesRejectRuntimeFlowParser(t *testing.T) {
	_, err := precompiledRuntimeBundles([]nativeBundleInfo{{id: "summary"}}, false)
	if err == nil || !strings.Contains(err.Error(), "parses Flow source at runtime") {
		t.Fatalf("precompiledRuntimeBundles(summary) error = %v, want explicit runtime-parser rejection", err)
	}
}

func TestPrecompiledRuntimeBundlesRejectAllBundles(t *testing.T) {
	_, err := precompiledRuntimeBundles(nil, true)
	if err == nil || !strings.Contains(err.Error(), "--all-bundles") {
		t.Fatalf("precompiledRuntimeBundles(all) error = %v, want explicit --all-bundles rejection", err)
	}
}

func TestPrecompiledRuntimeBundlesRejectsMissingRuntimeConstructor(t *testing.T) {
	for _, id := range []string{"nodes_log"} {
		t.Run(id, func(t *testing.T) {
			_, err := precompiledRuntimeBundles([]nativeBundleInfo{{id: id}}, false)
			if err == nil || !strings.Contains(err.Error(), "no parser-free runtime constructor") {
				t.Fatalf("precompiledRuntimeBundles(%s) error = %v, want explicit runtime-constructor rejection", id, err)
			}
		})
	}
}

func TestBuildArgsSelectRuntimeRegistrationsOnlyForPrecompiledBuilds(t *testing.T) {
	for _, test := range []struct {
		name            string
		precompiled     bool
		externalBundles bool
		wantTag         string
	}{
		{name: "source", precompiled: false},
		{name: "precompiled", precompiled: true, wantTag: "flow_precompiled"},
		{name: "precompiled external bundles", precompiled: true, externalBundles: true, wantTag: externalPrecompiledTag},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := buildArgs("flow", buildOptions{precompiled: test.precompiled, externalBundles: test.externalBundles}, "")
			hasTag := test.wantTag != "" && slices.Contains(args, "-tags="+test.wantTag)
			if hasTag != (test.wantTag != "") {
				t.Fatalf("build args = %#v, tag %q present = %t, want %t", args, test.wantTag, hasTag, test.wantTag != "")
			}
			if test.wantTag == externalPrecompiledTag && slices.Contains(args, "-tags=flow_precompiled") {
				t.Fatalf("external precompiled build args = %#v, must not set third-party-visible flow_precompiled", args)
			}
		})
	}
}

func TestBuildArgsMergeGOFLAGSBuildTags(t *testing.T) {
	t.Setenv("GOFLAGS", `"-tags=review_custom,other" -mod=mod`)
	args := buildArgs("flow", buildOptions{precompiled: true, externalBundles: true}, "")
	if !slices.Contains(args, "-tags=review_custom,other,"+externalPrecompiledTag) {
		t.Fatalf("external precompiled build args = %#v, want user GOFLAGS tags merged with %s", args, externalPrecompiledTag)
	}
	args = buildArgs("flow", buildOptions{precompiled: true}, "")
	if !slices.Contains(args, "-tags=review_custom,other,flow_precompiled") {
		t.Fatalf("native precompiled build args = %#v, want user GOFLAGS tags merged with flow_precompiled", args)
	}
	t.Setenv("GOFLAGS", `-ldflags=-Xmain.x=O'Brien -tags=review_custom`)
	args = buildArgs("flow", buildOptions{precompiled: true, externalBundles: true}, "")
	if !slices.Contains(args, "-tags=review_custom,"+externalPrecompiledTag) {
		t.Fatalf("apostrophe in unquoted GOFLAGS field broke tag extraction: %#v", args)
	}
}

func TestMinimalPrecompiledSourceDoesNotImportEachFanout(t *testing.T) {
	const source = "runtime.noop"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "minimal.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	generated := generatedProgramSource(program, strings.Repeat("b", 64))
	if strings.Contains(generated, "runner/generatedeach") {
		t.Fatalf("minimal generated program imports the each fan-out package:\n%s", generated)
	}
}

func TestPrecompiledRuntimeBundlesPreferExplicitRuntimeImport(t *testing.T) {
	const supervisor = "github.com/nexssp/flow/extensions/nodes_supervisor"
	const runtimeBundle = "github.com/nexssp/flow/extensions/runtime"
	bundles := []nativeBundleInfo{
		{id: "nodes_supervisor", pkg: supervisor},
		{id: "runtime", pkg: runtimeBundle},
	}
	imports := []bundleImport{{path: supervisor}}
	filtered := excludeImportedRuntimeBundles(bundles, imports)
	if len(filtered) != 1 || filtered[0].id != "runtime" {
		t.Fatalf("filtered bundles = %#v, want only runtime", filtered)
	}
	if got := excludeImportedRuntimeBundles(bundles, nil); len(got) != len(bundles) {
		t.Fatalf("no imports should retain all bundles, got %#v", got)
	}
}
