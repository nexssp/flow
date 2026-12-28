package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nexssp/kernel/xfs"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"

	"github.com/nexssp/flow/builder"
)

// selfUpdateClient is the HTTP client used to fetch release metadata and
// release archives for `nflow update` and `nflow self up`.
var selfUpdateClient = &http.Client{Timeout: 5 * time.Minute}

// selfUpdateAPIURL is the GitHub Releases API base used by the installer.
// Tests override it with a local httptest server.
var selfUpdateAPIURL = githubReleaseAPI

// selfUpdateAssetResolver resolves the current platform's release archive,
// checksum manifest, and binary name from a release version.
func selfUpdateAssetResolver(version, goos, goarch string) (archiveName, checksumName, binaryName string) {
	resolver := &toolchainResolver{goos: goos, goarch: goarch}
	return resolver.platformNames(version)
}

// selfUpdateFetcher is the subset of the toolchain resolver used to fetch
// trusted release assets. It keeps the HTTPS/GitHub-host validation and the
// per-response size cap in one place.
func newSelfUpdateFetcher() *toolchainResolver {
	return &toolchainResolver{
		apiURL: selfUpdateAPIURL,
		client: selfUpdateClient,
		goos:   runtime.GOOS,
		goarch: runtime.GOARCH,
	}
}

// fetchLatestStableRelease returns the latest published stable GitHub release.
func fetchLatestStableRelease(ctx context.Context, fetcher *toolchainResolver) (githubRelease, string, error) {
	data, err := fetcher.get(ctx, strings.TrimRight(fetcher.apiURL, "/")+"/latest")
	if err != nil {
		return githubRelease{}, "", fmt.Errorf("lookup latest GitHub release: %w", err)
	}
	var release githubRelease
	if err := json.Unmarshal(data, &release); err != nil {
		return githubRelease{}, "", fmt.Errorf("decode latest GitHub release: %w", err)
	}
	version := releaseVersion(release.TagName)
	if release.Draft || release.Prerelease || version == "" || semver.Prerelease(version) != "" {
		return githubRelease{}, "", errors.New("GitHub did not return a stable semantic release tag")
	}
	return release, version, nil
}

// downloadVerifiedReleaseBinary downloads the release archive for version,
// verifies it against the published checksum manifest, extracts the nflow
// executable, and returns the raw binary bytes.
func downloadVerifiedReleaseBinary(ctx context.Context, fetcher *toolchainResolver, release githubRelease, version string) ([]byte, error) {
	archiveName, checksumName, binaryName := fetcher.platformNames(version)
	var archiveURL, checksumURL string
	for i := range release.Assets {
		switch release.Assets[i].Name {
		case archiveName:
			archiveURL = release.Assets[i].BrowserDownloadURL
		case checksumName:
			checksumURL = release.Assets[i].BrowserDownloadURL
		}
	}
	if archiveURL == "" || checksumURL == "" {
		return nil, fmt.Errorf("release %s is missing required assets %q or %q for %s/%s", version, archiveName, checksumName, fetcher.goos, fetcher.goarch)
	}
	manifest, err := fetcher.get(ctx, checksumURL)
	if err != nil {
		return nil, fmt.Errorf("download checksum manifest for %s: %w", version, err)
	}
	expected, err := checksumForAsset(manifest, archiveName)
	if err != nil {
		return nil, fmt.Errorf("verify official checksum manifest: %w", err)
	}
	archive, err := fetcher.get(ctx, archiveURL)
	if err != nil {
		return nil, fmt.Errorf("download official archive for %s: %w", version, err)
	}
	actual := sha256Hex(archive)
	if !strings.EqualFold(expected, actual) {
		return nil, fmt.Errorf("official checksum mismatch for %s: expected %s, got %s", archiveName, expected, actual)
	}
	binary, err := extractReleaseBinary(archive, fetcher.goos, binaryName)
	if err != nil {
		return nil, fmt.Errorf("extract verified NFlow %s: %w", version, err)
	}
	return binary, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// normalizeComparableRelease maps a running build's version to a comparable
// stable release tag, or "" when the build is a development/unknown build.
func normalizeComparableRelease(raw string) string {
	if strings.HasSuffix(strings.TrimSpace(raw), "-dirty") {
		return ""
	}
	version := releaseVersion(strings.TrimSpace(raw))
	if version == "" || module.IsPseudoVersion(version) || gitDescribeVersion.MatchString(version) ||
		semver.Prerelease(version) != "" || semver.Build(version) != "" {
		return ""
	}
	return version
}

// isNewerStableRelease reports whether candidate is a newer stable release
// than installed. A development/unknown running build never compares newer,
// matching `nflow version check` semantics.
func isNewerStableRelease(installed, candidate string) bool {
	current := normalizeComparableRelease(installed)
	if current == "" {
		return false
	}
	return semver.Compare(current, candidate) < 0
}

// currentExecutablePath returns the resolved path of the running nflow
// executable. Symlinks are followed so a symlinked install updates the real
// file rather than replacing the symlink itself.
func currentExecutablePath() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve running executable: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return "", fmt.Errorf("resolve running executable path: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("inspect running executable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("running executable %s is not a regular file", resolved)
	}
	return resolved, nil
}

