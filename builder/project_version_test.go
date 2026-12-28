package builder

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeProjectFile(t *testing.T, root, name, content string) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUpdateProjectVersionsRewritesVersionReferences(t *testing.T) {
	root := t.TempDir()
	mainFile := writeProjectFile(t, root, "gateway.nflow", strings.Join([]string{
		`@nflow_version "==0.139.0"`,
		`@description "gateway"`,
		`@require github.com/nexssp/flow/extensions/resilience@v0.139.0`,
		`@require github.com/nexssp/flow/extensions/embed@v0.139.0 {`,
		`  root: "."`,
		`}`,
		`@require github.com/nexssp/flow/extensions/nodes_supervisor`,
		`@require github.com/nexssp/ai@v0.19.2 {`,
		`  timeout: "180s"`,
		`}`,
		`true`,
	}, "\n")+"\n")
	nestedFile := writeProjectFile(t, root, "flows/worker.nflow", "@nflow_version \">=0.127.2\"\n@require github.com/nexssp/flow/extensions/template v0.139.0\n")
	lockFile := writeProjectFile(t, root, "nflow.lock", "v0.133.0\n")
	hiddenFile := writeProjectFile(t, root, ".git/hooks.nflow", "@nflow_version \"==0.139.0\"\n")
	depFile := writeProjectFile(t, root, "node_modules/pkg/dep.nflow", "@nflow_version \"==0.139.0\"\n")

	// Dry run reports every change without touching any file.
	result, err := UpdateProjectVersions(context.Background(), ProjectVersionOptions{Root: root, Version: "v0.139.1", Write: false})
	if err != nil {
		t.Fatalf("UpdateProjectVersions() error = %v", err)
	}
	if result.Scanned != 3 {
		t.Fatalf("Scanned = %d, want 3 (main, nested, lock)", result.Scanned)
	}
	if len(result.Errors) != 0 {
		t.Fatalf("Errors = %v", result.Errors)
	}
	// WalkDir visits the nested "flows" directory before "gateway.nflow".
	wantChanges := []ProjectVersionChange{
		{File: nestedFile, Line: 2, Kind: ProjectVersionRequire, Target: "github.com/nexssp/flow/extensions/template", From: "v0.139.0", To: "v0.139.1"},
		{File: nestedFile, Line: 1, Kind: ProjectVersionNFlowVersion, Target: "@nflow_version", From: ">=0.127.2", To: ">=0.139.1"},
		{File: mainFile, Line: 3, Kind: ProjectVersionRequire, Target: "github.com/nexssp/flow/extensions/resilience", From: "v0.139.0", To: "v0.139.1"},
		{File: mainFile, Line: 4, Kind: ProjectVersionRequire, Target: "github.com/nexssp/flow/extensions/embed", From: "v0.139.0", To: "v0.139.1"},
		{File: mainFile, Line: 1, Kind: ProjectVersionNFlowVersion, Target: "@nflow_version", From: "==0.139.0", To: "==0.139.1"},
		{File: lockFile, Line: 0, Kind: ProjectVersionLock, Target: "nflow.lock", From: "v0.133.0", To: "v0.139.1"},
	}
	if len(result.Changes) != len(wantChanges) {
		t.Fatalf("Changes = %#v, want %d changes", result.Changes, len(wantChanges))
	}
	for i, want := range wantChanges {
		if result.Changes[i] != want {
			t.Errorf("Changes[%d] = %#v, want %#v", i, result.Changes[i], want)
		}
	}
	for path, want := range map[string]string{mainFile: `@nflow_version "==0.139.0"`, lockFile: "v0.133.0\n"} {
		if got := string(readFile(t, path)); !strings.Contains(got, want) {
			t.Errorf("dry run modified %s: %q", path, got)
		}
	}

	// Write mode applies the same changes.
	result, err = UpdateProjectVersions(context.Background(), ProjectVersionOptions{Root: root, Version: "v0.139.1", Write: true})
	if err != nil {
		t.Fatalf("UpdateProjectVersions(write) error = %v", err)
	}
	if len(result.Changes) != len(wantChanges) || len(result.Errors) != 0 {
		t.Fatalf("write Changes = %#v, Errors = %v", result.Changes, result.Errors)
	}
	wantMain := strings.Join([]string{
		`@nflow_version "==0.139.1"`,
		`@description "gateway"`,
		`@require github.com/nexssp/flow/extensions/resilience@v0.139.1`,
		`@require github.com/nexssp/flow/extensions/embed@v0.139.1 {`,
		`  root: "."`,
		`}`,
		`@require github.com/nexssp/flow/extensions/nodes_supervisor`,
		`@require github.com/nexssp/ai@v0.19.2 {`,
		`  timeout: "180s"`,
		`}`,
		`true`,
	}, "\n") + "\n"
	if got := string(readFile(t, mainFile)); got != wantMain {
		t.Errorf("main file after update:\n%s\nwant:\n%s", got, wantMain)
	}
	wantNested := "@nflow_version \">=0.139.1\"\n@require github.com/nexssp/flow/extensions/template v0.139.1\n"
	if got := string(readFile(t, nestedFile)); got != wantNested {
		t.Errorf("nested file after update = %q, want %q", got, wantNested)
	}
	if got := string(readFile(t, lockFile)); got != "v0.139.1\n" {
		t.Errorf("lock after update = %q, want v0.139.1", got)
	}
	for _, path := range []string{hiddenFile, depFile} {
		if got := string(readFile(t, path)); !strings.Contains(got, "==0.139.0") {
			t.Errorf("excluded file %s was modified: %q", path, got)
		}
	}

	// A second run reports no changes.
	result, err = UpdateProjectVersions(context.Background(), ProjectVersionOptions{Root: root, Version: "v0.139.1", Write: true})
	if err != nil {
		t.Fatalf("second UpdateProjectVersions() error = %v", err)
	}
	if len(result.Changes) != 0 || len(result.Errors) != 0 {
		t.Fatalf("second run Changes = %#v, Errors = %v", result.Changes, result.Errors)
	}
}

