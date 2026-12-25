package builder

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"

	"github.com/nexssp/flow/extensions/require"
)

const siblingWorkspaceModule = "example.invalid/sibling"

func TestHarnessResolvesUnversionedGoWorkSiblingModuleOffline(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping offline workspace harness integration test in short mode")
	}
	setOfflineWorkspaceGoEnv(t)
	flowPath, siblingRoot, workPath := writeSiblingGoWorkFixture(t)
	appRoot := filepath.Dir(flowPath)

	requirements, err := SourceRequires(t.Context(), flowPath)
	if err != nil {
		t.Fatalf("read workflow requirements: %v", err)
	}
	resolved, err := resolveRequirementPackagesWithContext(t.Context(), requirements, mustSelfModuleRoot(t), "", workPath, appRoot)
	if err != nil {
		t.Fatalf("resolve unversioned workspace requirement: %v", err)
	}
	if len(resolved) != 1 || resolved[0].ModulePath != siblingWorkspaceModule || resolved[0].ModuleRoot != siblingRoot {
		t.Fatalf("resolved workspace requirement = %+v, want module %q rooted at %q", resolved, siblingWorkspaceModule, siblingRoot)
	}
	assertGeneratedWorkspaceReplacement(t, harnessGoMod(mustSelfModuleRoot(t), "", workPath, resolved, appRoot), siblingRoot)

	t.Setenv(harnessCacheEnv, filepath.Join(t.TempDir(), "cache"))
	bin, err := EnsureHarnessContext(t.Context(), requirements, flowPath)
	if err != nil {
		t.Fatalf("build external-module harness: %v", err)
	}
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open harness stdin: %v", err)
	}
	defer stdin.Close()
	var stdout, stderr bytes.Buffer
	code := RunHarnessWithRequirementsContext(t.Context(), bin, []string{"run", flowPath, "--json"}, requirements, stdin, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run workflow through workspace harness returned %d; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), `"value":"sibling_ok"`) {
		t.Fatalf("workspace harness output omitted sibling bundle result:\n%s", stdout.String())
	}
}

func TestStandaloneBuildResolvesUnversionedGoWorkSiblingModuleOffline(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping offline workspace standalone-build integration test in short mode")
	}
	setOfflineWorkspaceGoEnv(t)
	flowPath, siblingRoot, _ := writeSiblingGoWorkFixture(t)
	requirements, err := SourceRequires(t.Context(), flowPath)
	if err != nil {
		t.Fatalf("read workflow requirements: %v", err)
	}
	source, err := os.ReadFile(flowPath)
	if err != nil {
		t.Fatalf("read workflow source: %v", err)
	}
	buildDir, err := stageBuildDir(t.Context(), flowPath, source, requirements)
	if err != nil {
		t.Fatalf("stage standalone build: %v", err)
	}
	defer func() {
		if err := removeBuildDir(buildDir); err != nil {
			t.Errorf("remove staged build directory: %v", err)
		}
	}()

	buildRoot, err := os.OpenRoot(buildDir)
	if err != nil {
		t.Fatalf("open staged build directory: %v", err)
	}
	generatedFile, err := buildRoot.Open("go.mod")
	if err != nil {
		_ = buildRoot.Close()
		t.Fatalf("open generated standalone go.mod: %v", err)
	}
	generated, readErr := io.ReadAll(generatedFile)
	closeFileErr := generatedFile.Close()
	closeRootErr := buildRoot.Close()
	if readErr != nil {
		t.Fatalf("read generated standalone go.mod: %v", readErr)
	}
	if closeFileErr != nil {
		t.Fatalf("close generated standalone go.mod: %v", closeFileErr)
	}
	if closeRootErr != nil {
		t.Fatalf("close staged build directory: %v", closeRootErr)
	}
	assertGeneratedWorkspaceReplacement(t, string(generated), siblingRoot)

	binaryPath := filepath.Join(filepath.Dir(flowPath), "standalone"+exeSuffix())
	if err := linkBinary(t.Context(), buildDir, flowPath, binaryPath, buildOptions{}); err != nil {
		t.Fatalf("link standalone binary offline: %v", err)
	}
	command := exec.CommandContext(t.Context(), binaryPath)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("run standalone binary: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), `"value":"sibling_ok"`) {
		t.Fatalf("standalone output omitted sibling bundle result:\n%s", output)
	}
}

func TestVersionedGoWorkSiblingRequirementRemainsVersionedOffline(t *testing.T) {
	flowPath, _, workPath := writeSiblingGoWorkFixture(t)
	setOfflineWorkspaceGoEnv(t)
	proxyRoot := t.TempDir()
	const version = "v1.2.3"
	writeGoModuleProxy(t, proxyRoot, siblingWorkspaceModule, version, map[string]string{
		"nexssflow/library.go": "package nexssflow\n",
	})
	t.Setenv("GOPROXY", localFileProxyURL(proxyRoot)+",off")

	resolved, err := resolveRequirementPackagesWithContext(t.Context(), []require.Requirement{{
		Import: siblingWorkspaceModule, Version: version,
	}}, mustSelfModuleRoot(t), "", workPath, filepath.Dir(flowPath))
	if err != nil {
		t.Fatalf("resolve versioned workspace requirement: %v", err)
	}
	if len(resolved) != 1 || resolved[0].ModuleRoot != "" || resolved[0].ResolvedVersion != version {
		t.Fatalf("versioned requirement resolution = %+v, want remote provider %s with no local root", resolved, version)
	}
	generated := harnessGoMod(mustSelfModuleRoot(t), "", workPath, resolved, filepath.Dir(flowPath))
	if !strings.Contains(generated, "\t"+siblingWorkspaceModule+" "+version+"\n") {
		t.Fatalf("generated go.mod omitted explicit provider version %s:\n%s", version, generated)
	}
	parsed, err := modfile.Parse("go.mod", []byte(generated), nil)
	if err != nil {
		t.Fatalf("parse generated go.mod: %v\n%s", err, generated)
	}
	for _, replacement := range parsed.Replace {
		if replacement.Old.Path == siblingWorkspaceModule {
			t.Fatalf("versioned workspace requirement received local replacement %+v:\n%s", replacement, generated)
		}
	}
}

