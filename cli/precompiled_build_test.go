package cli

import (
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
	output, err := exec.CommandContext(t.Context(), binaryPath, "--json").CombinedOutput()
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