func TestRewriteNFlowVersionDirective(t *testing.T) {
	t.Parallel()
	const version = "v0.139.1"
	cases := []struct {
		name, line, want string
		changed          bool
	}{
		{"exact equality", `@nflow_version "==0.139.0"`, `@nflow_version "==0.139.1"`, true},
		{"single equality", `@nflow_version "=0.139.0"`, `@nflow_version "=0.139.1"`, true},
		{"bare version", `@nflow_version "0.139.0"`, `@nflow_version "0.139.1"`, true},
		{"minimum range", `@nflow_version ">=0.127.2"`, `@nflow_version ">=0.139.1"`, true},
		{"space after operator", `@nflow_version ">= 0.127.2"`, `@nflow_version ">=0.139.1"`, true},
		{"v prefix kept", `@nflow_version ">=v1.0.0"`, `@nflow_version ">=v0.139.1"`, true},
		{"upper bound becomes pin", `@nflow_version "<0.40.0"`, `@nflow_version "==0.139.1"`, true},
		{"upper inclusive becomes pin", `@nflow_version "<=0.40.0"`, `@nflow_version "==0.139.1"`, true},
		{"multi term collapses", `@nflow_version ">=0.37.0 <0.40.0"`, `@nflow_version ">=0.139.1"`, true},
		{"unquoted", `@nflow_version ==0.139.0`, `@nflow_version ==0.139.1`, true},
		{"single quoted", `@nflow_version '==0.139.0'`, `@nflow_version '==0.139.1'`, true},
		{"colon separator", `@nflow_version: "==0.139.0"`, `@nflow_version: "==0.139.1"`, true},
		{"indented", `    @nflow_version "==0.139.0"`, `    @nflow_version "==0.139.1"`, true},
		{"trailing comment", `@nflow_version "==0.139.0" # pin`, `@nflow_version "==0.139.1" # pin`, true},
		{"crlf preserved", "@nflow_version \"==0.139.0\"\r", "@nflow_version \"==0.139.1\"\r", true},
		{"already current", `@nflow_version "==0.139.1"`, `@nflow_version "==0.139.1"`, false},
		{"unparseable constraint", `@nflow_version "not-a-version"`, `@nflow_version "not-a-version"`, false},
		{"different directive", `@nflow_version_extra "==0.139.0"`, `@nflow_version_extra "==0.139.0"`, false},
		{"not a directive", `@description "==0.139.0"`, `@description "==0.139.0"`, false},
		{"missing argument", `@nflow_version`, `@nflow_version`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, _, _, changed := rewriteNFlowVersionDirective(tc.line, version)
			if got != tc.want || changed != tc.changed {
				t.Fatalf("rewriteNFlowVersionDirective(%q) = %q, %v; want %q, %v", tc.line, got, changed, tc.want, tc.changed)
			}
		})
	}
}

func TestUpdateProjectVersionsRejectsInvalidVersion(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, version := range []string{"", "dev", "v0.139", "v0.139.1-rc.1", "v0.139.1+build", "latest"} {
		if _, err := UpdateProjectVersions(context.Background(), ProjectVersionOptions{Root: root, Version: version, Write: true}); err == nil {
			t.Errorf("UpdateProjectVersions(%q) accepted an invalid version", version)
		}
	}
}

