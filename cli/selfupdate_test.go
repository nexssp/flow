package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func selfUpdateTestArchive(t *testing.T, binary []byte) []byte {
	t.Helper()
	if runtime.GOOS == windowsOS {
		return fakeZipArchive(t, "nflow.exe", binary)
	}
	return fakeArchive(t, binary)
}

func fakeZipArchive(t *testing.T, name string, binary []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	file, err := writer.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(binary); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func selfUpdateTestManifest(archiveName string, archive []byte) []byte {
	sum := sha256.Sum256(archive)
	return []byte(hex.EncodeToString(sum[:]) + "  " + archiveName + "\n")
}

// newSelfUpdateTestServer serves a stable GitHub Releases API response plus
// the archive and checksum manifest for the current test platform.
func newSelfUpdateTestServer(t *testing.T, version string, binary []byte) (server *httptest.Server, archive []byte) {
	t.Helper()
	archiveName, checksumName, _ := selfUpdateAssetResolver(version, runtime.GOOS, runtime.GOARCH)
	archive = selfUpdateTestArchive(t, binary)
	manifest := selfUpdateTestManifest(archiveName, archive)
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: version,
				Assets: []releaseAsset{
					{Name: archiveName, BrowserDownloadURL: server.URL + "/assets/" + archiveName},
					{Name: checksumName, BrowserDownloadURL: server.URL + "/assets/" + checksumName},
				},
			})
		case "/assets/" + archiveName:
			_, _ = w.Write(archive)
		case "/assets/" + checksumName:
			_, _ = w.Write(manifest)
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(server.Close)
	return server, archive
}

func withSelfUpdateAPI(t *testing.T, baseURL string) {
	t.Helper()
	previous := selfUpdateAPIURL
	selfUpdateAPIURL = baseURL
	t.Cleanup(func() { selfUpdateAPIURL = previous })
}

func writeOldBinaryForTest(t *testing.T, target string) {
	t.Helper()
	if err := os.WriteFile(target, []byte("old-binary"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSelfUpdateInstallsVerifiedReleaseBinary(t *testing.T) {
	const version = "v0.140.0"
	binary := []byte("new-nflow-binary")
	server, _ := newSelfUpdateTestServer(t, version, binary)
	withSelfUpdateAPI(t, server.URL)

	target := filepath.Join(t.TempDir(), "nflow")
	writeOldBinaryForTest(t, target)
	installed, err := installSelfUpdateBinary(context.Background(), target)
	if err != nil {
		t.Fatalf("installSelfUpdateBinary() error = %v", err)
	}
	if installed != version {
		t.Fatalf("installed version = %q, want %q", installed, version)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, binary) {
		t.Fatalf("installed binary = %q, want %q", got, binary)
	}
}

func TestSelfUpdateRejectsChecksumMismatch(t *testing.T) {
	const version = "v0.140.0"
	archiveName, checksumName, _ := selfUpdateAssetResolver(version, runtime.GOOS, runtime.GOARCH)
	archive := selfUpdateTestArchive(t, []byte("new-nflow-binary"))
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: version,
				Assets: []releaseAsset{
					{Name: archiveName, BrowserDownloadURL: server.URL + "/assets/" + archiveName},
					{Name: checksumName, BrowserDownloadURL: server.URL + "/assets/" + checksumName},
				},
			})
		case "/assets/" + archiveName:
			_, _ = w.Write(archive)
		case "/assets/" + checksumName:
			_, _ = w.Write([]byte(strings.Repeat("0", 64) + "  " + archiveName + "\n"))
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(server.Close)
	withSelfUpdateAPI(t, server.URL)

	target := filepath.Join(t.TempDir(), "nflow")
	writeOldBinaryForTest(t, target)
	if _, err := installSelfUpdateBinary(context.Background(), target); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("installSelfUpdateBinary() error = %v, want checksum mismatch", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old-binary" {
		t.Fatalf("target changed after failed checksum: %q", got)
	}
}

func TestIsNewerStableRelease(t *testing.T) {
	cases := []struct {
		name      string
		installed string
		candidate string
		want      bool
	}{
		{"older release", "v0.139.0", "v0.139.1", true},
		{"same release", "v0.139.1", "v0.139.1", false},
		{"newer release", "v0.139.2", "v0.139.1", false},
		{"dev build never compares", "dev", "v0.139.1", false},
		{"devel build never compares", "(devel)", "v0.139.1", false},
		{"dirty build never compares", "v0.139.0-dirty", "v0.139.1", false},
		{"pseudo version never compares", "v0.0.0-20260101000000-abcdef123456", "v0.139.1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isNewerStableRelease(tc.installed, tc.candidate); got != tc.want {
				t.Fatalf("isNewerStableRelease(%q, %q) = %v, want %v", tc.installed, tc.candidate, got, tc.want)
			}
		})
	}
}