// Suffixes used while swapping an executable on Windows: the staged copy is
// written next to the target and the running image is renamed aside before
// the staged copy takes its name.
const (
	executableStagingSuffix = ".new"
	executableBackupSuffix  = ".old"
)

// replaceExecutable installs binary at target, preserving the target's
// permission bits when it already exists. On POSIX the new file atomically
// replaces the target. Windows cannot overwrite a running executable, so the
// running file is renamed aside first and the staged binary is renamed into
// its place.
func replaceExecutable(ctx context.Context, target string, binary []byte) error {
	if runtime.GOOS == windowsOS {
		return replaceRunningExecutable(ctx, target, binary)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return xfs.WriteFileAtomic(target, binary, 0o755)
}

// replaceRunningExecutable swaps an executable in three steps that work while
// the current image is running on Windows: stage the new binary next to the
// target, rename the running file aside, then rename the staged binary into
// place. The aside copy is removed when it is no longer in use, or on the next
// update. A failed final rename restores the original executable.
func replaceRunningExecutable(ctx context.Context, target string, binary []byte) error {
	removeStaleExecutableFiles(target)
	staged := target + executableStagingSuffix
	if err := xfs.WriteFileAtomic(staged, binary, 0o755); err != nil {
		return fmt.Errorf("stage new executable: %w", err)
	}
	backup := target + executableBackupSuffix
	_, statErr := os.Lstat(target)
	movedAside := false
	switch {
	case statErr == nil:
		if err := renameExecutableWithRetry(ctx, target, backup); err != nil {
			_ = os.Remove(staged)
			return fmt.Errorf("move running executable %s aside (Windows cannot overwrite a running executable; check that the directory is writable): %w", target, err)
		}
		movedAside = true
	case !errors.Is(statErr, os.ErrNotExist):
		_ = os.Remove(staged)
		return fmt.Errorf("inspect %s: %w", target, statErr)
	}
	if err := renameExecutableWithRetry(ctx, staged, target); err != nil {
		_ = os.Remove(staged)
		if movedAside {
			if restoreErr := renameExecutableWithRetry(ctx, backup, target); restoreErr != nil {
				return fmt.Errorf("install new executable: %w (restoring %s also failed: %w)", err, target, restoreErr)
			}
		}
		return fmt.Errorf("install new executable: %w", err)
	}
	// The replaced process still maps the aside file; removal is best effort
	// and is retried at the start of the next update.
	_ = os.Remove(backup)
	return nil
}

// removeStaleExecutableFiles deletes leftovers from an earlier swap once the
// process that used them has exited.
func removeStaleExecutableFiles(target string) {
	_ = os.Remove(target + executableBackupSuffix)
	_ = os.Remove(target + executableStagingSuffix)
}

// renameExecutableWithRetry renames from to to, retrying briefly while
// Windows scanners or indexers hold the files open.
func renameExecutableWithRetry(ctx context.Context, from, to string) error {
	const attempts = 20
	var err error
	for range attempts {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		err = os.Rename(from, to)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return err
}

// installSelfUpdateBinary downloads the latest stable release and atomically
// replaces target with the verified binary. It returns the installed release
// tag.
func installSelfUpdateBinary(ctx context.Context, target string) (string, error) {
	fetcher := newSelfUpdateFetcher()
	release, version, err := fetchLatestStableRelease(ctx, fetcher)
	if err != nil {
		return "", err
	}
	binary, err := downloadVerifiedReleaseBinary(ctx, fetcher, release, version)
	if err != nil {
		return "", err
	}
	if err := replaceExecutable(ctx, target, binary); err != nil {
		return "", fmt.Errorf("install %s into %s: %w", version, target, err)
	}
	return version, nil
}

// selfUpdateAction describes what `nflow self up` will do with the running
// build relative to the latest stable release.
type selfUpdateAction int

const (
	selfUpdateInstall selfUpdateAction = iota
	selfUpdateReinstall
	selfUpdateUpToDate
)

// planSelfUpdate compares the running build with the latest stable release.
// Development or dirty builds never compare as up to date, so they are always
// replaced; --force reinstalls even when the release is already installed.
func planSelfUpdate(current, commit, latest string, force bool) selfUpdateAction {
	compareCurrent := current
	if strings.HasSuffix(commit, "-dirty") {
		compareCurrent += "-dirty"
	}
	if normalizeComparableRelease(compareCurrent) == "" || isNewerStableRelease(compareCurrent, latest) {
		return selfUpdateInstall
	}
	if force {
		return selfUpdateReinstall
	}
	return selfUpdateUpToDate
}

// describeSelfUpdate returns the line printed before `self up` downloads or
// replaces anything.
func describeSelfUpdate(action selfUpdateAction, current, latest string) string {
	switch action {
	case selfUpdateUpToDate:
		return fmt.Sprintf("nflow %s is already up to date (latest %s).\n", current, latest)
	case selfUpdateReinstall:
		return fmt.Sprintf("reinstalling nflow %s (latest %s)...\n", current, latest)
	case selfUpdateInstall:
		if releaseVersion(current) == latest {
			return fmt.Sprintf("reinstalling nflow %s (latest %s)...\n", current, latest)
		}
		return fmt.Sprintf("updating nflow %s -> %s...\n", current, latest)
	}
	return ""
}

// selfUpdateSuccessMessage returns the confirmation printed once the new
// binary is in place.
func selfUpdateSuccessMessage(action selfUpdateAction, current, latest, executable string) string {
	if action == selfUpdateReinstall || releaseVersion(current) == latest {
		return fmt.Sprintf("✓ reinstalled nflow %s (%s)\n", latest, executable)
	}
	return fmt.Sprintf("✓ updated nflow: %s -> %s (%s)\n", current, latest, executable)
}

// selfUpdate replaces the running nflow binary with the latest stable release.
// It returns (currentVersion, targetVersion, installed).
func selfUpdate(ctx context.Context, out io.Writer, force bool) (current, target string, installed bool, err error) {
	current, commit, _ := resolvedBuildInfo()
	fetcher := newSelfUpdateFetcher()
	release, version, err := fetchLatestStableRelease(ctx, fetcher)
	if err != nil {
		return current, "", false, err
	}
	action := planSelfUpdate(current, commit, version, force)
	fmt.Fprint(out, describeSelfUpdate(action, current, version))
	if action == selfUpdateUpToDate {
		return current, version, false, nil
	}
	binary, err := downloadVerifiedReleaseBinary(ctx, fetcher, release, version)
	if err != nil {
		return current, version, false, err
	}
	executable, err := currentExecutablePath()
	if err != nil {
		return current, version, false, err
	}
	if err := replaceExecutable(ctx, executable, binary); err != nil {
		return current, version, false, fmt.Errorf("install %s into %s: %w", version, executable, err)
	}
	fmt.Fprint(out, selfUpdateSuccessMessage(action, current, version, executable))
	return current, version, true, nil
}

// selfUpOptions controls `nflow self up`.
type selfUpOptions struct {
	Force      bool
	FromSource bool
}

func parseSelfUpArgs(args []string) (selfUpOptions, bool) {
	var opts selfUpOptions
	for _, arg := range args {
		switch arg {
		case "--from-source", "--source":
			opts.FromSource = true
		case "--force", "-f":
			opts.Force = true
		default:
			return selfUpOptions{}, false
		}
	}
	return opts, true
}

// SelfBuildWithOptions implements `nflow self up`. By default it installs the
// latest compiled release binary, so it works outside a flow source checkout.
// With --from-source it keeps the developer workflow of rebuilding from the
// local module root.
func SelfBuildWithOptions(ctx context.Context, opts selfUpOptions) error {
	if opts.FromSource {
		return selfBuildFromSource(ctx)
	}
	_, _, _, err := selfUpdate(ctx, os.Stderr, opts.Force)
	return err
}

func selfBuildFromSource(ctx context.Context) error {
	dir, err := builder.FlowModuleRoot()
	if err != nil {
		return err
	}

	output := goInstallTarget(ctx, "nflow")

	version := builder.GitDescribe(ctx, dir)
	commit := builder.GitCommit(ctx, dir)
	builtAt := time.Now().UTC().Format(time.RFC3339)

	ldflags := selfBuildLinkerFlags(version, commit, builtAt)

	fmt.Fprintf(os.Stderr, "building nflow\n")
	fmt.Fprintf(os.Stderr, "  source:   %s\n", dir)
	fmt.Fprintf(os.Stderr, "  output:   %s\n", output)
	fmt.Fprintf(os.Stderr, "  version:  %s\n", version)
	fmt.Fprintf(os.Stderr, "  commit:   %s\n", commit)

	//nolint:gosec // G204: output path and ldflags are derived from the local module root.
	cmd := exec.CommandContext(ctx, "go", "build", "-ldflags="+ldflags, "-o", output, "./cmd/nflow")
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = os.Environ()

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("self-build: %w", err)
	}

	fmt.Fprintf(os.Stderr, "✓ installed %s\n", output)
	return nil
}
