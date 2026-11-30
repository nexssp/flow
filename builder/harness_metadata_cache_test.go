package builder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func TestGoBuildConfigFingerprintCachesSuccessfulOutput(t *testing.T) {
	t.Setenv(harnessCacheEnv, t.TempDir())
	t.Setenv("GOFLAGS", "")

	calls := 0
	runGo := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls++
		if len(args) < 2 || args[0] != "env" || args[1] != "-json" {
			return nil, fmt.Errorf("unexpected Go command: %v", args)
		}
		values := make(map[string]string, len(harnessGoBuildConfigFields))
		for _, field := range harnessGoBuildConfigFields {
			values[field] = "test-" + field
		}
		values["GOFLAGS"] = os.Getenv("GOFLAGS")
		return json.Marshal(values)
	}

	first, err := goBuildConfigFingerprintWithRunner(t.Context(), runGo)
	ktest.RequireNoError(t, err)
	second, err := goBuildConfigFingerprintWithRunner(t.Context(), runGo)
	ktest.RequireNoError(t, err)
	if first != second {
		t.Fatalf("cached fingerprint changed: first=%s second=%s", first, second)
	}
	if calls != 1 {
		t.Fatalf("go env calls = %d, want 1 after cache hit", calls)
	}

	t.Setenv("GOFLAGS", "-tags=nflow-metadata-cache-test")
	third, err := goBuildConfigFingerprintWithRunner(t.Context(), runGo)
	ktest.RequireNoError(t, err)
	if third == first {
		t.Fatal("fingerprint did not change with GOFLAGS")
	}
	if calls != 2 {
		t.Fatalf("go env calls = %d after GOFLAGS changed, want 2", calls)
	}
}

func TestGoBuildConfigFingerprintReusesAcrossVolatileEnvironmentChanges(t *testing.T) {
	cacheRoot := t.TempDir()
	t.Setenv(harnessCacheEnv, cacheRoot)
	t.Setenv("GOFLAGS", "")
	for _, variable := range []struct {
		name  string
		value string
	}{
		{name: "PWD", value: "/first/working/directory"},
		{name: "OLDPWD", value: "/previous/working/directory"},
		{name: "SHLVL", value: "1"},
		{name: "_", value: "/first/command"},
		{name: "TMPDIR", value: "/first/temporary/directory"},
		{name: "NFLOW_SESSION_ID", value: "first-session"},
		{name: "TRACEPARENT", value: "00-first-trace"},
	} {
		t.Setenv(variable.name, variable.value)
	}

	calls := 0
	runGo := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls++
		if len(args) < 2 || args[0] != "env" || args[1] != "-json" {
			return nil, fmt.Errorf("unexpected Go command: %v", args)
		}
		values := make(map[string]string, len(harnessGoBuildConfigFields))
		for _, field := range harnessGoBuildConfigFields {
			values[field] = "test-" + field
		}
		return json.Marshal(values)
	}

	first, err := goBuildConfigFingerprintWithRunner(t.Context(), runGo)
	ktest.RequireNoError(t, err)
	for _, variable := range []struct {
		name  string
		value string
	}{
		{name: "PWD", value: "/second/working/directory"},
		{name: "OLDPWD", value: "/another/working/directory"},
		{name: "SHLVL", value: "3"},
		{name: "_", value: "/second/command"},
		{name: "TMPDIR", value: "/second/temporary/directory"},
		{name: "NFLOW_SESSION_ID", value: "second-session"},
		{name: "TRACEPARENT", value: "00-second-trace"},
	} {
		t.Setenv(variable.name, variable.value)
	}
	second, err := goBuildConfigFingerprintWithRunner(t.Context(), runGo)
	ktest.RequireNoError(t, err)
	if second != first {
		t.Fatalf("fingerprint changed across volatile environment updates: first=%s second=%s", first, second)
	}
	if calls != 1 {
		t.Fatalf("go env calls = %d after volatile environment changes, want 1 cache hit", calls)
	}

	entries, err := os.ReadDir(filepath.Join(cacheRoot, "metadata", "go-build-config-v1"))
	ktest.RequireNoError(t, err)
	if len(entries) != 1 {
		t.Fatalf("metadata cache files = %d after volatile environment changes, want 1", len(entries))
	}
}