func TestUpdateProjectVersionsKeepsFilesWhenNothingMatches(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	file := writeProjectFile(t, root, "flow.nflow", "@nflow_version \">=0.1.0\"\n@require github.com/acme/tools@v1.2.3\ntrue\n")
	result, err := UpdateProjectVersions(context.Background(), ProjectVersionOptions{Root: root, Version: "v0.139.1", Write: true})
	if err != nil {
		t.Fatalf("UpdateProjectVersions() error = %v", err)
	}
	if len(result.Changes) != 1 || result.Changes[0].Kind != ProjectVersionNFlowVersion {
		t.Fatalf("Changes = %#v, want only the @nflow_version rewrite", result.Changes)
	}
	want := "@nflow_version \">=0.139.1\"\n@require github.com/acme/tools@v1.2.3\ntrue\n"
	if got := string(readFile(t, file)); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

func TestRewriteFlowRequireSelectorsLines(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, line, want string
		changed          bool
	}{
		{"attached selector with options", `@require github.com/nexssp/flow/extensions/embed@v0.139.0 {`, `@require github.com/nexssp/flow/extensions/embed@v0.139.1 {`, true},
		{"space separated selector", `@require github.com/nexssp/flow/extensions/embed v0.133.0 { root: "." }`, `@require github.com/nexssp/flow/extensions/embed v0.139.1 { root: "." }`, true},
		{"quoted selector", `@require github.com/nexssp/flow/extensions/embed@"v0.139.0" as embed`, `@require github.com/nexssp/flow/extensions/embed@"v0.139.1" as embed`, true},
		{"trailing comment", `@require github.com/nexssp/flow/extensions/embed@v0.139.0 # pin`, `@require github.com/nexssp/flow/extensions/embed@v0.139.1 # pin`, true},
		{"unversioned", `@require github.com/nexssp/flow/extensions/nodes_supervisor`, `@require github.com/nexssp/flow/extensions/nodes_supervisor`, false},
		{"alias without selector", `@require github.com/nexssp/flow/extensions/embed as embed`, `@require github.com/nexssp/flow/extensions/embed as embed`, false},
		{"options without selector", `@require github.com/nexssp/flow/extensions/embed { root: "." }`, `@require github.com/nexssp/flow/extensions/embed { root: "." }`, false},
		{"other module", `@require github.com/nexssp/ai@v0.19.2`, `@require github.com/nexssp/ai@v0.19.2`, false},
		{"prefix lookalike module", `@require github.com/nexssp/flowx@v0.1.0`, `@require github.com/nexssp/flowx@v0.1.0`, false},
		{"already current", `@require github.com/nexssp/flow/extensions/embed@v0.139.1`, `@require github.com/nexssp/flow/extensions/embed@v0.139.1`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			lines := []string{tc.line}
			changes := rewriteFlowRequireSelectorsLines("flow.nflow", lines, "v0.139.1")
			if lines[0] != tc.want || (len(changes) == 1) != tc.changed {
				t.Fatalf("rewriteFlowRequireSelectorsLines(%q) = %q, %d changes; want %q, changed=%v", tc.line, lines[0], len(changes), tc.want, tc.changed)
			}
			if tc.changed && (changes[0].From == "" || changes[0].To != "v0.139.1" || changes[0].Line != 1) {
				t.Fatalf("change = %#v", changes[0])
			}
		})
	}
}

func TestUpdateProjectVersionsFallsBackWhenPreprocessFails(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	file := writeProjectFile(t, root, "legacy.nflow", strings.Join([]string{
		`@nflow_version "==0.139.0"`,
		`@require github.com/nexssp/flow/extensions/embed@v0.139.0`,
		`@include "./missing.nflow"`,
		`true`,
	}, "\n")+"\n")
	result, err := UpdateProjectVersions(context.Background(), ProjectVersionOptions{Root: root, Version: "v0.139.1", Write: true})
	if err != nil {
		t.Fatalf("UpdateProjectVersions() error = %v", err)
	}
	if len(result.Errors) != 0 {
		t.Fatalf("Errors = %v", result.Errors)
	}
	if len(result.Changes) != 2 {
		t.Fatalf("Changes = %#v, want @nflow_version and @require rewrites", result.Changes)
	}
	want := "@nflow_version \"==0.139.1\"\n@require github.com/nexssp/flow/extensions/embed@v0.139.1\n@include \"./missing.nflow\"\ntrue\n"
	if got := string(readFile(t, file)); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}
