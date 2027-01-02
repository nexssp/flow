package builder

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// harnessLocksDirName is the single directory that holds all harness build
	// locks. Keeping lock files outside the cache entries lets the OS delete an
	// evicted entry directory (Windows refuses to delete open files).
	harnessLocksDirName    = "locks"
	harnessMetadataDirName = "metadata"
	// harnessLastUsedFileName is the per-entry sidecar storing the last cache
	// hit time. It is kept separate from runner.exe so a cache hit never
	// modifies the runner binary (its mtime is asserted by harness tests).
	harnessLastUsedFileName = "last-used"

	// HarnessCacheMaxBytesEnv overrides the harness cache disk budget in bytes.
	// An empty value uses defaultHarnessCacheMaxBytes; 0 disables eviction.
	HarnessCacheMaxBytesEnv = "NFLOW_HARNESS_CACHE_MAX_BYTES"

	// HarnessCacheTTLEnv overrides the optional age limit for cached runners.
	// Empty or 0 disables age-based eviction; values are Go durations.
	HarnessCacheTTLEnv = "NFLOW_HARNESS_CACHE_TTL"

	// defaultHarnessCacheMaxBytes bounds cached harness runners to 10 GiB.
	defaultHarnessCacheMaxBytes int64 = 10 << 30
)

// HarnessCacheEntry describes one cached harness runner directory.
type HarnessCacheEntry struct {
	Key      string
	Path     string
	Size     int64
	LastUsed time.Time
}

// HarnessCacheReport describes the harness runner cache contents and budget.
type HarnessCacheReport struct {
	Root       string
	Budget     int64
	TTL        time.Duration
	TotalBytes int64
	Entries    []HarnessCacheEntry
}

// HarnessCacheCleanResult describes what a harness cache clean removed.
type HarnessCacheCleanResult struct {
	Removed    int
	FreedBytes int64
	Skipped    int
}

// harnessCacheMaxBytes returns the configured harness cache budget in bytes.
// Invalid values are reported and replaced by the default budget.
func harnessCacheMaxBytes() int64 {
	raw := strings.TrimSpace(os.Getenv(HarnessCacheMaxBytesEnv))
	if raw == "" {
		return defaultHarnessCacheMaxBytes
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 {
		slog.Warn("harness: ignoring invalid "+HarnessCacheMaxBytesEnv, "value", raw)
		return defaultHarnessCacheMaxBytes
	}
	return value
}

func harnessCacheTTL() time.Duration {
	raw := strings.TrimSpace(os.Getenv(HarnessCacheTTLEnv))
	if raw == "" {
		return 0
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value < 0 {
		slog.Warn("harness: ignoring invalid "+HarnessCacheTTLEnv, "value", raw)
		return 0
	}
	return value
}

func harnessRunnerName() string {
	return "runner" + exeSuffix()
}

// harnessLockPath returns the lock file for a harness cache entry directory.
// Lock files live in a dedicated directory so the entry directory itself stays
// removable during cache eviction.
func harnessLockPath(cacheDir string) string {
	clean := filepath.Clean(cacheDir)
	return filepath.Join(filepath.Dir(clean), harnessLocksDirName, filepath.Base(clean)+".lock")
}

func isHarnessCacheReservedDir(name string) bool {
	return name == harnessLocksDirName || name == harnessMetadataDirName
}

// InspectHarnessCache reports cached harness runner entries and their size.
func InspectHarnessCache() (HarnessCacheReport, error) {
	root := harnessCacheRoot()
	entries, err := harnessCacheEntries(root)
	if err != nil {
		return HarnessCacheReport{}, err
	}
	report := HarnessCacheReport{
		Root:       root,
		Budget:     harnessCacheMaxBytes(),
		TTL:        harnessCacheTTL(),
		Entries:    entries,
		TotalBytes: 0,
	}
	for i := range entries {
		report.TotalBytes += entries[i].Size
	}
	return report, nil
}

// harnessCacheEntries lists complete runner directories. Directories without a
// runner binary (in-progress builds) and reserved directories are ignored.
func harnessCacheEntries(root string) ([]HarnessCacheEntry, error) {
	dir, err := os.Open(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names, readErr := dir.Readdirnames(-1)
	closeErr := dir.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	sort.Strings(names)

	entries := make([]HarnessCacheEntry, 0, len(names))
	for _, name := range names {
		if isHarnessCacheReservedDir(name) {
			continue
		}
		full := filepath.Join(root, name)
		info, statErr := os.Lstat(full)
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		runner := filepath.Join(full, harnessRunnerName())
		runnerInfo, runnerErr := os.Stat(runner)
		if runnerErr != nil || !runnerInfo.Mode().IsRegular() {
			continue
		}
		size, sizeErr := directorySize(full)
		if sizeErr != nil {
			slog.Warn("harness: inspect cache entry failed", "path", full, "error", sizeErr)
			continue
		}
		lastUsed := runnerInfo.ModTime()
		if stamped, ok := readHarnessLastUsed(full); ok {
			lastUsed = stamped
		}
		entries = append(entries, HarnessCacheEntry{
			Key:      name,
			Path:     full,
			Size:     size,
			LastUsed: lastUsed,
		})
	}
	return entries, nil
}

func directorySize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(_ string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

// tryLockHarnessEntry attempts to exclusively lock an entry's build lock
// without blocking. It returns the release function and true on success; false
// means another process currently holds the entry's lock.
func tryLockHarnessEntry(root, key string) (func(), bool) {
	lockPath := filepath.Join(root, harnessLocksDirName, key+".lock")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, false
	}
	file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false
	}
	unlockFile, supported, lockErr := lockHarnessFile(file)
	if !supported || lockErr != nil {
		_ = file.Close()
		return nil, false
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			unlockFile()
			_ = file.Close()
		})
	}, true
}

