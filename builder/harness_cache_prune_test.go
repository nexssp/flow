package builder

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexssp/kernel/xtest/ktest"
)

func createFakeHarnessEntry(t *testing.T, root, key string, payload int, modTime time.Time) string {
	t.Helper()
	dir := filepath.Join(root, key)
	ktest.RequireNoError(t, os.MkdirAll(dir, 0o700))
	runner := filepath.Join(dir, harnessRunnerName())
	ktest.RequireNoError(t, os.WriteFile(runner, make([]byte, payload), 0o600))
	ktest.RequireNoError(t, os.Chtimes(runner, modTime, modTime))
	return dir
}

func TestHarnessLockUsesDedicatedLockDirectory(t *testing.T) {
	root := t.TempDir()
	entry := filepath.Join(root, "entry-cli")
	ktest.RequireNoError(t, os.MkdirAll(entry, 0o700))
	unlock, err := acquireHarnessLock(context.Background(), entry)
	ktest.RequireNoError(t, err)
	unlock()

	lockPath := filepath.Join(root, harnessLocksDirName, "entry-cli.lock")
	data, err := os.ReadFile(lockPath)
	ktest.RequireNoError(t, err)
	ktest.RequireCondition(t, len(data) > 0, "lock metadata must contain the owner PID")
	if _, err := os.Stat(filepath.Join(entry, "build.lock")); !os.IsNotExist(err) {
		t.Fatalf("cache entry must not contain its own build.lock: %v", err)
	}
}

func TestPruneHarnessCacheEvictsLeastRecentlyUsed(t *testing.T) {
	t.Setenv(HarnessCacheTTLEnv, "")
	root := t.TempDir()
	base := time.Unix(1_700_000_000, 0)
	createFakeHarnessEntry(t, root, "oldest-cli", 100, base)
	createFakeHarnessEntry(t, root, "middle-cli", 100, base.Add(time.Hour))
	createFakeHarnessEntry(t, root, "newest-cli", 100, base.Add(2*time.Hour))
	ktest.RequireNoError(t, os.MkdirAll(filepath.Join(root, harnessMetadataDirName, "kind"), 0o700))
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(root, harnessMetadataDirName, "kind", "record.json"), []byte("{}"), 0o600))

	removed, freed, err := pruneHarnessCache(root, 250, "")
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, removed, 1)
	ktest.RequireEqual(t, freed, int64(100))
	if _, err := os.Stat(filepath.Join(root, "oldest-cli")); !os.IsNotExist(err) {
		t.Fatalf("oldest entry was not evicted: %v", err)
	}
	for _, kept := range []string{"middle-cli", "newest-cli"} {
		if _, err := os.Stat(filepath.Join(root, kept, harnessRunnerName())); err != nil {
			t.Fatalf("newer entry %s must be kept: %v", kept, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, harnessMetadataDirName, "kind", "record.json")); err != nil {
		t.Fatalf("metadata must not be evicted: %v", err)
	}
}

func TestPruneHarnessCacheKeepsRequestedEntry(t *testing.T) {
	t.Setenv(HarnessCacheTTLEnv, "")
	root := t.TempDir()
	base := time.Unix(1_700_000_000, 0)
	createFakeHarnessEntry(t, root, "current-cli", 100, base)
	createFakeHarnessEntry(t, root, "other-cli", 100, base.Add(time.Hour))

	removed, freed, err := pruneHarnessCache(root, 100, "current-cli")
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, removed, 1)
	ktest.RequireEqual(t, freed, int64(100))
	if _, err := os.Stat(filepath.Join(root, "current-cli", harnessRunnerName())); err != nil {
		t.Fatalf("kept entry was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "other-cli")); !os.IsNotExist(err) {
		t.Fatalf("other entry should be evicted: %v", err)
	}
}

func TestPruneHarnessCacheSkipsLockedEntry(t *testing.T) {
	t.Setenv(HarnessCacheTTLEnv, "")
	root := t.TempDir()
	base := time.Unix(1_700_000_000, 0)
	createFakeHarnessEntry(t, root, "locked-cli", 100, base)
	createFakeHarnessEntry(t, root, "unlocked-cli", 100, base.Add(time.Hour))

	unlock, err := acquireHarnessLock(context.Background(), filepath.Join(root, "locked-cli"))
	ktest.RequireNoError(t, err)
	defer unlock()

	removed, _, err := pruneHarnessCache(root, 100, "")
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, removed, 1)
	if _, err := os.Stat(filepath.Join(root, "locked-cli", harnessRunnerName())); err != nil {
		t.Fatalf("locked entry was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "unlocked-cli")); !os.IsNotExist(err) {
		t.Fatalf("unlocked entry should be evicted: %v", err)
	}
}

func TestPruneHarnessCacheNoopWithinBudget(t *testing.T) {
	t.Setenv(HarnessCacheTTLEnv, "")
	root := t.TempDir()
	createFakeHarnessEntry(t, root, "one-cli", 10, time.Unix(1_700_000_000, 0))
	removed, freed, err := pruneHarnessCache(root, 100, "")
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, removed, 0)
	ktest.RequireEqual(t, freed, int64(0))
}

