package native_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

// Compare every file, including sidecars, rather than only checking bundles
// already present in SelftestBundles. The latter cannot catch an unregistered
// extension or a fixture accidentally placed outside its owning package.
func TestSelftest_RepositoryFixturesMatchEmbeddedFiles(t *testing.T) {
	embedded := make(map[string][]byte)
	// These fixtures need host-provided roots and therefore cannot run in the
	// stock native self-test bundle set. Their extension package tests embed
	// and execute them with explicit roots. Keep this exception file-exact so
	// additional host fixtures cannot silently escape a coverage decision.
	hostFixtures := map[string]bool{
		"config_runtime/nflows/load_json.nflow":          false,
		"config_runtime/nflows/load_json--settings.json": false,
		"config_runtime/nflows/load_yaml.nflow":          false,
		"config_runtime/nflows/load_yaml--settings.yml":  false,
		"embed/nflows/directory_embed.nflow":             false,
		"embed/nflows/host_root.nflow":                   false,
		"embed/nflows/host_root--terms.txt":              false,
		"embed/nflows/template_render--welcome.tmpl":     false,
		"embed/nflows/template_render.nflow":             false,
	}
	for _, bundle := range native.SelftestBundles() {
		ktest.RequireCondition(t, bundle.Fixtures != nil, "bundle %q has no fixtures", bundle.ID)
		err := fs.WalkDir(bundle.Fixtures, ".", func(p string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			key := path.Join(bundle.ID, p)
			ktest.RequireCondition(t, embedded[key] == nil, "duplicate embedded fixture %s", key)
			data, err := fs.ReadFile(bundle.Fixtures, p)
			if err != nil {
				return err
			}
			embedded[key] = data
			return nil
		})
		ktest.RequireNoError(t, err)
	}

	root := filepath.Join("..", "extensions")
	rootFS, err := os.OpenRoot(root)
	ktest.RequireNoError(t, err)
	t.Cleanup(func() { ktest.RequireNoError(t, rootFS.Close()) })
	count := 0
	err = filepath.WalkDir(root, func(p string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		if !strings.Contains(key, "/nflows/") {
			return nil
		}
		count++
		data, err := rootFS.ReadFile(rel)
		if err != nil {
			return err
		}
		if _, hostConfigured := hostFixtures[key]; hostConfigured {
			ktest.RequireCondition(t, len(data) > 0, "empty host fixture %s", key)
			hostFixtures[key] = true
			return nil
		}
		got, ok := embedded[key]
		ktest.RequireCondition(t, ok, "repository fixture %s is not embedded by a self-test bundle", key)
		ktest.RequireCondition(t, bytes.Equal(got, data), "embedded fixture %s differs from the repository", key)
		delete(embedded, key)
		return nil
	})
	ktest.RequireNoError(t, err)
	ktest.RequireCondition(t, count > 0, "repository fixture scan found no files")
	for key, found := range hostFixtures {
		ktest.RequireCondition(t, found, "host-configured fixture %s is missing", key)
	}
	for key := range embedded {
		t.Errorf("embedded fixture %s has no matching repository file", key)
	}
}

func TestSelftest_EmbeddedNFlowFixturesCompile(t *testing.T) {
	bundles := native.SelftestBundles()
	cfg, err := runner.BuildConfig(bundles)
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}

	compiled := 0
	for _, bundle := range bundles {
		if bundle.Fixtures == nil {
			continue
		}
		for _, section := range bundle.AllSelfTests() {
			for _, feature := range section.Features {
				prefix := bundle.ID + "/"
				if !strings.HasPrefix(feature.Source, prefix) {
					continue
				}
				relativeSource := strings.TrimPrefix(feature.Source, prefix)
				if !strings.HasSuffix(relativeSource, ".nflow") || feature.Skip != "" {
					continue
				}
				directory := t.TempDir()
				file := stageSelfTestFeature(t, directory, bundle.ID, feature)
				if file == "" {
					continue
				}
				_, compileErr := runner.Compile(t.Context(), cfg, feature.DSL, file)
				if feature.ExpectCompileError != "" {
					if compileErr == nil || !strings.Contains(compileErr.Error(), feature.ExpectCompileError) {
						t.Errorf("compile %s: got %v, want error containing %q", feature.Source, compileErr, feature.ExpectCompileError)
					}
					compiled++
					continue
				}
				if compileErr != nil {
					var skippable interface{ SelfTestSkipReason() string }
					if errors.As(compileErr, &skippable) && skippable.SelfTestSkipReason() != "" {
						t.Logf("skip %s: %s", feature.Source, skippable.SelfTestSkipReason())
						continue
					}
					t.Errorf("compile %s: %v", feature.Source, compileErr)
				}
				compiled++
			}
		}
	}
	if compiled == 0 {
		t.Fatal("no embedded .nflow fixtures were compiled")
	}
}

