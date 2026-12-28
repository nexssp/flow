package cli

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/builder"
	"github.com/nexssp/flow/compiler"
)

func TestParseUpdateArgs(t *testing.T) {
	t.Parallel()
	dryRun, paths, err := parseUpdateArgs([]string{"--dry-run", "flows", "-n", "--", "-weird"})
	if err != nil {
		t.Fatalf("parseUpdateArgs() error = %v", err)
	}
	if !dryRun || len(paths) != 2 || paths[0] != "flows" || paths[1] != "-weird" {
		t.Fatalf("parseUpdateArgs() = %v, %v; want dry run with paths [flows -weird]", dryRun, paths)
	}
	if _, _, err := parseUpdateArgs([]string{"--unknown"}); err == nil {
		t.Fatal("parseUpdateArgs() accepted an unknown flag")
	}
}

func TestUpdateTargetVersionUsesRunningRelease(t *testing.T) {
	previous := compiler.Version
	t.Cleanup(func() { compiler.Version = previous })

	compiler.Version = "v0.139.1"
	if got := updateTargetVersion(); got != "v0.139.1" {
		t.Fatalf("updateTargetVersion() = %q, want v0.139.1", got)
	}
	compiler.Version = compiler.VersionUnknown
	if got := updateTargetVersion(); got != "" {
		t.Fatalf("updateTargetVersion(dev) = %q, want empty", got)
	}
}

func TestFormatProjectVersionChange(t *testing.T) {
	t.Parallel()
	cwd := filepath.Join(t.TempDir(), "project")
	file := filepath.Join(cwd, "flows", "main.nflow")
	cases := []struct {
		change builder.ProjectVersionChange
		want   string
	}{
		{
			builder.ProjectVersionChange{File: file, Line: 1, Kind: builder.ProjectVersionNFlowVersion, Target: "@nflow_version", From: "==0.139.0", To: "==0.139.1"},
			`flows/main.nflow:1: @nflow_version "==0.139.0" -> "==0.139.1"`,
		},
		{
			builder.ProjectVersionChange{File: file, Line: 4, Kind: builder.ProjectVersionRequire, Target: "github.com/nexssp/flow/extensions/embed", From: "v0.139.0", To: "v0.139.1"},
			`flows/main.nflow:4: @require github.com/nexssp/flow/extensions/embed: v0.139.0 -> v0.139.1`,
		},
		{
			builder.ProjectVersionChange{File: filepath.Join(cwd, "nflow.lock"), Kind: builder.ProjectVersionLock, Target: "nflow.lock", From: "v0.133.0", To: "v0.139.1"},
			`nflow.lock: v0.133.0 -> v0.139.1`,
		},
	}
	for _, tc := range cases {
		if got := formatProjectVersionChange(cwd, tc.change); got != tc.want {
			t.Errorf("formatProjectVersionChange(%#v) = %q, want %q", tc.change, got, tc.want)
		}
	}
}

func TestPrintUpdateResult(t *testing.T) {
	t.Parallel()
	cwd := filepath.Join(t.TempDir(), "p")
	change := builder.ProjectVersionChange{File: filepath.Join(cwd, "a.nflow"), Line: 1, Kind: builder.ProjectVersionNFlowVersion, Target: "@nflow_version", From: "==0.139.0", To: "==0.139.1"}
	cases := []struct {
		name       string
		result     builder.ProjectVersionResult
		dryRun     bool
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name:       "dry run with changes",
			result:     builder.ProjectVersionResult{Version: "v0.139.1", Scanned: 3, Changes: []builder.ProjectVersionChange{change}},
			dryRun:     true,
			wantCode:   0,
			wantStdout: "1 changes in 1 files would be written for v0.139.1 (3 files scanned)",
		},
		{
			name:       "dry run without changes",
			result:     builder.ProjectVersionResult{Version: "v0.139.1", Scanned: 3},
			dryRun:     true,
			wantCode:   0,
			wantStdout: "all NFlow version references already use v0.139.1 (3 files scanned)",
		},
		{
			name:       "write with changes",
			result:     builder.ProjectVersionResult{Version: "v0.139.1", Scanned: 3, Changes: []builder.ProjectVersionChange{change}},
			wantCode:   0,
			wantStdout: "updated 1 changes in 1 files to v0.139.1 (3 files scanned)",
		},
		{
			name:       "write without changes",
			result:     builder.ProjectVersionResult{Version: "v0.139.1", Scanned: 3},
			wantCode:   0,
			wantStdout: "all NFlow version references already use v0.139.1 (3 files scanned)",
		},
		{
			name:       "file errors are warnings and fail the command",
			result:     builder.ProjectVersionResult{Version: "v0.139.1", Scanned: 1, Errors: []error{errors.New("bad.nflow: boom")}},
			wantCode:   1,
			wantStderr: "warning: bad.nflow: boom",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			if got := printUpdateResult(&stdout, &stderr, cwd, tc.result, tc.dryRun); got != tc.wantCode {
				t.Fatalf("printUpdateResult() = %d, want %d", got, tc.wantCode)
			}
			if !strings.Contains(stdout.String(), tc.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout.String(), tc.wantStdout)
			}
			if tc.wantStderr != "" && !strings.Contains(stderr.String(), tc.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tc.wantStderr)
			}
		})
	}
}
