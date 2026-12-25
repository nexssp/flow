package builder

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/extensions/require"
)

func TestModuleSourceFingerprintContent(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"library.go", "go.mod", "go.sum", "library.c", "include.h", "assembly.s"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			path := filepath.Join(root, filepath.FromSlash(name))
			ktest.RequireNoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			beforeContent := []byte("before")
			afterContent := []byte("after!")
			if name == "library.go" {
				beforeContent = []byte("package sample\nconst value = \"before\"\n")
				afterContent = []byte("package sample\nconst value = \"after!\"\n")
			}
			ktest.RequireNoError(t, os.WriteFile(path, beforeContent, 0o600))
			stamp := time.Unix(1_700_000_000, 0)
			ktest.RequireNoError(t, os.Chtimes(path, stamp, stamp))
			before := moduleSourceFingerprint(root)
			ktest.RequireEqual(t, moduleSourceFingerprint(root), before)
			ktest.RequireNoError(t, os.WriteFile(path, afterContent, 0o600))
			ktest.RequireNoError(t, os.Chtimes(path, stamp, stamp))
			ktest.RequireCondition(t, moduleSourceFingerprint(root) != before, "same-size edit with preserved mtime must invalidate %s", name)
		})
	}
}

func TestModuleSourceFingerprintTracksSymlinkedGoFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	target := filepath.Join(root, "source.txt")
	link := filepath.Join(root, "linked.go")
	ktest.RequireNoError(t, os.WriteFile(target, []byte("package sample\nconst value = \"one\"\n"), 0o600))
	if err := os.Symlink(filepath.Base(target), link); err != nil {
		t.Skipf("symlink creation is unavailable: %v", err)
	}
	before := moduleSourceFingerprint(root)
	ktest.RequireNoError(t, os.WriteFile(target, []byte("package sample\nconst value = \"two\"\n"), 0o600))
	ktest.RequireCondition(t, moduleSourceFingerprint(root) != before, "editing a symlinked Go source target must invalidate the fingerprint")
}

func TestModuleSourceFingerprintIgnoresDanglingNonInputSymlinks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(root, "library.go"), []byte("package sample\n"), 0o600))
	assets := filepath.Join(root, "assets")
	ktest.RequireNoError(t, os.MkdirAll(assets, 0o700))
	link := filepath.Join(assets, "editor-lock")
	if err := os.Symlink("missing-target", link); err != nil {
		t.Skipf("symlink creation is unavailable: %v", err)
	}
	before := moduleSourceFingerprint(root)
	ktest.RequireEqual(t, moduleSourceFingerprint(root), before)
}

func TestModuleSourceFingerprintAllowsWildcardEmbedWithGitDirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(root, "library.go"), []byte("package sample\nimport _ \"embed\"\n//go:embed *\nvar contents embed.FS\n"), 0o600))
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(root, "asset.txt"), []byte("asset"), 0o600))
	ktest.RequireNoError(t, os.MkdirAll(filepath.Join(root, ".git"), 0o700))
	before := moduleSourceFingerprint(root)
	ktest.RequireEqual(t, moduleSourceFingerprint(root), before)
	scan := &moduleScan{skippedDirectories: map[string]struct{}{".git": {}}}
	if _, err := embeddedFilesForPattern(".", "all:*", scan); err == nil {
		t.Fatal("all:* must still fail closed when a hidden directory was excluded from scanning")
	}
}

func TestModuleSourceFingerprintKeepsInvalidIgnoredGoSourcesCacheable(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(root, "library.go"), []byte("package sample\n"), 0o600))
	fixtures := map[string]string{
		"testdata/invalid.go":       "package fixture\n//go:embed\nvar value string\n",
		".hidden/invalid.go":        "package fixture\nfunc invalid( {\n",
		"_hidden/invalid.go":        "package fixture\nfunc invalid( {\n",
		"testdata/missing_embed.go": "package fixture\n//go:embed missing.txt\nvar value string\n",
		".hidden/missing_embed.go":  "package fixture\n//go:embed missing.txt\nvar value string\n",
		"_hidden/missing_embed.go":  "package fixture\n//go:embed missing.txt\nvar value string\n",
	}
	for name, contents := range fixtures {
		path := filepath.Join(root, filepath.FromSlash(name))
		ktest.RequireNoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		ktest.RequireNoError(t, os.WriteFile(path, []byte(contents), 0o600))
	}
	before := moduleSourceFingerprint(root)
	ktest.RequireEqual(t, moduleSourceFingerprint(root), before)
	changed := filepath.Join(root, "testdata", "invalid.go")
	ktest.RequireNoError(t, os.WriteFile(changed, []byte("package fixture\n//go:embed \"unterminated\nvar value string\n"), 0o600))
	ktest.RequireCondition(t, moduleSourceFingerprint(root) != before, "ignored Go files remain conservatively fingerprinted as possible explicit package inputs")
}