// pruneHarnessCache applies the configured budget and optional TTL.
func pruneHarnessCache(root string, budget int64, keepKey string) (removed int, freed int64, err error) {
	return pruneHarnessCacheWithTTL(root, budget, harnessCacheTTL(), keepKey, time.Now())
}

// pruneHarnessCacheWithTTL evicts entries older than ttl and least-recently-used
// entries until the cache fits in budget. keepKey is never evicted. Entries
// locked by an active build are skipped. It returns the number of entries
// removed and bytes freed.
func pruneHarnessCacheWithTTL(root string, budget int64, ttl time.Duration, keepKey string, now time.Time) (removed int, freed int64, err error) {
	if budget <= 0 && ttl <= 0 {
		return 0, 0, nil
	}
	entries, err := harnessCacheEntries(root)
	if err != nil {
		return 0, 0, err
	}
	var total int64
	for i := range entries {
		total += entries[i].Size
	}
	// Oldest first; deterministic tie-break on the key.
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].LastUsed.Equal(entries[j].LastUsed) {
			return entries[i].LastUsed.Before(entries[j].LastUsed)
		}
		return entries[i].Key < entries[j].Key
	})
	for _, entry := range entries {
		expired := ttl > 0 && now.Sub(entry.LastUsed) > ttl
		overBudget := budget > 0 && total > budget
		if !expired && !overBudget {
			break
		}
		if entry.Key == keepKey {
			continue
		}
		unlock, locked := tryLockHarnessEntry(root, entry.Key)
		if !locked {
			continue
		}
		removeErr := os.RemoveAll(entry.Path)
		unlock()
		if removeErr != nil {
			slog.Warn("harness: cache eviction failed", "path", entry.Path, "error", removeErr)
			continue
		}
		total -= entry.Size
		freed += entry.Size
		removed++
	}
	return removed, freed, nil
}

// CleanHarnessCache removes every unlocked cached harness runner and its
// metadata records. Locked entries are skipped.
func CleanHarnessCache() (HarnessCacheCleanResult, error) {
	root := harnessCacheRoot()
	entries, err := harnessCacheEntries(root)
	if err != nil {
		return HarnessCacheCleanResult{}, err
	}
	var result HarnessCacheCleanResult
	var firstErr error
	for i := range entries {
		entry := entries[i]
		unlock, locked := tryLockHarnessEntry(root, entry.Key)
		if !locked {
			result.Skipped++
			continue
		}
		removeErr := os.RemoveAll(entry.Path)
		unlock()
		if removeErr != nil {
			if firstErr == nil {
				firstErr = removeErr
			}
			slog.Warn("harness: cache clean failed", "path", entry.Path, "error", removeErr)
			continue
		}
		result.Removed++
		result.FreedBytes += entry.Size
	}
	// Metadata records are derived data and small, but cleaning them keeps
	// `cache clean` a complete reset.
	if err := os.RemoveAll(filepath.Join(root, harnessMetadataDirName)); err != nil && firstErr == nil {
		firstErr = err
	}
	return result, firstErr
}

// touchHarnessCacheEntry records the current time for LRU eviction without
// modifying the runner binary itself.
func touchHarnessCacheEntry(runnerPath string) {
	path := filepath.Join(filepath.Dir(runnerPath), harnessLastUsedFileName)
	content := strconv.FormatInt(time.Now().UTC().UnixNano(), 10) + "\n"
	// #nosec G703 -- path is a fixed metadata filename beside an internally generated cache runner.
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		slog.Debug("harness: could not update cache entry timestamp", "path", path, "error", err)
	}
}

func readHarnessLastUsed(entryDir string) (time.Time, bool) {
	data, err := os.ReadFile(filepath.Join(entryDir, harnessLastUsedFileName))
	if err != nil {
		return time.Time{}, false
	}
	nanos, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || nanos <= 0 {
		return time.Time{}, false
	}
	return time.Unix(0, nanos).UTC(), true
}