func TestUnversionedCurrentModuleProviderKeepsSingleLocalReplacement(t *testing.T) {
	sourceRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(sourceRoot, "go.mod"), []byte("module example.invalid/current\n\ngo 1.27.5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	packagePath := "example.invalid/current/pkg"
	modulePath, moduleRoot := unversionedPackageProviderWithRoot(packagePath, "", "", sourceRoot)
	if modulePath != "example.invalid/current" || moduleRoot != "" {
		t.Fatalf("source module provider = %q rooted at %q, want current module with root deferred to source replacement", modulePath, moduleRoot)
	}
	generated := harnessGoMod("", "", "", []require.Requirement{{
		Import: packagePath, PackagePath: packagePath, ModulePath: modulePath,
	}}, sourceRoot)
	parsed, err := modfile.Parse("go.mod", []byte(generated), nil)
	if err != nil {
		t.Fatalf("parse generated go.mod: %v\n%s", err, generated)
	}
	matches := 0
	for _, replacement := range parsed.Replace {
		if replacement.Old.Path == modulePath {
			matches++
			if !sameReplacementTarget(replacement.New.Path, sourceRoot) {
				t.Fatalf("current-module replacement = %+v, want root %q\n%s", replacement, sourceRoot, generated)
			}
		}
	}
	if matches != 1 {
		t.Fatalf("generated go.mod has %d replacements for current module, want exactly one\n%s", matches, generated)
	}
}

func setOfflineWorkspaceGoEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOWORK", "auto")
}

func writeSiblingGoWorkFixture(t *testing.T) (flowPath, siblingRoot, workPath string) {
	t.Helper()
	root := t.TempDir()
	appRoot := filepath.Join(root, "app")
	siblingRoot = filepath.Join(root, "sibling")
	for _, dir := range []string{appRoot, filepath.Join(siblingRoot, "nexssflow")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	appMod := "module example.invalid/app\n\ngo 1.27.5\n\nrequire " + siblingWorkspaceModule + " v0.0.0\n"
	if err := os.WriteFile(filepath.Join(appRoot, "go.mod"), []byte(appMod), 0o600); err != nil {
		t.Fatal(err)
	}
	siblingMod := "module " + siblingWorkspaceModule + "\n\ngo 1.27.5\n"
	if err := os.WriteFile(filepath.Join(siblingRoot, "go.mod"), []byte(siblingMod), 0o600); err != nil {
		t.Fatal(err)
	}
	bundleSource := `package nexssflow

import (
	"context"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

const ID = "sibling"

func init() { compiler.Register(ID, Bundle) }

func Bundle(_ map[string]string) compiler.Bundle {
	act := action.New("sibling.echo", func(_ context.Context, _ any) (map[string]any, error) {
		return map[string]any{"value": "sibling_ok"}, nil
	}).Build()
	return compiler.Bundle{ID: ID, Libraries: []action.Library{{Name: ID, Actions: []action.AnyAction{act}}}}
}
`
	if err := os.WriteFile(filepath.Join(siblingRoot, "nexssflow", "library.go"), []byte(bundleSource), 0o600); err != nil {
		t.Fatal(err)
	}
	flowPath = filepath.Join(appRoot, "main.nflow")
	flowSource := "@require " + siblingWorkspaceModule + " as sibling\n@assert: result.value == \"sibling_ok\"\n{} -> sibling.echo\n"
	if err := os.WriteFile(flowPath, []byte(flowSource), 0o600); err != nil {
		t.Fatal(err)
	}
	workPath = filepath.Join(root, "go.work")
	work := "go 1.27.5\n\nuse (\n\t./app\n\t./sibling\n)\n"
	if err := os.WriteFile(workPath, []byte(work), 0o600); err != nil {
		t.Fatal(err)
	}
	return flowPath, siblingRoot, workPath
}

func assertGeneratedWorkspaceReplacement(t *testing.T, generated, siblingRoot string) {
	t.Helper()
	parsed, err := modfile.Parse("go.mod", []byte(generated), nil)
	if err != nil {
		t.Fatalf("parse generated go.mod: %v\n%s", err, generated)
	}
	matches := 0
	for _, replacement := range parsed.Replace {
		if replacement.Old.Path != siblingWorkspaceModule || replacement.Old.Version != "" {
			continue
		}
		matches++
		if !sameReplacementTarget(replacement.New.Path, siblingRoot) || replacement.New.Version != "" {
			t.Fatalf("workspace provider replacement = %+v, want %s => %s\n%s", replacement, siblingWorkspaceModule, siblingRoot, generated)
		}
	}
	if matches != 1 {
		t.Fatalf("generated go.mod has %d local replacements for %s, want exactly one\n%s", matches, siblingWorkspaceModule, generated)
	}
}
