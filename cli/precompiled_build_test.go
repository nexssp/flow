package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCLIBuildPrecompiledRunsDocumentedLiteralExample(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled CLI build integration test in short mode")
	}
	workDir := t.TempDir()
	flowPath := filepath.Join("..", "docs", "examples", "precompiled-literals.nflow")
	binaryName := "generated-flow"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binaryPath := filepath.Join(workDir, binaryName)
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatalf("newNativeInvocation: %v", err)
	}
	code := runInvocation(t.Context(), inv, func(ctx context.Context) int {
		return runCLI(ctx, inv, []string{"build", flowPath, "--precompiled", "-o", binaryPath})
	})
	if code != 0 {
		t.Fatalf("nflow build --precompiled exit code = %d", code)
	}
	cmd := exec.CommandContext(t.Context(), binaryPath, "--json")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generated executable failed: %v\noutput:\n%s", err, output)
	}
	var result map[string]any
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatalf("decode documented example output: %v\noutput:\n%s", err, output)
	}
	value, ok := result["value"].(map[string]any)
	if !ok || value["count"] != float64(3.5) {
		t.Fatalf("documented example value = %#v, want literal count 3.5", result["value"])
	}
}

func TestCLIBuildPrecompiledWithLooseLocalBundle(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled loose bundle CLI build integration test in short mode")
	}
	workDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workDir, ".git"), 0o755); err != nil {
		t.Fatalf("create git root: %v", err)
	}
	pkgDir := filepath.Join(workDir, "probe")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("create loose package dir: %v", err)
	}
	libGo := `package probe

import (
	"context"
	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

const ID = "probe"

func init() { compiler.Register(ID, Bundle) }

func Bundle(opts map[string]string) compiler.Bundle {
	act := action.New("probe.echo", func(_ context.Context, _ map[string]any) (map[string]any, error) {
		return map[string]any{"status": "probe_ok"}, nil
	}).Build()
	return compiler.Bundle{
		ID: ID,
		Libraries: []action.Library{{Name: ID, Actions: []action.AnyAction{act}}},
	}
}
`
	if err := os.WriteFile(filepath.Join(pkgDir, "library.go"), []byte(libGo), 0o600); err != nil {
		t.Fatal(err)
	}
	flowPath := filepath.Join(workDir, "probe.nflow")
	source := `@require ./probe
@assert: result.status == "probe_ok"
{} -> probe.echo
`
	if err := os.WriteFile(flowPath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	binaryName := "generated-probe"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binaryPath := filepath.Join(workDir, binaryName)
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatalf("newNativeInvocation: %v", err)
	}
	code := runInvocation(t.Context(), inv, func(ctx context.Context) int {
		return runCLI(ctx, inv, []string{"build", flowPath, "-o", binaryPath})
	})
	if code != 0 {
		t.Fatalf("default precompiled build with loose @require exit code = %d", code)
	}
	output, err := exec.CommandContext(t.Context(), binaryPath, "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("generated precompiled probe executable failed: %v\noutput:\n%s", err, output)
	}
	if strings.TrimSpace(string(output)) != `{"status":"probe_ok"}` {
		t.Fatalf("generated probe output = %q, want {\"status\":\"probe_ok\"}", strings.TrimSpace(string(output)))
	}
	binary, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(binary, []byte("@require ./probe")) {
		t.Fatal("precompiled binary embeds .nflow source text")
	}
}

func TestCLIBuildPrecompiledEmbedsFilesAndDirectoriesWithoutParser(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled embed CLI build integration test in short mode")
	}
	workDir := t.TempDir()
	distDir := filepath.Join(workDir, "web", "dist")
	if err := os.MkdirAll(distDir, 0o755); err != nil {
		t.Fatalf("create embed directory: %v", err)
	}
	files := map[string]string{
		"web/dist/index.html": "<h1>Hello embed</h1>",
		"web/dist/app.txt":    "asset bytes",
		"logo.svg":            "<svg>logo</svg>",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(workDir, filepath.FromSlash(name)), []byte(content), 0o600); err != nil {
			t.Fatalf("write embed asset %s: %v", name, err)
		}
	}
	flowPath := filepath.Join(workDir, "embed.nflow")
	source := fmt.Sprintf(`@require github.com/nexssp/flow/extensions/embed { root: %q }
@require runtime
@embed web "web/dist"
@embed logo "logo.svg"
runtime.noop(value: embed.web, logo: embed.logo)
`, filepath.ToSlash(workDir))
	if err := os.WriteFile(flowPath, []byte(source), 0o600); err != nil {
		t.Fatalf("write embed workflow: %v", err)
	}

	binaryName := "generated-embed"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binaryPath := filepath.Join(workDir, binaryName)
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatalf("newNativeInvocation: %v", err)
	}
	code := runInvocation(t.Context(), inv, func(ctx context.Context) int {
		return runCLI(ctx, inv, []string{"build", flowPath, "-o", binaryPath})
	})
	if code != 0 {
		t.Fatalf("default nflow build with @embed exit code = %d", code)
	}
	// Assets must survive removal of the original files and a different cwd.
	for name := range files {
		if err := os.Remove(filepath.Join(workDir, filepath.FromSlash(name))); err != nil {
			t.Fatalf("remove source asset %s: %v", name, err)
		}
	}
	cmd := exec.CommandContext(t.Context(), binaryPath, "--json")
	cmd.Dir = t.TempDir()
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generated embed executable failed: %v\noutput:\n%s", err, output)
	}
	var result map[string]any
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatalf("decode generated embed output: %v\noutput:\n%s", err, output)
	}
	web, ok := result["value"].(map[string]any)
	if !ok {
		t.Fatalf("generated embed directory = %#v, want map", result["value"])
	}
	for name, content := range map[string]string{
		"index.html": files["web/dist/index.html"],
		"app.txt":    files["web/dist/app.txt"],
	} {
		want := base64.StdEncoding.EncodeToString([]byte(content))
		if web[name] != want {
			t.Errorf("embedded directory %q = %#v, want base64 %q", name, web[name], want)
		}
	}
	logo, ok := result["logo"].(map[string]any)
	if !ok || logo["Provider"] != "flow.static" || logo["ExpectedSize"] != float64(len(files["logo.svg"])) {
		t.Fatalf("generated embed file reference = %#v", result["logo"])
	}
	if strings.TrimSpace(fmt.Sprint(logo["ExpectedDigest"])) == "" {
		t.Fatalf("generated embed file reference has no digest: %#v", logo)
	}
}