func TestPlanSelfUpdate(t *testing.T) {
	cases := []struct {
		name    string
		current string
		commit  string
		latest  string
		force   bool
		want    selfUpdateAction
	}{
		{"older release installs", "v0.139.0", "abc123", "v0.139.1", false, selfUpdateInstall},
		{"same release is up to date", "v0.139.1", "abc123", "v0.139.1", false, selfUpdateUpToDate},
		{"newer release is up to date", "v0.139.2", "abc123", "v0.139.1", false, selfUpdateUpToDate},
		{"force reinstalls same release", "v0.139.1", "abc123", "v0.139.1", true, selfUpdateReinstall},
		{"force still upgrades older release", "v0.139.0", "abc123", "v0.139.1", true, selfUpdateInstall},
		{"dev build always installs", "dev", "unknown", "v0.139.1", false, selfUpdateInstall},
		{"dirty release build always installs", "v0.139.1", "abc123-dirty", "v0.139.1", false, selfUpdateInstall},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := planSelfUpdate(tc.current, tc.commit, tc.latest, tc.force); got != tc.want {
				t.Fatalf("planSelfUpdate(%q, %q, %q, %v) = %v, want %v", tc.current, tc.commit, tc.latest, tc.force, got, tc.want)
			}
		})
	}
}

func TestSelfUpdateMessages(t *testing.T) {
	cases := []struct {
		name       string
		action     selfUpdateAction
		current    string
		latest     string
		executable string
		wantBefore string
		wantAfter  string
	}{
		{
			name:       "update",
			action:     selfUpdateInstall,
			current:    "v0.139.0",
			latest:     "v0.139.1",
			executable: `J:\go\bin\nflow.exe`,
			wantBefore: "updating nflow v0.139.0 -> v0.139.1...\n",
			wantAfter:  "✓ updated nflow: v0.139.0 -> v0.139.1 (J:\\go\\bin\\nflow.exe)\n",
		},
		{
			name:       "dev build",
			action:     selfUpdateInstall,
			current:    "dev",
			latest:     "v0.139.1",
			executable: "/usr/local/bin/nflow",
			wantBefore: "updating nflow dev -> v0.139.1...\n",
			wantAfter:  "✓ updated nflow: dev -> v0.139.1 (/usr/local/bin/nflow)\n",
		},
		{
			name:       "dirty build of same release",
			action:     selfUpdateInstall,
			current:    "v0.139.1",
			latest:     "v0.139.1",
			executable: "/usr/local/bin/nflow",
			wantBefore: "reinstalling nflow v0.139.1 (latest v0.139.1)...\n",
			wantAfter:  "✓ reinstalled nflow v0.139.1 (/usr/local/bin/nflow)\n",
		},
		{
			name:       "reinstall",
			action:     selfUpdateReinstall,
			current:    "v0.139.1",
			latest:     "v0.139.1",
			executable: "/usr/local/bin/nflow",
			wantBefore: "reinstalling nflow v0.139.1 (latest v0.139.1)...\n",
			wantAfter:  "✓ reinstalled nflow v0.139.1 (/usr/local/bin/nflow)\n",
		},
		{
			name:       "up to date",
			action:     selfUpdateUpToDate,
			current:    "v0.139.1",
			latest:     "v0.139.1",
			wantBefore: "nflow v0.139.1 is already up to date (latest v0.139.1).\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := describeSelfUpdate(tc.action, tc.current, tc.latest); got != tc.wantBefore {
				t.Fatalf("describeSelfUpdate() = %q, want %q", got, tc.wantBefore)
			}
			if tc.wantAfter != "" {
				if got := selfUpdateSuccessMessage(tc.action, tc.current, tc.latest, tc.executable); got != tc.wantAfter {
					t.Fatalf("selfUpdateSuccessMessage() = %q, want %q", got, tc.wantAfter)
				}
			}
		})
	}
}

