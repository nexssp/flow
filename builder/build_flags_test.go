package builder

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseBuildArgsOutputValidation(t *testing.T) {
	for _, args := range [][]string{
		{"-o"},
		{"--output"},
		{"-o", "--debug", "flow.nflow"},
		{"--output", "-d", "flow.nflow"},
		{"-o="},
		{"--output="},
	} {
		t.Run(args[0], func(t *testing.T) {
			if _, code := parseBuildArgs(args); code == 0 {
				t.Fatalf("parseBuildArgs(%q) accepted an empty or missing output path", args)
			}
		})
	}

	for _, args := range [][]string{
		{"flow.nflow", "-o", "out"},
		{"-o", "out", "flow.nflow"},
		{"flow.nflow", "--output=out"},
	} {
		t.Run(args[0]+"/valid", func(t *testing.T) {
			opts, code := parseBuildArgs(args)
			if code != 0 || opts.output != "out" || len(opts.positional) != 1 || opts.positional[0] != "flow.nflow" {
				t.Fatalf("parseBuildArgs(%q) = %#v, %d; want output out and flow.nflow positional", args, opts, code)
			}
		})
	}
}

func TestRunBuildHelpExitsSuccessfully(t *testing.T) {
	if code := RunBuild(t.Context(), []string{"--help"}, nil); code != 0 {
		t.Fatalf("RunBuild --help exit code = %d, want 0", code)
	}
}

func TestParseBuildArgsPrecompiledFlag(t *testing.T) {
	opts, code := parseBuildArgs([]string{"workflow.nflow", "--precompiled"})
	if code != 0 || !opts.precompiled || len(opts.positional) != 1 || opts.positional[0] != "workflow.nflow" {
		t.Fatalf("parseBuildArgs did not preserve --precompiled: opts=%#v, code=%d", opts, code)
	}
}

func TestParseBuildArgsDefaultsToPrecompiledAndSupportsEmbedded(t *testing.T) {
	defaults, code := parseBuildArgs([]string{"workflow.nflow"})
	if code != 0 || !defaults.precompiled {
		t.Fatalf("parseBuildArgs default = %#v, code=%d; want precompiled true", defaults, code)
	}
	embedded, code := parseBuildArgs([]string{"workflow.nflow", "--embedded"})
	if code != 0 || embedded.precompiled {
		t.Fatalf("parseBuildArgs --embedded = %#v, code=%d; want precompiled false", embedded, code)
	}
	if _, code := parseBuildArgs([]string{"workflow.nflow", "--embedded", "--precompiled"}); code == 0 {
		t.Fatal("parseBuildArgs accepted --embedded together with --precompiled")
	}
}

func TestBuildArgsPreserveMetadataForDebugAndRelease(t *testing.T) {
	for _, test := range []struct {
		name string
		opts buildOptions
	}{
		{name: "debug", opts: buildOptions{debug: true}},
		{name: "release", opts: buildOptions{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ldflags := linkerFlags(test.opts, "v1.0.0", "abc123", "2026-11-25T00:00:00Z")
			args := buildArgs("nflow", test.opts, ldflags)
			joined := strings.Join(args, " ")
			if !strings.Contains(joined, "-ldflags="+ldflags) {
				t.Fatalf("%s build args omitted metadata linker flags: %v", test.name, args)
			}
			wantBuildVCS := !test.opts.debug
			if gotBuildVCS := strings.Contains(joined, "-buildvcs=false"); gotBuildVCS != wantBuildVCS {
				t.Fatalf("%s build args include -buildvcs=false = %t, want %t: %v", test.name, gotBuildVCS, wantBuildVCS, args)
			}
			wantStripped := !test.opts.debug
			if gotStripped := strings.Contains(ldflags, "-s -w"); gotStripped != wantStripped {
				t.Fatalf("%s linker flags contain symbol stripping = %t, want %t: %q", test.name, gotStripped, wantStripped, ldflags)
			}
			if !strings.Contains(joined, "-trimpath") {
				t.Fatalf("%s build args omitted -trimpath: %v", test.name, args)
			}
			if !test.opts.debug && !strings.Contains(ldflags, "-s -w") {
				t.Fatalf("release linker flags omitted -s -w: %q", ldflags)
			}
		})
	}
}

func TestBuildHelpDescribesStandaloneContentsAndVariableSize(t *testing.T) {
	for _, want := range []string{
		"Precompiled generation is the default",
		"Use --embedded to opt out",
		"includes Flow's compiler and runner",
		"compiles the workflow at",
		"Binary size varies with the workflow, bundles, target platform, and",
		"Link all native bundles, not only those selected for",
		"source-free generated",
		`-ldflags="-s -w"`,
	} {
		if !strings.Contains(buildHelpText, want) {
			t.Errorf("build help is missing %q", want)
		}
	}
	for _, misleading := range []string{"~2MB", "zero compiler/CLI runtime baggage", "~18MB"} {
		if strings.Contains(buildHelpText, misleading) {
			t.Errorf("build help still contains misleading claim %q", misleading)
		}
	}
}

func TestBuildModeDescriptionReflectsAllBundles(t *testing.T) {
	for _, test := range []struct {
		name string
		opts buildOptions
		want string
	}{
		{name: "default", want: "  (release, tree-shaken, symbols stripped)"},
		{name: "all bundles", opts: buildOptions{allBundles: true}, want: "  (all native bundles linked)"},
		{name: "all bundles with debug", opts: buildOptions{allBundles: true, debug: true}, want: "  (all native bundles linked)"},
		{name: "all bundles without trimpath", opts: buildOptions{allBundles: true, noTrimpath: true}, want: "  (all native bundles linked)"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := buildModeDescription(test.opts); got != test.want {
				t.Fatalf("buildModeDescription(%+v) = %q, want %q", test.opts, got, test.want)
			}
		})
	}
}

func TestResolveBuildOutputPathRejectsInputOverwrite(t *testing.T) {
	root := t.TempDir()
	flow := filepath.Join(root, "workflow.nflow")
	if err := os.WriteFile(flow, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveBuildOutputPath(flow, flow); err == nil {
		t.Fatal("resolveBuildOutputPath allowed the output to overwrite the workflow")
	}
}

func TestResolveBuildOutputPathRejectsSymlinkToInput(t *testing.T) {
	root := t.TempDir()
	flow := filepath.Join(root, "workflow.nflow")
	if err := os.WriteFile(flow, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(root, "output")
	if err := os.Symlink(flow, output); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := resolveBuildOutputPath(flow, output); err == nil {
		t.Fatal("resolveBuildOutputPath allowed a symlink to overwrite the workflow")
	}
}