func TestModuleSourceFingerprintTracksMalformedGoWithoutEmbedDirective(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "library.go")
	ktest.RequireNoError(t, os.WriteFile(path, []byte("package sample\nfunc broken( {\n"), 0o600))

	before := moduleSourceFingerprint(root)
	ktest.RequireEqual(t, moduleSourceFingerprint(root), before)
	ktest.RequireNoError(t, os.WriteFile(path, []byte("package sample\nfunc stillBroken( {\n"), 0o600))
	ktest.RequireCondition(t, moduleSourceFingerprint(root) != before, "malformed Go source content must still invalidate the fingerprint")
}

func TestModuleSourceFingerprintIgnoresUnembeddedRuntimeFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(root, "library.go"), []byte("package sample\n"), 0o600))
	before := moduleSourceFingerprint(root)
	for name, contents := range map[string]string{
		"workflow.nflow":                 "@require example.invalid/one v1.0.0\n",
		"docs/README.md":                 "local module documentation\n",
		".flow-state/run.json":           "{\"status\":\"complete\"}\n",
		"out.txt":                        "runtime output\n",
		"assets/unreferenced-config.yml": "option: value\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		ktest.RequireNoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		ktest.RequireNoError(t, os.WriteFile(path, []byte(contents), 0o600))
	}
	ktest.RequireEqual(t, moduleSourceFingerprint(root), before)
}

func TestWalkModuleFilesDefersUnselectedFileMetadata(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(root, "library.go"), []byte("package sample\n"), 0o600))
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(root, "README.md"), []byte("documentation\n"), 0o600))

	scan, err := walkModuleFiles(root, filepath.Join(root, "cache"))
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, len(scan.fileInfos), 0)
	// A partially constructed scan may not have initialized its metadata cache.
	scan.fileInfos = nil
	_, included, err := scan.fileInfo("library.go")
	ktest.RequireNoError(t, err)
	ktest.RequireCondition(t, included, "regular Go source must remain selectable as a build input")
	ktest.RequireEqual(t, len(scan.fileInfos), 1)
	if _, statted := scan.fileInfos["README.md"]; statted {
		t.Fatal("unselected documentation file was statted")
	}
}

func TestModuleSourceFingerprintTracksOnlyMatchedEmbedAssets(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ktest.RequireNoError(t, os.MkdirAll(filepath.Join(root, "assets"), 0o700))
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(root, "library.go"), []byte("package sample\nimport _ \"embed\"\n//go:embed \"assets/*.nflow\"\nvar workflows embed.FS\n"), 0o600))
	matched := filepath.Join(root, "assets", "included.nflow")
	unmatched := filepath.Join(root, "assets", "unrelated.txt")
	ktest.RequireNoError(t, os.WriteFile(matched, []byte("first"), 0o600))
	ktest.RequireNoError(t, os.WriteFile(unmatched, []byte("unrelated"), 0o600))
	before := moduleSourceFingerprint(root)
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(root, "workflow.nflow"), []byte("not embedded"), 0o600))
	ktest.RequireNoError(t, os.WriteFile(unmatched, []byte("changed"), 0o600))
	ktest.RequireEqual(t, moduleSourceFingerprint(root), before)
	ktest.RequireNoError(t, os.WriteFile(matched, []byte("second"), 0o600))
	ktest.RequireCondition(t, moduleSourceFingerprint(root) != before, "editing a matched go:embed asset must invalidate the fingerprint")
}