func TestGoBuildConfigFingerprintDoesNotCacheFailures(t *testing.T) {
	t.Setenv(harnessCacheEnv, t.TempDir())
	calls := 0
	runGo := func(context.Context, string, ...string) ([]byte, error) {
		calls++
		switch calls {
		case 1:
			return []byte("not json"), nil
		case 2:
			return nil, errors.New("temporary go env failure")
		default:
			values := make(map[string]string, len(harnessGoBuildConfigFields))
			for _, field := range harnessGoBuildConfigFields {
				values[field] = "valid-" + field
			}
			return json.Marshal(values)
		}
	}

	if _, err := goBuildConfigFingerprintWithRunner(t.Context(), runGo); err == nil || !strings.Contains(err.Error(), "decode Go build configuration") {
		t.Fatalf("malformed output error = %v", err)
	}
	if _, err := goBuildConfigFingerprintWithRunner(t.Context(), runGo); err == nil || !strings.Contains(err.Error(), "temporary go env failure") {
		t.Fatalf("runner error = %v", err)
	}
	if _, err := goBuildConfigFingerprintWithRunner(t.Context(), runGo); err != nil {
		t.Fatalf("retry after failures: %v", err)
	}
	if _, err := goBuildConfigFingerprintWithRunner(t.Context(), func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("runner called after a successful metadata result was cached")
		return nil, nil
	}); err != nil {
		t.Fatalf("cached result: %v", err)
	}
	if calls != 3 {
		t.Fatalf("go env calls = %d, want 3 (malformed, failed, then successful)", calls)
	}
}

func TestGoBuildConfigFingerprintHonorsCanceledContextOnCacheHit(t *testing.T) {
	t.Setenv(harnessCacheEnv, t.TempDir())
	values := make(map[string]string, len(harnessGoBuildConfigFields))
	for _, field := range harnessGoBuildConfigFields {
		values[field] = "cached-" + field
	}
	if _, err := goBuildConfigFingerprintWithRunner(t.Context(), func(context.Context, string, ...string) ([]byte, error) {
		return json.Marshal(values)
	}); err != nil {
		t.Fatalf("prime Go environment cache: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := goBuildConfigFingerprintWithRunner(ctx, func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("runner called for canceled context")
		return nil, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context error = %v, want context.Canceled", err)
	}
}

func TestRemoteProviderCacheReusesExactPinsAndInvalidatesInputs(t *testing.T) {
	t.Setenv(harnessCacheEnv, t.TempDir())
	query := remotePackageQuery{packagePath: "example.invalid/repo/nexssflow", version: "v1.2.3"}
	calls := 0
	selectedVersion := ""
	runGo := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls++
		switch args[0] {
		case "get":
			for _, arg := range args[1:] {
				_, version, ok := strings.Cut(arg, "@")
				if ok {
					selectedVersion = version
				}
			}
			return nil, nil
		case "list":
			var output strings.Builder
			for _, packagePath := range args[2:] {
				fmt.Fprintf(&output, `{"ImportPath":%q,"Module":{"Path":"example.invalid/repo","Version":%q}}`+"\n", packagePath, selectedVersion)
			}
			return []byte(output.String()), nil
		default:
			return nil, fmt.Errorf("unexpected Go command %q", args[0])
		}
	}

	for range 2 {
		providers, err := resolveRemotePackageProvidersCached(t.Context(), []remotePackageQuery{query}, "", "v1.0.0", "", runGo)
		if err != nil {
			t.Fatalf("resolve pinned remote requirement: %v", err)
		}
		if got := providers[query]; got != (remotePackageProvider{path: "example.invalid/repo", version: "v1.2.3"}) {
			t.Fatalf("provider = %+v", got)
		}
	}
	if calls != 2 {
		t.Fatalf("Go commands after repeated pin = %d, want 2 (one get and one list)", calls)
	}

	// Resolver module changes invalidate the entry.
	if _, err := resolveRemotePackageProvidersCached(t.Context(), []remotePackageQuery{query}, "", "v1.1.0", "", runGo); err != nil {
		t.Fatalf("resolve with changed driver version: %v", err)
	}
	if calls != 4 {
		t.Fatalf("Go commands after driver version changed = %d, want 4", calls)
	}

	// Environment changes also invalidate the entry.
	t.Setenv("GOPROXY", "file:///cache-invalidation-test")
	if _, err := resolveRemotePackageProvidersCached(t.Context(), []remotePackageQuery{query}, "", "v1.0.0", "", runGo); err != nil {
		t.Fatalf("resolve with changed Go environment: %v", err)
	}
	if calls != 6 {
		t.Fatalf("Go commands after Go environment changed = %d, want 6", calls)
	}
}

func TestRemoteProviderCacheOnlyCachesExactSemVerPins(t *testing.T) {
	for _, test := range []struct {
		version string
		want    bool
	}{
		{version: "v1.2.3", want: true},
		{version: "v1.2.3-rc.1", want: true},
		{version: "v1.2.3+incompatible", want: true},
		{version: "v1.2", want: false},
		{version: "v1.2.3+metadata", want: false},
		{version: "latest", want: false},
		{version: "main", want: false},
	} {
		t.Run(test.version, func(t *testing.T) {
			if got := isExactSemverPin(test.version); got != test.want {
				t.Fatalf("isExactSemverPin(%q) = %t, want %t", test.version, got, test.want)
			}
		})
	}
}