func TestParseSelfUpArgs(t *testing.T) {
	opts, ok := parseSelfUpArgs([]string{"--from-source", "--force"})
	if !ok || !opts.FromSource || !opts.Force {
		t.Fatalf("parseSelfUpArgs() = %#v, %v", opts, ok)
	}
	if _, ok := parseSelfUpArgs([]string{"--unknown"}); ok {
		t.Fatal("parseSelfUpArgs() accepted an unknown flag")
	}
}

func TestReplaceRunningExecutableSwapsBinaryAndRemovesBackup(t *testing.T) {
	target := filepath.Join(t.TempDir(), "nflow")
	writeOldBinaryForTest(t, target)

	if err := replaceRunningExecutable(context.Background(), target, []byte("new-binary")); err != nil {
		t.Fatalf("replaceRunningExecutable() error = %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new-binary" {
		t.Fatalf("target = %q, want new-binary", got)
	}
	for _, suffix := range []string{executableStagingSuffix, executableBackupSuffix} {
		if _, err := os.Stat(target + suffix); !os.IsNotExist(err) {
			t.Errorf("%s%s still exists after replacement (stat err = %v)", target, suffix, err)
		}
	}
}

func TestReplaceRunningExecutableCleansStaleSwapFiles(t *testing.T) {
	target := filepath.Join(t.TempDir(), "nflow")
	writeOldBinaryForTest(t, target)
	for _, suffix := range []string{executableStagingSuffix, executableBackupSuffix} {
		if err := os.WriteFile(target+suffix, []byte("stale"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := replaceRunningExecutable(context.Background(), target, []byte("new-binary")); err != nil {
		t.Fatalf("replaceRunningExecutable() error = %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new-binary" {
		t.Fatalf("target = %q, want new-binary", got)
	}
	for _, suffix := range []string{executableStagingSuffix, executableBackupSuffix} {
		if _, err := os.Stat(target + suffix); !os.IsNotExist(err) {
			t.Errorf("stale %s%s still exists (stat err = %v)", target, suffix, err)
		}
	}
}

func TestReplaceRunningExecutableWithoutExistingTarget(t *testing.T) {
	target := filepath.Join(t.TempDir(), "nflow")
	if err := replaceRunningExecutable(context.Background(), target, []byte("new-binary")); err != nil {
		t.Fatalf("replaceRunningExecutable() error = %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new-binary" {
		t.Fatalf("target = %q, want new-binary", got)
	}
}

func TestReplaceRunningExecutableHonorsCanceledContext(t *testing.T) {
	target := filepath.Join(t.TempDir(), "nflow")
	writeOldBinaryForTest(t, target)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := replaceRunningExecutable(ctx, target, []byte("new-binary")); err == nil {
		t.Fatal("replaceRunningExecutable() succeeded with a canceled context")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old-binary" {
		t.Fatalf("target changed with canceled context: %q", got)
	}
}