func TestRequirementsFromHarnessArgsHandlesEmptyDataAndDirectories(t *testing.T) {
	if got, err := requirementsFromHarnessArgs(t.Context(), nil); err != nil || len(got) != 0 {
		t.Fatalf("empty harness args returned requirements=%#v err=%v", got, err)
	}
	root := t.TempDir()
	data := filepath.Join(root, "input.txt")
	if err := os.WriteFile(data, []byte("not NFlow source"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := requirementsFromHarnessArgs(t.Context(), []string{"run", data}); err != nil || len(got) != 0 {
		t.Fatalf("data argument returned requirements=%#v err=%v", got, err)
	}
	flow := filepath.Join(root, "workflow.nflow")
	if err := os.WriteFile(flow, []byte("@require example.org/team/alpha v1.0.0 { timeout: \"5s\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := requirementsFromHarnessArgs(t.Context(), []string{"lint", root})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Import != "example.org/team/alpha" || got[0].Options["timeout"] != "5s" {
		t.Fatalf("directory requirements = %#v, want alpha with timeout option", got)
	}
}

func TestModuleSourceFingerprintIgnoresMtime(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "library.go")
	ktest.RequireNoError(t, os.WriteFile(path, []byte("package example"), 0o600))
	before := moduleSourceFingerprint(root)
	stamp := time.Unix(1_700_000_000, 0)
	ktest.RequireNoError(t, os.Chtimes(path, stamp, stamp))
	ktest.RequireEqual(t, moduleSourceFingerprint(root), before)
}

func TestModuleSourceFingerprintFileSet(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "first.go")
	ktest.RequireNoError(t, os.WriteFile(path, []byte("package example"), 0o600))
	before := moduleSourceFingerprint(root)
	renamed := filepath.Join(root, "other.go")
	ktest.RequireNoError(t, os.Rename(path, renamed))
	ktest.RequireCondition(t, moduleSourceFingerprint(root) != before, "rename must invalidate fingerprint")
	before = moduleSourceFingerprint(root)
	ktest.RequireNoError(t, os.WriteFile(path, []byte("package example"), 0o600))
	ktest.RequireCondition(t, moduleSourceFingerprint(root) != before, "addition must invalidate fingerprint")
	ktest.RequireNoError(t, os.Remove(path))
	ktest.RequireEqual(t, moduleSourceFingerprint(root), before)
}

func TestModuleSourceFingerprintIgnoresGitButTracksNodeModulesCode(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	before := moduleSourceFingerprint(root)
	gitDir := filepath.Join(root, ".git")
	ktest.RequireNoError(t, os.MkdirAll(gitDir, 0o700))
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(gitDir, "ignored.go"), []byte("ignored"), 0o600))
	ktest.RequireEqual(t, moduleSourceFingerprint(root), before)

	nodeModules := filepath.Join(root, "node_modules")
	ktest.RequireNoError(t, os.MkdirAll(nodeModules, 0o700))
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(nodeModules, "source.go"), []byte("package source\nconst Value = 1\n"), 0o600))
	ktest.RequireCondition(t, moduleSourceFingerprint(root) != before, "Go source in node_modules must invalidate the fingerprint because it can be imported")
}

func TestModuleSourceFingerprintMissingRootStableAndTracksCreation(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing")
	first := moduleSourceFingerprint(missing)
	ktest.RequireEqual(t, moduleSourceFingerprint(missing), first)
	ktest.RequireNoError(t, os.MkdirAll(missing, 0o700))
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(missing, "source.go"), []byte("package source\nconst Value = 1\n"), 0o600))
	ktest.RequireCondition(t, moduleSourceFingerprint(missing) != first, "a newly available module root must invalidate the absent-root fingerprint")
}

func TestModuleSourceFingerprintUnreadableRootNotReusable(t *testing.T) {
	t.Parallel()
	// Filesystem APIs reject NUL in a path; build it as a separate component so
	// the intentionally invalid test path is not mistaken for a path separator.
	invalidName := "invalid" + string(rune(0)) + "root"
	invalid := filepath.Join(t.TempDir(), invalidName)
	first := moduleSourceFingerprint(invalid)
	second := moduleSourceFingerprint(invalid)
	ktest.RequireCondition(t, first != second, "non-missing scan failures must not yield a reusable fingerprint")
}

func TestHarnessKeyLocalModuleContent(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "library.go")
	ktest.RequireNoError(t, os.WriteFile(path, []byte("package first"), 0o600))
	stamp := time.Unix(1_700_000_000, 0)
	ktest.RequireNoError(t, os.Chtimes(path, stamp, stamp))
	reqs := []require.Requirement{{Import: "example.invalid/local", LocalPath: root}}
	before := harnessKey(reqs, "")
	ktest.RequireNoError(t, os.WriteFile(path, []byte("package other"), 0o600))
	ktest.RequireNoError(t, os.Chtimes(path, stamp, stamp))
	ktest.RequireCondition(t, harnessKey(reqs, "") != before, "local content change must invalidate runner key")
}