func TestSelftest_EmbeddedGoActionMultiHopDiagnosticHasSourcePosition(t *testing.T) {
	const sourcePath = "goactions/nflows/multihop_schema_type_rejects.nflow"
	bundles := native.SelftestBundles()
	var feature compiler.SelfTestFeature
	found := false
	for _, bundle := range bundles {
		if bundle.ID != "goactions" {
			continue
		}
		for _, section := range bundle.AllSelfTests() {
			for index := range section.Features {
				if section.Features[index].Source == sourcePath {
					feature = section.Features[index]
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if found {
			break
		}
	}
	if !found {
		t.Fatalf("selftest fixture %s was not discovered", sourcePath)
	}
	if feature.ExpectCompileError == "" {
		t.Fatalf("selftest fixture %s has no expected compile error", sourcePath)
	}
	cfg, err := runner.BuildConfig(bundles)
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	file := stageSelfTestFeature(t, t.TempDir(), "goactions", feature)
	if file == "" {
		t.Fatal("failed to stage multi-hop selftest fixture")
	}
	_, err = runner.Compile(t.Context(), cfg, feature.DSL, file)
	if err == nil || !strings.Contains(err.Error(), feature.ExpectCompileError) {
		t.Fatalf("compile error = %v, want diagnostic containing %q", err, feature.ExpectCompileError)
	}
	position, ok := compiler.PositionOf(err)
	line := "func InspectProfile(ctx context.Context, input relay.memory.Profile) (relay.memory.Profile, error) {"
	wantColumn := strings.Index(line, "relay.memory.Profile") + 1
	if !ok || filepath.Base(position.File) != filepath.Base(sourcePath) || position.Line != 7 || position.Col != wantColumn {
		t.Fatalf("multi-hop error position = %#v (found %t), want %s:7:%d; error: %v", position, ok, filepath.Base(sourcePath), wantColumn, err)
	}
}

func stageSelfTestFeature(t *testing.T, directory, bundleID string, feature compiler.SelfTestFeature) string {
	t.Helper()
	prefix := bundleID + "/"
	relativeSource, ok := strings.CutPrefix(feature.Source, prefix)
	if !ok || !fs.ValidPath(relativeSource) {
		t.Errorf("fixture %s has invalid source path for bundle %q", feature.Source, bundleID)
		return ""
	}
	file := filepath.Join(directory, filepath.FromSlash(relativeSource))
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Errorf("create fixture directory for %s: %v", feature.Source, err)
		return ""
	}
	if err := os.WriteFile(file, []byte(feature.DSL), 0o600); err != nil {
		t.Errorf("write fixture %s: %v", feature.Source, err)
		return ""
	}
	for name, content := range feature.Files {
		if !fs.ValidPath(name) {
			t.Errorf("fixture %s has invalid sidecar path %q", feature.Source, name)
			continue
		}
		targetRoot := filepath.Dir(file)
		if includedPath, included := strings.CutPrefix(name, prefix); included {
			name = includedPath
			targetRoot = directory
		}
		target := filepath.Join(targetRoot, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			t.Errorf("create sidecar directory for %s: %v", name, err)
			continue
		}
		if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
			t.Errorf("write sidecar %s for %s: %v", name, feature.Source, err)
		}
	}
	return file
}
