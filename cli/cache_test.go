package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func setTempUserCache(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("LocalAppData", base)
		return base
	case "darwin":
		// os.UserCacheDir uses $HOME/Library/Caches on macOS and ignores XDG_CACHE_HOME.
		t.Setenv("HOME", base)
		return filepath.Join(base, "Library", "Caches")
	default:
		t.Setenv("XDG_CACHE_HOME", base)
		return base
	}
}

func createCacheTestEntry(t *testing.T, root, name, runner string, payload int) {
	t.Helper()
	dir := filepath.Join(root, name)
	ktest.RequireNoError(t, os.MkdirAll(dir, 0o700))
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(dir, runner), make([]byte, payload), 0o600))
}

func TestCacheCLIInfoAndClean(t *testing.T) {
	userCache := setTempUserCache(t)
	harnessRoot := filepath.Join(userCache, "nflow", "harness")
	runnerName := "runner"
	if runtime.GOOS == "windows" {
		runnerName += ".exe"
	}
	createCacheTestEntry(t, harnessRoot, "first-cli", runnerName, 128)
	createCacheTestEntry(t, harnessRoot, "second-thin", runnerName, 64)
	t.Setenv("NFLOW_HARNESS_CACHE", harnessRoot)
	t.Setenv("NFLOW_HARNESS_CACHE_TTL", "720h")

	toolchainRoot := filepath.Join(userCache, "nflow", "toolchains")
	ktest.RequireNoError(t, os.MkdirAll(filepath.Join(toolchainRoot, "v0.1.0", "windows-amd64"), 0o700))
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(toolchainRoot, "v0.1.0", "windows-amd64", "nflow.exe"), make([]byte, 32), 0o600))

	stdout, stderr := captureIO(t, func() {
		ktest.RequireEqual(t, runCLI(context.Background(), nil, []string{"cache", "info"}), 0)
	})
	ktest.RequireEqual(t, "", stderr)
	for _, want := range []string{"Harness cache:", "entries: 2", "size:    192 B", "ttl:     720h0m0s", "first-cli", "second-thin", "Toolchain cache:", "entries: 1", "size:    32 B"} {
		ktest.RequireStringContains(t, stdout, want)
	}

	stdout, stderr = captureIO(t, func() {
		ktest.RequireEqual(t, runCLI(context.Background(), nil, []string{"cache", "clean", "--all"}), 0)
	})
	ktest.RequireEqual(t, "", stderr)
	ktest.RequireStringContains(t, stdout, "Harness cache: removed 2 runner(s), freed 192 B")
	ktest.RequireStringContains(t, stdout, "Toolchain cache: removed 1 entr(y/ies), freed 32 B")
	if _, err := os.Stat(filepath.Join(harnessRoot, "first-cli")); !os.IsNotExist(err) {
		t.Fatalf("cache clean did not remove harness entry: %v", err)
	}
	if _, err := os.Stat(filepath.Join(toolchainRoot, "v0.1.0")); !os.IsNotExist(err) {
		t.Fatalf("cache clean --all did not remove toolchain entry: %v", err)
	}
}

func TestCacheCLIUsageAndHelp(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		code int
		want string
	}{
		{"help command", []string{"help", "cache"}, 0, "nflow cache"},
		{"help flag", []string{"cache", "--help"}, 0, "nflow cache"},
		{"no subcommand", []string{"cache"}, 2, "usage: nflow cache"},
		{"unknown subcommand", []string{"cache", "nope"}, 2, "unknown subcommand"},
		{"unknown clean option", []string{"cache", "clean", "--nope"}, 2, "unknown option"},
		{"info rejects args", []string{"cache", "info", "extra"}, 2, "usage: nflow cache info"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr := captureIO(t, func() {
				ktest.RequireEqual(t, runCLI(context.Background(), nil, tc.args), tc.code)
			})
			combined := stdout + stderr
			ktest.RequireStringContains(t, combined, tc.want)
		})
	}
}

func TestCacheHelpAndCompletion(t *testing.T) {
	var out bytes.Buffer
	PrintTopHelp(&out)
	ktest.RequireStringContains(t, out.String(), "cache        Inspect or remove cached harness runners")
	for _, shell := range SupportedShells {
		out.Reset()
		ktest.RequireNoError(t, Completion(shell, &out))
		if !completionIncludesCommand(shell, out.String(), "cache") {
			t.Errorf("completion script for %q does not expose cache", shell)
		}
		if !strings.Contains(out.String(), "cache") {
			t.Errorf("completion script for %q is missing cache", shell)
		}
	}
}