func TestModuleSourceFingerprintExcludesHarnessCache(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "cache")
	t.Setenv(harnessCacheEnv, cache)
	before := moduleSourceFingerprint(root)
	ktest.RequireNoError(t, os.MkdirAll(cache, 0o700))
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(cache, "runner"), []byte("compiled runner"), 0o600))
	ktest.RequireEqual(t, moduleSourceFingerprint(root), before)
}

func TestModuleSourceFingerprintSymlinkRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "library.go")
	ktest.RequireNoError(t, os.WriteFile(path, []byte("package first"), 0o600))
	link := filepath.Join(t.TempDir(), "source")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	before := moduleSourceFingerprint(link)
	ktest.RequireEqual(t, before, moduleSourceFingerprint(root))
	ktest.RequireNoError(t, os.WriteFile(path, []byte("package other"), 0o600))
	ktest.RequireCondition(t, moduleSourceFingerprint(link) != before, "symlinked root must track target content")
}

func TestHarnessCacheSameMtimeEmbeddedAsset(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration harness build in short mode")
	}
	t.Setenv("GOWORK", "off")
	root := t.TempDir()
	t.Setenv(harnessCacheEnv, filepath.Join(root, "cache"))
	local := filepath.Join(root, "cacheedit")
	ktest.RequireNoError(t, os.MkdirAll(filepath.Join(local, "testdata"), 0o700))
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(local, "go.mod"), []byte("module example.invalid/cacheedit\ngo 1.26.9\n"), 0o600))
	library := `package cacheedit

import (
	"context"
	_ "embed"
	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

//go:embed testdata/version.txt
var version string

func init() { compiler.Register("cacheedit", Bundle) }

func Bundle(_ map[string]string) compiler.Bundle {
	act := action.New("cacheedit.version", func(_ context.Context, _ map[string]any) (map[string]any, error) {
		return map[string]any{"version": version}, nil
	}).Build()
	return compiler.Bundle{ID: "cacheedit", Libraries: []action.Library{{Name: "cacheedit", Actions: []action.AnyAction{act}}}}
}
`
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(local, "library.go"), []byte(library), 0o600))
	asset := filepath.Join(local, "testdata", "version.txt")
	flow := filepath.Join(root, "main.nflow")
	stamp := time.Unix(1_700_000_000, 0)
	var previous string
	for _, version := range []string{"v1", "v2"} {
		ktest.RequireNoError(t, os.WriteFile(asset, []byte(version), 0o600))
		ktest.RequireNoError(t, os.Chtimes(asset, stamp, stamp))
		source := "@require ./cacheedit\n@assert: result.version == \"" + version + "\"\n{} -> cacheedit.version\n"
		ktest.RequireNoError(t, os.WriteFile(flow, []byte(source), 0o600))
		reqs, err := SourceRequires(t.Context(), flow)
		ktest.RequireNoError(t, err)
		bin, err := EnsureHarnessContext(t.Context(), reqs, flow)
		ktest.RequireNoError(t, err)
		if previous != "" {
			ktest.RequireCondition(t, bin != previous, "embedded edit must choose a new runner")
		}
		cached, err := EnsureHarnessContext(t.Context(), reqs, flow)
		ktest.RequireNoError(t, err)
		ktest.RequireEqual(t, cached, bin)
		ktest.RequireEqual(t, ExecHarnessContext(t.Context(), bin, []string{"run", flow}), 0)
		previous = bin
	}
}

func TestModuleSourceFingerprintCacheRootEqualsSource(t *testing.T) {
	root := t.TempDir()
	t.Setenv(harnessCacheEnv, root)
	path := filepath.Join(root, "library.go")
	ktest.RequireNoError(t, os.WriteFile(path, []byte("package first"), 0o600))
	before := moduleSourceFingerprint(root)
	ktest.RequireNoError(t, os.WriteFile(path, []byte("package other"), 0o600))
	ktest.RequireCondition(t, moduleSourceFingerprint(root) != before, "cache root must never hide source changes")
}
