package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func writeRuntimeConfigFixture(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	ktest.RequireNoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestTakeRuntimeConfigFlags(t *testing.T) {
	path := writeRuntimeConfigFixture(t, "host:\n  greeting: hello\n  nested:\n    count: 2\n")
	for _, args := range [][]string{
		{"--json", "--config", path, "flow.nflow"},
		{"--json", "--config=" + path, "flow.nflow"},
	} {
		values, remaining, err := takeRuntimeConfigFlags(args)
		ktest.RequireNoError(t, err)
		ktest.RequireEqual(t, values["host.greeting"], "hello")
		ktest.RequireEqual(t, values["host.nested.count"], "2")
		ktest.RequireEqual(t, len(remaining), 2)
	}
}

func TestTakeRuntimeConfigFlagsErrors(t *testing.T) {
	path := writeRuntimeConfigFixture(t, "host:\n  greeting: hello\n")
	for _, args := range [][]string{
		{"--config"},
		{"--config="},
		{"--config", path, "--config", path},
		{"--config", filepath.Join(t.TempDir(), "missing.yaml")},
	} {
		_, _, err := takeRuntimeConfigFlags(args)
		ktest.RequireNotNil(t, err)
	}
}

func TestRunSourceInProcessUsesRuntimeConfig(t *testing.T) {
	path := writeRuntimeConfigFixture(t, "host:\n  greeting: hello\n")
	var code int
	output := captureStdout(t, func() {
		code = runSourceInProcess(
			context.Background(),
			`{ greeting: "@config.host.greeting" }`,
			"runtime-config.nflow",
			[]string{"--config=" + path, "--json"},
		)
	})
	ktest.RequireEqual(t, code, 0)
	ktest.RequireStringContains(t, output, "hello")
}

func TestRuntimeConfigOverridesSourceConfigWithoutCollision(t *testing.T) {
	hostPath := writeRuntimeConfigFixture(t, "host:\n  greeting: from-host\n")
	sourcePath := filepath.Join(t.TempDir(), "source.json")
	ktest.RequireNoError(t, os.WriteFile(sourcePath, []byte(`{"host":{"greeting":"from-file"}}`), 0o600))
	source := fmt.Sprintf(
		"@config.load:path=%q\n{ greeting: \"@config.host.greeting\" }",
		filepath.ToSlash(sourcePath),
	)
	var code int
	output := captureStdout(t, func() {
		code = runSourceInProcess(
			context.Background(),
			source,
			"runtime-config-overrides.nflow",
			[]string{"--config=" + hostPath, "--json"},
		)
	})
	ktest.RequireEqual(t, code, 0)
	ktest.RequireStringContains(t, output, "from-host")
}
