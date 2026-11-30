package builder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/nexssp/kernel/xfs"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

const harnessMetadataCacheVersion = 1

func goCommandEnvironmentKey() (string, bool) {
	goPath, err := exec.LookPath("go")
	if err != nil {
		return "", false
	}
	absoluteGoPath, err := filepath.Abs(goPath)
	if err != nil {
		return "", false
	}
	resolvedGoPath := absoluteGoPath
	if resolvedPath, resolveErr := filepath.EvalSymlinks(absoluteGoPath); resolveErr == nil {
		resolvedGoPath = resolvedPath
	}
	goInfo, err := os.Stat(resolvedGoPath)
	if err != nil {
		return "", false
	}
	goEnvPath, ok := goEnvironmentFilePath()
	if !ok {
		return "", false
	}
	var goEnvData []byte
	if goEnvPath != "" {
		goEnvData, err = os.ReadFile(goEnvPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", false
		}
	}

	h := sha256.New()
	fmt.Fprintln(h, "nflow-go-command-context-v1")
	fmt.Fprintf(h, "runtime=%s\n", runtime.Version())
	fmt.Fprintf(h, "go_path=%s\nresolved_go_path=%s\nsize=%d\nmtime=%d\nmode=%s\n",
		absoluteGoPath, resolvedGoPath, goInfo.Size(), goInfo.ModTime().UnixNano(), goInfo.Mode())
	environment := goCommandEnvironmentEntries(os.Environ())
	for _, entry := range environment {
		fmt.Fprintf(h, "env=%s\n", entry)
	}
	fmt.Fprintln(h, "command_overrides=GOWORK=off,GIT_TERMINAL_PROMPT=0")
	if goEnvPath == "" {
		fmt.Fprintln(h, "goenv=off")
	} else {
		fmt.Fprintf(h, "goenv_path=%s\ngoenv_content=%x\n", goEnvPath, sha256.Sum256(goEnvData))
		if goEnvData == nil {
			fmt.Fprintln(h, "goenv_missing=true")
		}
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

func goCommandEnvironmentEntries(environment []string) []string {
	relevant := make([]string, 0, len(environment))
	for _, entry := range environment {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || !relevantGoCommandEnvironmentVariable(name) {
			continue
		}
		relevant = append(relevant, entry)
	}
	sort.Strings(relevant)
	return relevant
}

func relevantGoCommandEnvironmentVariable(name string) bool {
	name = strings.ToUpper(name)
	// These values are fixed for every Go command launched by the harness.
	if name == "GOWORK" || name == "GIT_TERMINAL_PROMPT" {
		return false
	}
	switch name {
	case "AR", "CC", "CXX", "FC", "GCCGO", "GCCGOTOOLDIR",
		"PKG_CONFIG", "PATH", "HOME", "USERPROFILE", "APPDATA",
		"LOCALAPPDATA", "NETRC", "REQUEST_METHOD":
		return true
	}
	return strings.HasPrefix(name, "GO") ||
		strings.HasPrefix(name, "CGO_") ||
		strings.HasPrefix(name, "XDG_") ||
		strings.HasPrefix(name, "GIT_") ||
		strings.HasPrefix(name, "SSH_") ||
		strings.HasPrefix(name, "SSL_") ||
		strings.HasSuffix(name, "_PROXY")
}

func goEnvironmentFilePath() (string, bool) {
	configured := os.Getenv("GOENV")
	if configured == "off" {
		return "", true
	}
	if configured != "" {
		if !filepath.IsAbs(configured) {
			// Resolver commands run from temporary module directories, so a
			// relative GOENV path would resolve differently for different calls.
			return "", false
		}
		return filepath.Clean(configured), true
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(configDir, "go", "env"), true
}

func harnessMetadataCacheFile(kind, key string, create bool) (string, bool) {
	if len(key) != sha256.Size*2 {
		return "", false
	}
	root, err := filepath.Abs(harnessCacheRoot())
	if err != nil {
		return "", false
	}
	directory := filepath.Join(root, "metadata", kind)
	if create {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return "", false
		}
	}
	return filepath.Join(directory, key+".json"), true
}

type goBuildConfigCacheRecord struct {
	Version     int    `json:"version"`
	Context     string `json:"context"`
	Fingerprint string `json:"fingerprint"`
}

func readCachedGoBuildConfig(key string) (string, bool) {
	path, ok := harnessMetadataCacheFile("go-build-config-v1", key, false)
	if !ok {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var record goBuildConfigCacheRecord
	if json.Unmarshal(data, &record) != nil || record.Version != harnessMetadataCacheVersion || record.Context != key || len(record.Fingerprint) != sha256.Size*2 {
		return "", false
	}
	if _, err := hex.DecodeString(record.Fingerprint); err != nil {
		return "", false
	}
	return record.Fingerprint, true
}

func writeCachedGoBuildConfig(key, fingerprint string) {
	path, ok := harnessMetadataCacheFile("go-build-config-v1", key, true)
	if !ok {
		return
	}
	data, err := json.Marshal(goBuildConfigCacheRecord{
		Version:     harnessMetadataCacheVersion,
		Context:     key,
		Fingerprint: fingerprint,
	})
	if err != nil {
		return
	}
	if err := xfs.WriteFileAtomic(path, data, 0o600); err != nil {
		return
	}
}

type remoteProviderCacheItem struct {
	PackagePath      string `json:"package_path"`
	RequestedVersion string `json:"requested_version"`
	ProviderPath     string `json:"provider_path"`
	ProviderVersion  string `json:"provider_version"`
}

type remoteProviderCacheRecord struct {
	Version   int                       `json:"version"`
	Context   string                    `json:"context"`
	Providers []remoteProviderCacheItem `json:"providers"`
}

func resolveRemotePackageProvidersCached(
	ctx context.Context,
	queries []remotePackageQuery,
	driverRoot, driverVersion, goworkPath string,
	runGo goOutputRunner,
) (map[remotePackageQuery]remotePackageProvider, error) {
	// Do not suppress Go's diagnostics when verbose resolver output is requested.
	if len(queries) == 0 || os.Getenv("NFLOW_GO_VERBOSE") == "1" {
		return resolveRemotePackageProvidersWithRunner(ctx, queries, driverRoot, driverVersion, goworkPath, runGo)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	ordered, err := uniqueRemotePackageQueries(queries)
	if err != nil {
		return nil, err
	}
	if len(ordered) == 0 {
		return map[remotePackageQuery]remotePackageProvider{}, nil
	}
	for _, query := range ordered {
		if !isExactSemverPin(query.version) {
			return resolveRemotePackageProvidersWithRunner(ctx, ordered, driverRoot, driverVersion, goworkPath, runGo)
		}
	}

	key, cacheable := remoteProviderCacheKey(ordered, driverRoot, driverVersion, goworkPath)
	if cacheable {
		if providers, ok := readCachedRemoteProviders(key, ordered); ok {
			if contextErr := ctx.Err(); contextErr != nil {
				return nil, contextErr
			}
			return providers, nil
		}
	}

	providers, err := resolveRemotePackageProvidersWithRunner(ctx, ordered, driverRoot, driverVersion, goworkPath, runGo)
	if err != nil {
		return nil, err
	}
	if cacheable && ctx.Err() == nil {
		writeCachedRemoteProviders(key, ordered, providers)
	}
	return providers, nil
}

func isExactSemverPin(version string) bool {
	if !semver.IsValid(version) {
		return false
	}
	if semver.Canonical(version) == version {
		return true
	}
	return strings.HasSuffix(version, "+incompatible") && semver.Canonical(version) == strings.TrimSuffix(version, "+incompatible")
}

func remoteProviderCacheKey(queries []remotePackageQuery, driverRoot, driverVersion, goworkPath string) (string, bool) {
	environmentKey, ok := goCommandEnvironmentKey()
	if !ok {
		return "", false
	}
	resolverModule := harnessGoMod(driverRoot, driverVersion, goworkPath, nil)
	replacements, ok := resolverReplacementModuleFingerprints(resolverModule)
	if !ok {
		return "", false
	}
	for _, query := range queries {
		for _, replacement := range replacements {
			if replacementMatchesRemoteQuery(replacement, query) {
				// The package's local files can change independently of its go.mod.
				// Do not memoize package discovery through a local replacement.
				return "", false
			}
		}
	}

	h := sha256.New()
	fmt.Fprintln(h, "nflow-remote-provider-cache-v1")
	fmt.Fprintf(h, "environment=%s\nresolver_go_mod=%s\n", environmentKey, resolverModule)
	for _, replacement := range replacements {
		fmt.Fprintf(h, "replacement=%s\nmodule_sum=%s\n", replacement.path, replacement.sum)
	}
	for _, query := range queries {
		fmt.Fprintf(h, "query=%s@%s\n", query.packagePath, query.version)
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

type resolverReplacementFingerprint struct {
	oldPath    string
	oldVersion string
	path       string
	sum        string
}

func replacementMatchesRemoteQuery(replacement resolverReplacementFingerprint, query remotePackageQuery) bool {
	if replacement.oldVersion != "" && replacement.oldVersion != query.version {
		return false
	}
	return query.packagePath == replacement.oldPath || strings.HasPrefix(query.packagePath, replacement.oldPath+"/")
}

func resolverReplacementModuleFingerprints(resolverModule string) ([]resolverReplacementFingerprint, bool) {
	parsed, err := modfile.Parse("go.mod", []byte(resolverModule), nil)
	if err != nil {
		return nil, false
	}
	seen := make(map[string]struct{}, len(parsed.Replace))
	var replacements []resolverReplacementFingerprint
	for _, replacement := range parsed.Replace {
		if replacement.New.Version != "" {
			continue
		}
		path := replacement.New.Path
		if !filepath.IsAbs(path) {
			return nil, false
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, false
		}
		if resolvedPath, resolveErr := filepath.EvalSymlinks(absolute); resolveErr == nil {
			absolute = resolvedPath
		}
		selectorKey := replacement.Old.Path + "\x00" + replacement.Old.Version + "\x00" + absolute
		if _, ok := seen[selectorKey]; ok {
			continue
		}
		seen[selectorKey] = struct{}{}
		data, err := os.ReadFile(filepath.Join(absolute, "go.mod"))
		if err != nil {
			return nil, false
		}
		sum := sha256.Sum256(data)
		replacements = append(replacements, resolverReplacementFingerprint{
			oldPath:    replacement.Old.Path,
			oldVersion: replacement.Old.Version,
			path:       absolute,
			sum:        hex.EncodeToString(sum[:]),
		})
	}
	sort.Slice(replacements, func(i, j int) bool { return replacements[i].path < replacements[j].path })
	return replacements, true
}

func readCachedRemoteProviders(key string, queries []remotePackageQuery) (map[remotePackageQuery]remotePackageProvider, bool) {
	path, ok := harnessMetadataCacheFile("remote-providers-v1", key, false)
	if !ok {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var record remoteProviderCacheRecord
	if json.Unmarshal(data, &record) != nil || record.Version != harnessMetadataCacheVersion || record.Context != key || len(record.Providers) != len(queries) {
		return nil, false
	}
	providers := make(map[remotePackageQuery]remotePackageProvider, len(queries))
	for _, item := range record.Providers {
		query := remotePackageQuery{packagePath: item.PackagePath, version: item.RequestedVersion}
		if item.ProviderPath == "" {
			return nil, false
		}
		providers[query] = remotePackageProvider{path: item.ProviderPath, version: item.ProviderVersion}
		if query.packagePath != item.ProviderPath && !strings.HasPrefix(query.packagePath, item.ProviderPath+"/") {
			return nil, false
		}
	}
	if len(providers) != len(queries) {
		return nil, false
	}
	for _, query := range queries {
		if _, ok := providers[query]; !ok {
			return nil, false
		}
	}
	return providers, true
}

func writeCachedRemoteProviders(key string, queries []remotePackageQuery, providers map[remotePackageQuery]remotePackageProvider) {
	path, ok := harnessMetadataCacheFile("remote-providers-v1", key, true)
	if !ok {
		return
	}
	items := make([]remoteProviderCacheItem, 0, len(queries))
	for _, query := range queries {
		provider, ok := providers[query]
		if !ok || provider.path == "" {
			return
		}
		items = append(items, remoteProviderCacheItem{
			PackagePath:      query.packagePath,
			RequestedVersion: query.version,
			ProviderPath:     provider.path,
			ProviderVersion:  provider.version,
		})
	}
	data, err := json.Marshal(remoteProviderCacheRecord{
		Version:   harnessMetadataCacheVersion,
		Context:   key,
		Providers: items,
	})
	if err != nil {
		return
	}
	if err := xfs.WriteFileAtomic(path, data, 0o600); err != nil {
		return
	}
}