func TestRemoteProviderCacheDoesNotStoreErrorsOrIgnoreCancellation(t *testing.T) {
	t.Setenv(harnessCacheEnv, t.TempDir())
	query := remotePackageQuery{packagePath: "example.invalid/repo/nexssflow", version: "v1.4.0"}
	calls := 0
	runGo := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls++
		if args[0] == "get" && calls == 1 {
			return nil, errors.New("temporary proxy failure")
		}
		if args[0] == "get" {
			return nil, nil
		}
		return []byte(`{"ImportPath":"example.invalid/repo/nexssflow","Module":{"Path":"example.invalid/repo","Version":"v1.4.0"}}`), nil
	}
	if _, err := resolveRemotePackageProvidersCached(t.Context(), []remotePackageQuery{query}, "", "v1.0.0", "", runGo); err == nil || !strings.Contains(err.Error(), "temporary proxy failure") {
		t.Fatalf("first provider resolution error = %v", err)
	}
	if _, err := resolveRemotePackageProvidersCached(t.Context(), []remotePackageQuery{query}, "", "v1.0.0", "", runGo); err != nil {
		t.Fatalf("retry after resolver failure: %v", err)
	}
	if calls != 3 {
		t.Fatalf("Go calls after retry = %d, want failed get plus successful get/list", calls)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := resolveRemotePackageProvidersCached(ctx, []remotePackageQuery{query}, "", "v1.0.0", "", func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("runner called for canceled cached lookup")
		return nil, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled provider lookup error = %v, want context.Canceled", err)
	}
}

func TestRemoteProviderCacheKeyTracksLocalReplacementGoMod(t *testing.T) {
	cacheRoot := t.TempDir()
	driverRoot := filepath.Join(cacheRoot, "driver")
	if err := os.MkdirAll(driverRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	goModPath := filepath.Join(driverRoot, "go.mod")
	if err := os.WriteFile(goModPath, []byte("module example.invalid/driver\n\ngo 1.27.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	query := []remotePackageQuery{{packagePath: "example.invalid/repo/nexssflow", version: "v1.2.3"}}
	first, ok := remoteProviderCacheKey(query, driverRoot, "v1.0.0", "")
	if !ok {
		t.Fatal("could not compute first cache key")
	}
	if err := os.WriteFile(goModPath, []byte("module example.invalid/driver\n\ngo 1.27.4\n\nrequire example.invalid/dep v1.2.3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, ok := remoteProviderCacheKey(query, driverRoot, "v1.0.0", "")
	if !ok {
		t.Fatal("could not compute second cache key")
	}
	if first == second {
		t.Fatal("cache key did not change when local replacement go.mod changed")
	}
}

func TestRemoteProviderCacheBypassesNonExactSelectors(t *testing.T) {
	t.Setenv(harnessCacheEnv, t.TempDir())
	query := remotePackageQuery{packagePath: "example.invalid/repo/nexssflow", version: "v1.2"}
	calls := 0
	runGo := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls++
		if args[0] == "get" {
			return nil, nil
		}
		return []byte(`{"ImportPath":"example.invalid/repo/nexssflow","Module":{"Path":"example.invalid/repo","Version":"v1.2"}}`), nil
	}
	for range 2 {
		if _, err := resolveRemotePackageProvidersCached(t.Context(), []remotePackageQuery{query}, "", "v1.0.0", "", runGo); err != nil {
			t.Fatalf("resolve moving selector: %v", err)
		}
	}
	if calls != 4 {
		t.Fatalf("Go commands for repeated moving selector = %d, want 4 (two get/list pairs)", calls)
	}
}

func TestRemoteProviderCacheBypassesLocalReplacementPackages(t *testing.T) {
	root := t.TempDir()
	replacement := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(fmt.Sprintf("module example.invalid/driver\n\ngo 1.27.4\n\nreplace example.invalid/unused => %s\nreplace example.invalid/repo => %s\n", filepath.ToSlash(replacement), filepath.ToSlash(replacement))), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(replacement, "go.mod"), []byte("module example.invalid/repo\n\ngo 1.27.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	localQuery := []remotePackageQuery{{packagePath: "example.invalid/repo/nexssflow", version: "v1.2.3"}}
	if _, ok := remoteProviderCacheKey(localQuery, root, "v1.0.0", ""); ok {
		t.Fatal("provider cache enabled for a package supplied by a local replacement")
	}
	remoteQuery := []remotePackageQuery{{packagePath: "example.invalid/other/nexssflow", version: "v1.2.3"}}
	if _, ok := remoteProviderCacheKey(remoteQuery, root, "v1.0.0", ""); !ok {
		t.Fatal("unrelated remote provider query was not cacheable")
	}
}