func TestInspectAndCleanHarnessCache(t *testing.T) {
	root := t.TempDir()
	t.Setenv(harnessCacheEnv, root)
	t.Setenv(HarnessCacheMaxBytesEnv, "1024")
	t.Setenv(HarnessCacheTTLEnv, "720h")
	base := time.Unix(1_700_000_000, 0)
	createFakeHarnessEntry(t, root, "first-cli", 100, base)
	createFakeHarnessEntry(t, root, "second-thin", 50, base.Add(time.Hour))
	ktest.RequireNoError(t, os.WriteFile(filepath.Join(root, "not-an-entry.txt"), []byte("x"), 0o600))

	report, err := InspectHarnessCache()
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, report.Root, root)
	ktest.RequireEqual(t, report.Budget, int64(1024))
	ktest.RequireEqual(t, report.TTL, 720*time.Hour)
	ktest.RequireEqual(t, report.TotalBytes, int64(150))
	ktest.RequireEqual(t, len(report.Entries), 2)

	cleaned, err := CleanHarnessCache()
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, cleaned.Removed, 2)
	ktest.RequireEqual(t, cleaned.FreedBytes, int64(150))
	ktest.RequireEqual(t, cleaned.Skipped, 0)
	if _, err := os.Stat(filepath.Join(root, "first-cli")); !os.IsNotExist(err) {
		t.Fatalf("clean did not remove first entry: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "not-an-entry.txt")); err != nil {
		t.Fatalf("clean must leave non-entry files alone: %v", err)
	}
}

func TestTouchHarnessCacheEntryUpdatesLastUsed(t *testing.T) {
	root := t.TempDir()
	old := time.Unix(1_700_000_000, 0)
	dir := createFakeHarnessEntry(t, root, "entry-cli", 10, old)
	runner := filepath.Join(dir, harnessRunnerName())
	before, err := os.Stat(runner)
	ktest.RequireNoError(t, err)

	touchHarnessCacheEntry(runner)

	after, err := os.Stat(runner)
	ktest.RequireNoError(t, err)
	ktest.RequireCondition(t, after.ModTime().Equal(before.ModTime()), "touch must not modify runner.exe")
	stamped, ok := readHarnessLastUsed(dir)
	ktest.RequireCondition(t, ok, "touch must write last-used metadata")
	ktest.RequireCondition(t, stamped.After(old), "last-used timestamp must be newer than the old runner timestamp")

	entries, err := harnessCacheEntries(root)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, len(entries), 1)
	ktest.RequireEqual(t, entries[0].LastUsed, stamped)
}

func TestHarnessCacheMaxBytesConfiguration(t *testing.T) {
	t.Setenv(HarnessCacheMaxBytesEnv, "")
	ktest.RequireEqual(t, harnessCacheMaxBytes(), defaultHarnessCacheMaxBytes)
	if defaultHarnessCacheMaxBytes != 10<<30 {
		t.Fatalf("default cache budget = %d, want 10 GiB", defaultHarnessCacheMaxBytes)
	}
	t.Setenv(HarnessCacheMaxBytesEnv, "4096")
	ktest.RequireEqual(t, harnessCacheMaxBytes(), int64(4096))
	t.Setenv(HarnessCacheMaxBytesEnv, "0")
	ktest.RequireEqual(t, harnessCacheMaxBytes(), int64(0))
	t.Setenv(HarnessCacheMaxBytesEnv, "not-a-number")
	ktest.RequireEqual(t, harnessCacheMaxBytes(), defaultHarnessCacheMaxBytes)
}

func TestHarnessCacheTTLConfiguration(t *testing.T) {
	t.Setenv(HarnessCacheTTLEnv, "")
	ktest.RequireEqual(t, harnessCacheTTL(), time.Duration(0))
	t.Setenv(HarnessCacheTTLEnv, "720h")
	ktest.RequireEqual(t, harnessCacheTTL(), 720*time.Hour)
	t.Setenv(HarnessCacheTTLEnv, "0")
	ktest.RequireEqual(t, harnessCacheTTL(), time.Duration(0))
	t.Setenv(HarnessCacheTTLEnv, "not-a-duration")
	ktest.RequireEqual(t, harnessCacheTTL(), time.Duration(0))
	t.Setenv(HarnessCacheTTLEnv, "-1h")
	ktest.RequireEqual(t, harnessCacheTTL(), time.Duration(0))
}

func TestPruneHarnessCacheEvictsExpiredEntriesEvenWithUnlimitedBudget(t *testing.T) {
	root := t.TempDir()
	base := time.Unix(1_700_000_000, 0)
	now := base.Add(10 * time.Hour)
	createFakeHarnessEntry(t, root, "current-cli", 100, base)
	createFakeHarnessEntry(t, root, "stale-cli", 100, base.Add(2*time.Hour))
	createFakeHarnessEntry(t, root, "fresh-cli", 100, base.Add(9*time.Hour))

	removed, freed, err := pruneHarnessCacheWithTTL(root, 0, time.Hour, "current-cli", now)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, removed, 1)
	ktest.RequireEqual(t, freed, int64(100))
	for _, kept := range []string{"current-cli", "fresh-cli"} {
		if _, err := os.Stat(filepath.Join(root, kept, harnessRunnerName())); err != nil {
			t.Fatalf("entry %s must be kept: %v", kept, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "stale-cli")); !os.IsNotExist(err) {
		t.Fatalf("expired entry was not evicted: %v", err)
	}
}
