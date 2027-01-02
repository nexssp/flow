package builder

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexssp/flow/extensions/require"
)

func TestHarness_LoosePackage_AutoBundling(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration harness test in short mode")
	}

	tempDir := t.TempDir()
	t.Setenv(harnessCacheEnv, filepath.Join(tempDir, "cache"))

	if err := os.MkdirAll(filepath.Join(tempDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	localPkg := filepath.Join(tempDir, "mylocal")
	if err := os.MkdirAll(localPkg, 0o755); err != nil {
		t.Fatal(err)
	}

	libGo := `package mylocal

import (
	"context"
	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

const ID = "mylocal"

func init() {
	compiler.Register(ID, Bundle)
}

func Bundle(opts map[string]string) compiler.Bundle {
	act := action.New("mylocal.echo", func(_ context.Context, in map[string]any) (map[string]any, error) {
		return map[string]any{"val": "loose_ok"}, nil
	}).Build()
	return compiler.Bundle{
		ID: ID,
		Libraries: []action.Library{{Name: ID, Actions: []action.AnyAction{act}}},
	}
}
`
	if err := os.WriteFile(filepath.Join(localPkg, "library.go"), []byte(libGo), 0o600); err != nil {
		t.Fatal(err)
	}

	nflowContent := `@require ./mylocal
@assert: result.val == "loose_ok"
{} -> mylocal.echo
`
	nflowPath := filepath.Join(tempDir, "test.nflow")
	if err := os.WriteFile(nflowPath, []byte(nflowContent), 0o600); err != nil {
		t.Fatal(err)
	}

	code := runFlow([]string{nflowPath})
	if code != 0 {
		t.Fatalf("expected exit code 0, got %d", code)
	}
	if lintCode := runLint([]string{nflowPath}); lintCode != 0 {
		t.Fatalf("lint through external @require harness returned %d", lintCode)
	}
}

func TestHarness_Monorepo_RootGoMod(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration harness test in short mode")
	}

	tempDir := t.TempDir()
	t.Setenv(harnessCacheEnv, filepath.Join(tempDir, "cache"))

	if err := os.MkdirAll(filepath.Join(tempDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	rootMod := `module testmonorepo
go 1.23
`
	if err := os.WriteFile(filepath.Join(tempDir, "go.mod"), []byte(rootMod), 0o600); err != nil {
		t.Fatal(err)
	}

	subPkg := filepath.Join(tempDir, "sub", "worker")
	if err := os.MkdirAll(subPkg, 0o755); err != nil {
		t.Fatal(err)
	}

	libGo := `package worker

import (
	"context"
	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

const ID = "worker"

func init() {
	compiler.Register(ID, Bundle)
}

func Bundle(opts map[string]string) compiler.Bundle {
	act := action.New("worker.run", func(_ context.Context, in map[string]any) (map[string]any, error) {
		return map[string]any{"status": "monorepo_ok"}, nil
	}).Build()
	return compiler.Bundle{
		ID: ID,
		Libraries: []action.Library{{Name: ID, Actions: []action.AnyAction{act}}},
	}
}
`
	if err := os.WriteFile(filepath.Join(subPkg, "library.go"), []byte(libGo), 0o600); err != nil {
		t.Fatal(err)
	}

	nflowContent := `@require ./sub/worker
@assert: result.status == "monorepo_ok"
{} -> worker.run
`
	nflowPath := filepath.Join(tempDir, "test.nflow")
	if err := os.WriteFile(nflowPath, []byte(nflowContent), 0o600); err != nil {
		t.Fatal(err)
	}

	code := runFlow([]string{nflowPath})
	if code != 0 {
		t.Fatalf("expected exit code 0, got %d", code)
	}
}

func TestHarness_OptionsChangeReusesBinaryAndAppliesRuntimeOptions(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration harness test in short mode")
	}

	for _, mode := range []struct {
		name   string
		ensure func(context.Context, []require.Requirement, ...string) (string, error)
	}{
		{name: "full-cli", ensure: EnsureHarnessCLIContext},
		{name: "thin", ensure: EnsureThinHarnessContext},
	} {
		t.Run(mode.name, func(t *testing.T) {
			tempDir := t.TempDir()
			t.Setenv(harnessCacheEnv, filepath.Join(tempDir, "cache"))
			if err := os.WriteFile(filepath.Join(tempDir, "go.mod"), []byte("module example.invalid/option-cache\n\ngo 1.27.4\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(tempDir, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			localPkg := filepath.Join(tempDir, "optlocal")
			if err := os.MkdirAll(localPkg, 0o755); err != nil {
				t.Fatal(err)
			}
			libGo := `package optlocal

import (
	"context"
	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

const ID = "optlocal"

func init() {
	compiler.Register(ID, Bundle)
}

func Bundle(opts map[string]string) compiler.Bundle {
	val := opts["custom_option"]
	act := action.New("optlocal.get", func(_ context.Context, in map[string]any) (map[string]any, error) {
		return map[string]any{"opt": val}, nil
	}).Build()
	return compiler.Bundle{
		ID: ID,
		Libraries: []action.Library{{Name: ID, Actions: []action.AnyAction{act}}},
	}
}
`
			if err := os.WriteFile(filepath.Join(localPkg, "library.go"), []byte(libGo), 0o600); err != nil {
				t.Fatal(err)
			}
			nflowPath := filepath.Join(tempDir, "test.nflow")
			writeFlow := func(option string) {
				t.Helper()
				flow := fmt.Sprintf("@require ./optlocal { custom_option: %q }\n@assert: result.opt == %q\n{} -> optlocal.get\n", option, option)
				// #nosec G703 -- nflowPath is a fixed test filename under t.TempDir().
				if err := os.WriteFile(nflowPath, []byte(flow), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			run := func(bin string, requirements []require.Requirement, want string) {
				t.Helper()
				stdin, err := os.Open(os.DevNull)
				if err != nil {
					t.Fatal(err)
				}
				defer stdin.Close()
				var stdout, stderr bytes.Buffer
				code := RunHarnessWithRequirementsContext(t.Context(), bin, []string{"run", nflowPath, "--json"}, requirements, stdin, &stdout, &stderr)
				if code != 0 {
					t.Fatalf("%s runner returned %d; stdout=%q stderr=%q", mode.name, code, stdout.String(), stderr.String())
				}
				if !strings.Contains(stdout.String(), `"opt":"`+want+`"`) {
					t.Fatalf("%s runner output = %q; want option %q", mode.name, stdout.String(), want)
				}
			}

			writeFlow("version_A")
			requirementsA, err := SourceRequires(t.Context(), nflowPath)
			if err != nil {
				t.Fatal(err)
			}
			binA, err := mode.ensure(t.Context(), requirementsA, nflowPath)
			if err != nil {
				t.Fatalf("prepare A runner: %v", err)
			}
			malformedConfig := filepath.Join(tempDir, "malformed-runtime-options.json")
			if err := os.WriteFile(malformedConfig, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			assertLoaderFailure := func(optionsPath, want string) {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), binA, "run", nflowPath, "--json")
				for _, env := range os.Environ() {
					if !strings.HasPrefix(env, harnessOptionsFileEnv+"=") {
						cmd.Env = append(cmd.Env, env)
					}
				}
				if optionsPath != "" {
					cmd.Env = append(cmd.Env, harnessOptionsFileEnv+"="+optionsPath)
				}
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				if err := cmd.Run(); err == nil || !strings.Contains(stderr.String(), want) {
					t.Fatalf("runner with options path %q returned %v; stdout=%q stderr=%q; want error containing %q", optionsPath, err, stdout.String(), stderr.String(), want)
				}
			}
			assertLoaderFailure("", "missing runtime @require options file")
			assertLoaderFailure(malformedConfig, "decode runtime @require options")
			run(binA, requirementsA, "version_A")

			cacheHitTime := time.Unix(1, 0)
			if err := os.Chtimes(binA, cacheHitTime, cacheHitTime); err != nil {
				t.Fatalf("mark runner before cache-hit check: %v", err)
			}
			if err := os.MkdirAll(filepath.Join(tempDir, ".flow-state"), 0o700); err != nil {
				t.Fatal(err)
			}
			for name, contents := range map[string]string{
				".flow-state/run.json": "{\"status\":\"complete\"}\n",
				"out.txt":              "runtime output\n",
			} {
				if err := os.WriteFile(filepath.Join(tempDir, filepath.FromSlash(name)), []byte(contents), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			writeFlow("version_B")
			requirementsB, err := SourceRequires(t.Context(), nflowPath)
			if err != nil {
				t.Fatal(err)
			}
			binB, err := mode.ensure(t.Context(), requirementsB, nflowPath)
			if err != nil {
				t.Fatalf("prepare B runner: %v", err)
			}
			if binA != binB {
				t.Fatalf("option-only change selected a different runner: %q != %q", binA, binB)
			}
			binInfo, err := os.Stat(binB)
			if err != nil {
				t.Fatalf("stat reused runner: %v", err)
			}
			if !binInfo.ModTime().Equal(cacheHitTime) {
				t.Fatalf("option-only cache hit rewrote runner: modified at %s, want %s", binInfo.ModTime(), cacheHitTime)
			}
			run(binB, requirementsB, "version_B")
		})
	}
}

func TestHarness_NativeRequireOptionsReachRuntimeFactory(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration harness test in short mode")
	}
	for _, mode := range []struct {
		name   string
		ensure func(context.Context, []require.Requirement, ...string) (string, error)
	}{
		{name: "full-cli", ensure: EnsureHarnessCLIContext},
		{name: "thin", ensure: EnsureThinHarnessContext},
	} {
		t.Run(mode.name, func(t *testing.T) {
			workDir := t.TempDir()
			t.Setenv(harnessCacheEnv, filepath.Join(workDir, "cache"))
			if err := os.MkdirAll(filepath.Join(workDir, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			externalDir := filepath.Join(workDir, "cachetestfixture")
			if err := os.MkdirAll(externalDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(externalDir, "library.go"), []byte(testBundleSource("cachetestfixture")), 0o600); err != nil {
				t.Fatal(err)
			}
			flowPath := filepath.Join(workDir, "native-options.nflow")
			flow := `@require ./cachetestfixture
@require github.com/nexssp/flow/extensions/retry { default_max: "0" }
"ok" -> runtime.noop:retry
`
			if err := os.WriteFile(flowPath, []byte(flow), 0o600); err != nil {
				t.Fatal(err)
			}
			requirements, err := SourceRequires(t.Context(), flowPath)
			if err != nil {
				t.Fatal(err)
			}
			bin, err := mode.ensure(t.Context(), requirements, flowPath)
			if err != nil {
				t.Fatalf("prepare %s harness: %v", mode.name, err)
			}
			stdin, err := os.Open(os.DevNull)
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			var stdout, stderr bytes.Buffer
			code := RunHarnessWithRequirementsContext(t.Context(), bin, []string{"run", flowPath, "--json"}, requirements, stdin, &stdout, &stderr)
			if code == 0 || !strings.Contains(stderr.String(), "default_max must be positive") {
				t.Fatalf("%s runner did not apply native retry options: code=%d stdout=%q stderr=%q", mode.name, code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestHarness_SourceEdit_InvalidatesCache(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration harness test in short mode")
	}

	tempDir := t.TempDir()
	t.Setenv(harnessCacheEnv, filepath.Join(tempDir, "cache"))

	if err := os.MkdirAll(filepath.Join(tempDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	localPkg := filepath.Join(tempDir, "editlocal")
	if err := os.MkdirAll(localPkg, 0o755); err != nil {
		t.Fatal(err)
	}

	libPath := filepath.Join(localPkg, "library.go")
	libGoV1 := `package editlocal

import (
	"context"
	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

const ID = "editlocal"

func init() {
	compiler.Register(ID, Bundle)
}

func Bundle(opts map[string]string) compiler.Bundle {
	act := action.New("editlocal.run", func(_ context.Context, in map[string]any) (map[string]any, error) {
		return map[string]any{"version": "v1"}, nil
	}).Build()
	return compiler.Bundle{
		ID: ID,
		Libraries: []action.Library{{Name: ID, Actions: []action.AnyAction{act}}},
	}
}
`
	if err := os.WriteFile(libPath, []byte(libGoV1), 0o600); err != nil {
		t.Fatal(err)
	}

	nflowPath := filepath.Join(tempDir, "test.nflow")

	nflow1 := `@require ./editlocal
@assert: result.version == "v1"
{} -> editlocal.run
`
	if err := os.WriteFile(nflowPath, []byte(nflow1), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := runFlow([]string{nflowPath}); code != 0 {
		t.Fatalf("v1 run failed with code %d", code)
	}

	libGoV2 := `package editlocal

import (
	"context"
	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

const ID = "editlocal"

func init() {
	compiler.Register(ID, Bundle)
}

func Bundle(opts map[string]string) compiler.Bundle {
	act := action.New("editlocal.run", func(_ context.Context, in map[string]any) (map[string]any, error) {
		return map[string]any{"version": "v2_updated"}, nil
	}).Build()
	return compiler.Bundle{
		ID: ID,
		Libraries: []action.Library{{Name: ID, Actions: []action.AnyAction{act}}},
	}
}
`
	if err := os.WriteFile(libPath, []byte(libGoV2), 0o600); err != nil {
		t.Fatal(err)
	}

	nflow2 := `@require ./editlocal
@assert: result.version == "v2_updated"
{} -> editlocal.run
`
	if err := os.WriteFile(nflowPath, []byte(nflow2), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := runFlow([]string{nflowPath}); code != 0 {
		t.Fatalf("v2 run failed; source edit did not invalidate runner cache: %d", code)
	}
}

func TestHarness_BundleImportPath_Variants(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "RootModule_AppendsNexssflow",
			input:    "github.com/nexssp/transport",
			expected: "github.com/nexssp/transport/nexssflow",
		},
		{
			name:     "RootModule_AlreadySuffixed",
			input:    "github.com/nexssp/transport/nexssflow",
			expected: "github.com/nexssp/transport/nexssflow",
		},
		{
			name:     "RootModule_PrefixVariant",
			input:    "github.com/nexssp/transport/nexssflow_v2",
			expected: "github.com/nexssp/transport/nexssflow_v2",
		},
		{
			name:     "DeepSubpackage_AppendsNexssflow",
			input:    "github.com/nexssp/transport/thttp",
			expected: "github.com/nexssp/transport/thttp/nexssflow",
		},
		{
			name:     "DeepSubpackage_AlreadySuffixed",
			input:    "github.com/nexssp/transport/thttp/nexssflow",
			expected: "github.com/nexssp/transport/thttp/nexssflow",
		},
		{
			name:     "DeepSubpackage_PrefixVariant",
			input:    "github.com/nexssp/transport/thttp/nexssflow_dev",
			expected: "github.com/nexssp/transport/thttp/nexssflow_dev",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := require.Requirement{Import: tt.input}
			got := bundleImportPath(req)
			if got != tt.expected {
				t.Errorf("bundleImportPath(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestHarnessGoModIncludesDriverRequirements(t *testing.T) {
	root := mustSelfModuleRoot(t)

	requirements, err := readModuleRequirements(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}

	var kernelVersion string
	for _, req := range requirements {
		if req.path == "github.com/nexssp/kernel" {
			kernelVersion = req.version
			break
		}
	}
	if kernelVersion == "" {
		t.Fatal("driver go.mod does not require github.com/nexssp/kernel")
	}

	mod := harnessGoMod(root, "", "", nil)
	expected := "\tgithub.com/nexssp/kernel " + kernelVersion + "\n"
	if !strings.Contains(mod, expected) {
		t.Fatalf("generated harness go.mod omitted the driver's kernel requirement %s:\n%s", kernelVersion, mod)
	}
}

func TestHarnessGoModUsesBuildToolchainWithoutDriverSource(t *testing.T) {
	mod := harnessGoMod("", "", "", nil)
	want := defaultHarnessGoDirective()
	if !strings.Contains(mod, "\n"+want+"\n") {
		t.Fatalf("generated harness go.mod omitted build toolchain minimum %q:\n%s", want, mod)
	}
}

func TestResolveDriverVersionDoesNotInventDevelopmentRelease(t *testing.T) {
	for _, tc := range []struct {
		name          string
		linkerVersion string
		buildVersion  string
		want          string
	}{
		{name: "linker version", linkerVersion: "v1.2.3", buildVersion: "v9.9.9", want: "v1.2.3"},
		{name: "module version", linkerVersion: "dev", buildVersion: "v1.2.3", want: "v1.2.3"},
		{name: "development metadata", linkerVersion: "dev", buildVersion: "(devel)"},
		{name: "missing metadata"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveDriverVersion(tc.linkerVersion, tc.buildVersion); got != tc.want {
				t.Fatalf("resolveDriverVersion() = %q, want %q", got, tc.want)
			}
		})
	}
	if err := validateDriverInfo("", ""); err == nil || !strings.Contains(err.Error(), "version is unavailable") {
		t.Fatalf("validateDriverInfo() error = %v, want clear missing-version error", err)
	}
	if err := validateDriverInfo(t.TempDir(), ""); err != nil {
		t.Fatalf("local source checkout should not require a release version: %v", err)
	}
}

func TestResolveDriverInfoWithSourceUsesOnlyFlowModules(t *testing.T) {
	flowRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(flowRoot, "go.mod"), []byte("module "+flowRootModulePath+"\ngo 1.27.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if root, version := resolveDriverInfoWithSource("", "", flowRoot); root != flowRoot || version != "" {
		t.Fatalf("Flow source resolution = (%q, %q), want (%q, empty)", root, version, flowRoot)
	}

	otherRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(otherRoot, "go.mod"), []byte("module example.invalid/app\ngo 1.27.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if root, version := resolveDriverInfoWithSource("", "", otherRoot); root != "" || version != "" {
		t.Fatalf("unrelated source resolution = (%q, %q), want both empty", root, version)
	}
}

func TestHarnessGoModDoesNotInventFlowVersionWithoutSource(t *testing.T) {
	mod := harnessGoMod("", "", "", nil)
	if strings.Contains(mod, "\t"+flowRootModulePath+" v0.0.0\n") {
		t.Fatalf("generated harness go.mod invented a Flow v0.0.0 requirement:\n%s", mod)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module github.com/nexssp/flow\ngo 1.27.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mod = harnessGoMod(root, "", "", nil)
	if !strings.Contains(mod, "\t"+flowRootModulePath+" v0.0.0\n") || !strings.Contains(mod, "replace "+flowRootModulePath+" => "+root) {
		t.Fatalf("local source replacement should retain its v0.0.0 placeholder:\n%s", mod)
	}
}

func TestGoDirectiveForToolchainTracksVersionChanges(t *testing.T) {
	tests := []struct {
		name      string
		toolchain string
		want      string
	}{
		{name: "release", toolchain: "go9.8.7", want: "go 9.8.7"},
		{name: "newer release", toolchain: "go10.11.12", want: "go 10.11.12"},
		{name: "development toolchain", toolchain: "devel go11.12.13-abc123", want: "go 11.12.13"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := goDirectiveForToolchain(tt.toolchain); got != tt.want {
				t.Fatalf("goDirectiveForToolchain(%q) = %q, want %q", tt.toolchain, got, tt.want)
			}
		})
	}
}

func TestHarness_RemoteModulePathIdentity(t *testing.T) {
	cases := []struct {
		name string
		req  require.Requirement
		want string
	}{
		{
			name: "versioned nested module uses full path",
			req:  require.Requirement{Import: "github.com/nexssp/cost/nexssflow", Version: "v1.2.3"},
			want: "github.com/nexssp/cost/nexssflow",
		},
		{
			name: "bare repository keeps named module path",
			req:  require.Requirement{Import: "github.com/example/my-repo", Version: "v1.2.3"},
			want: "github.com/example/my-repo",
		},
		{
			name: "unversioned same-module package keeps root inference",
			req:  require.Requirement{Import: "github.com/example/my-repo/internal/worker"},
			want: "github.com/example/my-repo",
		},
		{
			name: "local package uses parsed module path",
			req:  require.Requirement{Import: "example.invalid/local/mod/nested", ModulePath: "example.invalid/local/mod", LocalPath: "/tmp/local"},
			want: "example.invalid/local/mod",
		},
		{
			name: "versioned Flow extension package uses root module",
			req:  require.Requirement{Import: "github.com/nexssp/flow/extensions/macros", Version: "v1.2.3"},
			want: "github.com/nexssp/flow",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := modulePathForRequirement(tc.req); got != tc.want {
				t.Fatalf("modulePathForRequirement(%+v) = %q, want %q", tc.req, got, tc.want)
			}
		})
	}

	versionedNested := require.Requirement{Import: "github.com/nexssp/cost/nexssflow", Version: "v1.2.3"}
	mod := harnessGoMod("", "v0.14.0", "", []require.Requirement{versionedNested})
	if !strings.Contains(mod, "\tgithub.com/nexssp/cost/nexssflow v1.2.3\n") {
		t.Fatalf("generated go.mod omitted the exact nested module requirement:\n%s", mod)
	}
	if strings.Contains(mod, "\tgithub.com/nexssp/cost v1.2.3\n") {
		t.Fatalf("generated go.mod truncated the nested module path:\n%s", mod)
	}

	unversionedSameModule := require.Requirement{Import: "github.com/nexssp/flow/extensions/macros"}
	mod = harnessGoMod("", "v0.14.0", "", []require.Requirement{unversionedSameModule})
	if strings.Contains(mod, "\tgithub.com/nexssp/flow/extensions/macros ") {
		t.Fatalf("unversioned Flow subpackage was treated as an independent module:\n%s", mod)
	}
	versionedFlowPackage := require.Requirement{
		Import:  "github.com/nexssp/flow/extensions/macros",
		Version: "v1.2.3",
	}
	mod = harnessGoMod("", "v0.14.0", "", []require.Requirement{versionedFlowPackage})
	if strings.Contains(mod, "\tgithub.com/nexssp/flow/extensions ") {
		t.Fatalf("Flow extension was treated as a nested release module:\n%s", mod)
	}
	if got := bundleImportPath(require.Requirement{Import: "github.com/example/my-repo", Version: "v1.2.3"}); got != "github.com/example/my-repo/nexssflow" {
		t.Fatalf("bare repository bundle import = %q; want /nexssflow convention", got)
	}
}

func TestLocalFileProxyURL(t *testing.T) {
	tests := []struct {
		name string
		path string
		want string
	}{
		{
			name: "Windows drive-letter path",
			path: `C:\Temp\Go Proxy`,
			want: "file:///C:/Temp/Go%20Proxy",
		},
		{
			name: "Unix absolute path",
			path: "/tmp/Go Proxy",
			want: "file:///tmp/Go%20Proxy",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := localFileProxyURL(tc.path); got != tc.want {
				t.Fatalf("localFileProxyURL(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

func localFileProxyURL(path string) string {
	path = strings.ReplaceAll(path, `\`, "/")
	if len(path) >= 3 && ((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z')) && path[1] == ':' && path[2] == '/' {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func TestHarness_BareTargetUsesNestedRemoteModuleForRunAndBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping local-proxy run/build integration test in short mode")
	}

	workDir := t.TempDir()
	proxyDir := filepath.Join(workDir, "proxy")
	basePath := testProxyModulePath(workDir, "nested/parent")
	modulePath := basePath + "/nexssflow"
	const rootVersion = "v0.9.0"
	const adapterVersion = "v1.2.4"
	writeGoModuleProxy(t, proxyDir, basePath, rootVersion, map[string]string{"README.md": "the root release does not contain the adapter package"})
	writeGoModuleProxy(t, proxyDir, modulePath, adapterVersion, map[string]string{
		"library.go": testBundleSource("parent"),
	})

	proxyURL := localFileProxyURL(proxyDir)
	t.Setenv("GOPROXY", proxyURL+",off")
	t.Setenv("GOSUMDB", "off")
	t.Setenv(harnessCacheEnv, filepath.Join(workDir, "cache"))

	flowPath := filepath.Join(workDir, "nested.nflow")
	flow := "@require " + basePath + " " + adapterVersion + ` as named { prefix: "proxy" }
@assert: result.value == "proxy:ok"
{} -> named.echo
`
	if err := os.WriteFile(flowPath, []byte(flow), 0o600); err != nil {
		t.Fatal(err)
	}

	if code := runFlow([]string{flowPath}); code != 0 {
		t.Fatalf("nflow run with nested module from local proxy returned %d", code)
	}

	binaryPath := filepath.Join(workDir, "nested-flow"+exeSuffix())
	if code := runBuild([]string{flowPath, "--embedded", "-o", binaryPath}); code != 0 {
		t.Fatalf("nflow build with nested module from local proxy returned %d", code)
	}
	cmd := exec.CommandContext(t.Context(), binaryPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("built flow failed: %v\noutput:\n%s", err, output)
	}
	if !strings.Contains(string(output), `"value":"proxy:ok"`) {
		t.Fatalf("built flow did not preserve aliased option-configured bundle output:\n%s", output)
	}
}

func TestHarness_BareTargetUsesRootModuleNexssflowPackage(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping local-proxy package resolver test in short mode")
	}
	workDir := t.TempDir()
	proxyDir := filepath.Join(workDir, "proxy")
	modulePath := testProxyModulePath(workDir, "rootpackage/repo")
	const version = "v1.4.2"
	writeGoModuleProxy(t, proxyDir, modulePath, version, map[string]string{
		"nexssflow/library.go": testBundleSource("repo"),
	})
	proxyURL := localFileProxyURL(proxyDir)
	t.Setenv("GOPROXY", proxyURL+",off")
	t.Setenv("GOSUMDB", "off")

	req := require.Requirement{Import: modulePath, Version: version}
	resolved, err := resolveRequirementPackages([]require.Requirement{req}, mustSelfModuleRoot(t))
	if err != nil {
		t.Fatalf("resolve bare root-module package: %v", err)
	}
	got := resolved[0]
	if got.PackagePath != modulePath+"/nexssflow" || got.ModulePath != modulePath || got.ResolvedVersion != version {
		t.Fatalf("bare root target resolved as %+v; want package %s provided by %s@%s", got, modulePath+"/nexssflow", modulePath, version)
	}
}

func TestHarness_ExplicitVariantUsesGoPackageProviderForRunAndBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping local-proxy run/build integration test in short mode")
	}
	workDir := t.TempDir()
	proxyDir := filepath.Join(workDir, "proxy")
	basePath := testProxyModulePath(workDir, "variant/repo")
	packagePath := basePath + "/nexssflow_v2"
	const version = "v1.3.1"
	writeGoModuleProxy(t, proxyDir, basePath, version, map[string]string{
		"nexssflow_v2/library.go": testBundleSource("variant-repo"),
	})
	proxyURL := localFileProxyURL(proxyDir)
	t.Setenv("GOPROXY", proxyURL+",off")
	t.Setenv("GOSUMDB", "off")
	t.Setenv(harnessCacheEnv, filepath.Join(workDir, "cache"))

	flowPath := filepath.Join(workDir, "variant.nflow")
	flow := "@require " + packagePath + " " + version + ` as chosen { prefix: "variant" }
@assert: result.value == "variant:ok"
{} -> chosen.echo
`
	if err := os.WriteFile(flowPath, []byte(flow), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := runFlow([]string{flowPath}); code != 0 {
		t.Fatalf("nflow run with explicit variant package returned %d", code)
	}

	binaryPath := filepath.Join(workDir, "variant-flow"+exeSuffix())
	if code := runBuild([]string{flowPath, "--embedded", "-o", binaryPath}); code != 0 {
		t.Fatalf("nflow build with explicit variant package returned %d", code)
	}
	cmd := exec.CommandContext(t.Context(), binaryPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("built variant flow failed: %v\noutput:\n%s", err, output)
	}
	if !strings.Contains(string(output), `"value":"variant:ok"`) {
		t.Fatalf("built variant flow returned unexpected output:\n%s", output)
	}
}

func TestHarness_LocalRootAndNestedAdapterDiscovery(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping local adapter discovery integration tests in short mode")
	}
	cases := []struct {
		name         string
		rootModule   bool
		nestedModule bool
	}{
		{name: "root-module package", rootModule: true},
		{name: "independent nested module", rootModule: true, nestedModule: true},
		{name: "standalone nested module", nestedModule: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			workDir := t.TempDir()
			t.Setenv(harnessCacheEnv, filepath.Join(workDir, "cache"))
			const rootPath = "example.invalid/local/repo"
			if tc.rootModule {
				if err := os.WriteFile(filepath.Join(workDir, "go.mod"), []byte("module "+rootPath+"\n\ngo 1.23\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			adapterDir := filepath.Join(workDir, "nexssflow")
			if err := os.MkdirAll(adapterDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.nestedModule {
				if err := os.WriteFile(filepath.Join(adapterDir, "go.mod"), []byte("module "+rootPath+"/nexssflow\n\ngo 1.23\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(adapterDir, "library.go"), []byte(testBundleSource("local-repo")), 0o600); err != nil {
				t.Fatal(err)
			}
			flowPath := filepath.Join(workDir, "local.nflow")
			flow := `@require ./ as local { prefix: "local" }
@assert: result.value == "local:ok"
{} -> local.echo
`
			if err := os.WriteFile(flowPath, []byte(flow), 0o600); err != nil {
				t.Fatal(err)
			}
			if code := runFlow([]string{flowPath}); code != 0 {
				t.Fatalf("nflow run with %s returned %d", tc.name, code)
			}
		})
	}
}

func mustSelfModuleRoot(t *testing.T) string {
	t.Helper()
	root, err := selfModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func testBundleSource(bundleID string) string {
	return fmt.Sprintf(`package nexssflow

import (
	"context"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

const ID = %q

func init() { compiler.Register(ID, Bundle) }

func Bundle(opts map[string]string) compiler.Bundle {
	prefix := opts["prefix"]
	act := action.New(ID+".echo", func(_ context.Context, _ any) (map[string]any, error) {
		return map[string]any{"value": prefix + ":ok"}, nil
	}).Build()
	return compiler.Bundle{ID: ID, Libraries: []action.Library{{Name: ID, Actions: []action.AnyAction{act}}}}
}
`, bundleID)
}

func testProxyModulePath(workDir, suffix string) string {
	// The proxy is per-test, but GOMODCACHE is shared; avoid stale fixture archives.
	hash := sha256.Sum256([]byte(filepath.Clean(workDir)))
	return fmt.Sprintf("example.invalid/%x/%s", hash[:], suffix)
}

func writeGoModuleProxy(t *testing.T, proxyDir, modulePath, version string, files map[string]string) {
	t.Helper()
	versionDir := filepath.Join(proxyDir, filepath.FromSlash(modulePath), "@v")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	info := `{"Version":"` + version + `","Time":"2026-10-04T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(versionDir, version+".info"), []byte(info), 0o600); err != nil {
		t.Fatal(err)
	}
	moduleFile := "module " + modulePath + "\n\ngo 1.23\n"
	if err := os.WriteFile(filepath.Join(versionDir, version+".mod"), []byte(moduleFile), 0o600); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(versionDir, version+".zip")
	archive, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	zipWriter := zip.NewWriter(archive)
	for name, contents := range files {
		entry, err := zipWriter.Create(modulePath + "@" + version + "/" + filepath.ToSlash(name))
		if err != nil {
			_ = zipWriter.Close()
			_ = archive.Close()
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(contents)); err != nil {
			_ = zipWriter.Close()
			_ = archive.Close()
			t.Fatal(err)
		}
	}
	if err := zipWriter.Close(); err != nil {
		_ = archive.Close()
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestHarnessKey_DistinguishesResolvedPackageAndVersion(t *testing.T) {
	base := require.Requirement{
		Import:          "example.invalid/cache/repo",
		Version:         "v1.2.3",
		PackagePath:     "example.invalid/cache/repo/nexssflow",
		ModulePath:      "example.invalid/cache/repo",
		ResolvedVersion: "v1.2.3",
	}
	baseKey := harnessKey([]require.Requirement{base}, "")

	variant := base
	variant.PackagePath = "example.invalid/cache/repo/nexssflow_v2"
	if got := harnessKey([]require.Requirement{variant}, ""); got == baseKey {
		t.Fatal("different resolved package variants shared a harness cache key")
	}

	version := base
	version.Version = "v1.2.4"
	version.ResolvedVersion = "v1.2.4"
	if got := harnessKey([]require.Requirement{version}, ""); got == baseKey {
		t.Fatal("different resolved versions shared a harness cache key")
	}

	provider := base
	provider.ModulePath = "example.invalid/cache/repo/nexssflow"
	if got := harnessKey([]require.Requirement{provider}, ""); got == baseKey {
		t.Fatal("different Go module providers shared a harness cache key")
	}
}

func TestHarnessKey_DistinguishesDriverVersions(t *testing.T) {
	t.Parallel()
	reqs := []require.Requirement{{
		Import:          "example.invalid/cache/repo",
		Version:         "v1.2.3",
		PackagePath:     "example.invalid/cache/repo/nexssflow",
		ModulePath:      "example.invalid/cache/repo",
		ResolvedVersion: "v1.2.3",
	}}
	v050 := harnessKeyForDriver(reqs, "", "", "v0.50.0")
	v051 := harnessKeyForDriver(reqs, "", "", "v0.51.0")
	if v050 == v051 {
		t.Fatal("different installed Flow driver versions shared a harness cache key")
	}
}

func TestGoBuildConfigFingerprintTracksTargetPlatform(t *testing.T) {
	t.Setenv("GOOS", "linux")
	before, err := goBuildConfigFingerprint(t.Context())
	if err != nil {
		t.Fatalf("fingerprint Linux build settings: %v", err)
	}
	t.Setenv("GOOS", "windows")
	after, err := goBuildConfigFingerprint(t.Context())
	if err != nil {
		t.Fatalf("fingerprint Windows build settings: %v", err)
	}
	if before == after {
		t.Fatal("different target operating systems shared a Go build-config fingerprint")
	}
}

func TestGoBuildConfigFingerprintAllowsOmittedOptionalFields(t *testing.T) {
	missing := fingerprintGoBuildConfig(map[string]string{"GOOS": "linux"})
	explicitEmpty := make(map[string]string, len(harnessGoBuildConfigFields))
	explicitEmpty["GOOS"] = "linux"
	for _, name := range harnessGoBuildConfigFields {
		if _, ok := explicitEmpty[name]; !ok {
			explicitEmpty[name] = ""
		}
	}
	if missing != fingerprintGoBuildConfig(explicitEmpty) {
		t.Fatal("an omitted optional Go environment field changed the build-config fingerprint")
	}
}

func TestRuntimeRequirementsRejectConflictingOptionsForOneBundle(t *testing.T) {
	_, err := runtimeRequirements([]require.Requirement{
		{Import: "example.invalid/retry/nexssflow", Options: map[string]string{"default_max": "2"}},
		{Import: "example.invalid/other/retry", Options: map[string]string{"default_max": "5"}},
	})
	if err == nil || !strings.Contains(err.Error(), "conflicting @require declarations") {
		t.Fatalf("conflicting runtime requirements error = %v; want clear conflict error", err)
	}
}

func TestHarnessKey_DistinguishesLocalDriverSource(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module github.com/nexssp/flow\n\ngo 1.23\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	driverSource := filepath.Join(root, "driver.go")
	if err := os.WriteFile(driverSource, []byte("package flow\n\nvar DriverVersion = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := harnessKeyForDriver(nil, "", root, "")
	if err := os.WriteFile(driverSource, []byte("package flow\n\nvar DriverVersion = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if after := harnessKeyForDriver(nil, "", root, ""); after == before {
		t.Fatal("changed local Flow driver source reused the same harness cache key")
	}
}

func TestHarnessKey_DistinguishesNativeBundleSets(t *testing.T) {
	requirement := require.Requirement{
		Import:          "example.invalid/local/bundle",
		PackagePath:     "example.invalid/local/bundle",
		ModulePath:      "example.invalid/local",
		ResolvedVersion: "v0.0.0",
	}
	base := []require.Requirement{requirement}
	schema := nativeBundleInfo{id: "schema", pkg: "github.com/nexssp/flow/extensions/schema"}
	include := nativeBundleInfo{id: "include", pkg: "github.com/nexssp/flow/extensions/include"}

	baseKey := harnessKey(base, "")
	withSchema := harnessKey(base, "", schema)
	withInclude := harnessKey(base, "", include)
	if baseKey == withSchema || baseKey == withInclude || withSchema == withInclude {
		t.Fatal("different native extension sets shared a harness cache key")
	}
	if got := harnessKey(base, "", include, schema); got != harnessKey(base, "", schema, include) {
		t.Fatal("native extension ordering changed the harness cache key")
	}
}

func TestHarness_LocalExplicitVariantPathIsPreserved(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping explicit local variant integration test in short mode")
	}
	workDir := t.TempDir()
	t.Setenv(harnessCacheEnv, filepath.Join(workDir, "cache"))
	const modulePath = "example.invalid/localvariant/repo"
	if err := os.WriteFile(filepath.Join(workDir, "go.mod"), []byte("module "+modulePath+"\n\ngo 1.23\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	variantDir := filepath.Join(workDir, "nexssflow_v2")
	if err := os.MkdirAll(variantDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(variantDir, "library.go"), []byte(testBundleSource("local-variant")), 0o600); err != nil {
		t.Fatal(err)
	}
	flowPath := filepath.Join(workDir, "variant.nflow")
	flow := `@require ./nexssflow_v2 as selected { prefix: "explicit" }
@assert: result.value == "explicit:ok"
{} -> selected.echo
`
	if err := os.WriteFile(flowPath, []byte(flow), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := runFlow([]string{flowPath}); code != 0 {
		t.Fatalf("nflow run with explicit local variant path returned %d", code)
	}
}

func TestHarness_UnversionedRemoteRequiresExplicitVersion(t *testing.T) {
	flowRoot := mustSelfModuleRoot(t)
	remote := require.Requirement{Import: "example.invalid/unpinned/repo"}
	if _, err := resolveRequirementPackages([]require.Requirement{remote}, flowRoot); err == nil || !strings.Contains(err.Error(), "need an explicit version") {
		t.Fatalf("unversioned remote target error = %v; want explicit-version diagnostic", err)
	}

	flowModule, err := require.ReadModuleLine(filepath.Join(flowRoot, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	sameModule := require.Requirement{Import: flowModule + "/extensions/requiretestfixture"}
	resolved, err := resolveRequirementPackages([]require.Requirement{sameModule}, flowRoot)
	if err != nil {
		t.Fatalf("unversioned same-module subpackage was rejected: %v", err)
	}
	wantPackagePath := sameModule.Import + "/nexssflow"
	if resolved[0].PackagePath != wantPackagePath || resolved[0].ModulePath != flowModule {
		t.Fatalf("unversioned same-module package resolved as %+v (want PackagePath=%s ModulePath=%s)",
			resolved[0], wantPackagePath, flowModule)
	}
}

func TestHarness_UnversionedCurrentModulePackage(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping current-module subpackage integration test in short mode")
	}
	workDir := t.TempDir()
	t.Setenv(harnessCacheEnv, filepath.Join(workDir, "cache"))
	const modulePath = "example.invalid/current/repo"
	if err := os.WriteFile(filepath.Join(workDir, "go.mod"), []byte("module "+modulePath+"\n\ngo 1.23\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	adapterDir := filepath.Join(workDir, "nexssflow")
	if err := os.MkdirAll(adapterDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(adapterDir, "library.go"), []byte(testBundleSource("current-repo")), 0o600); err != nil {
		t.Fatal(err)
	}
	flowPath := filepath.Join(workDir, "current.nflow")
	flow := "@require " + modulePath + ` as current { prefix: "module" }
@assert: result.value == "module:ok"
{} -> current.echo
`
	if err := os.WriteFile(flowPath, []byte(flow), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := runFlow([]string{flowPath}); code != 0 {
		t.Fatalf("nflow run with an unversioned current-module package returned %d", code)
	}
}
