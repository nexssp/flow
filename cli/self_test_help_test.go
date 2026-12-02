package cli

import (
	"context"
	"strings"
	"testing"
)

func TestRunSelfHelpDoesNotRunCommands(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "self", args: []string{"--help"}},
		{name: "test", args: []string{"test", "--help"}},
		{name: "test after option", args: []string{"test", "--verbose", "--help"}},
		{name: "bench", args: []string{"bench", "--help"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var code int
			stdout, stderr := captureIO(t, func() {
				code = runSelf(context.Background(), nil, tc.args)
			})
			if code != 0 {
				t.Fatalf("runSelf(%v) exit code = %d; stderr: %s", tc.args, code, stderr)
			}
			if !strings.Contains(stdout, "Usage:") || !strings.Contains(stdout, "nflow self <up|test|bench>") {
				t.Fatalf("help output does not contain self-command usage: %q", stdout)
			}
			if stderr != "" {
				t.Fatalf("help unexpectedly wrote to stderr: %q", stderr)
			}
		})
	}
}
