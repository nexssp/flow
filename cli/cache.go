package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/nexssp/flow/builder"
)

func init() {
	commands["cache"] = func(_ context.Context, _ *invocation, args []string) int { return runCache(args) }
	helpRegistry["cache"] = helpText{
		Summary: "Inspect or remove cached harness runners and downloaded toolchains.",
		Usage:   "nflow cache <info|clean> [--harness] [--toolchains] [--all]",
		Flags: `      --harness     clean the harness runner cache (default for clean)
      --toolchains  clean the downloaded toolchain cache
      --all          clean both harness and toolchain caches`,
		Examples: []string{
			`nflow cache info`,
			`nflow cache clean`,
			`nflow cache clean --all`,
		},
	}
}

func runCache(args []string) int {
	if len(args) == 1 && wantsHelp(args) {
		PrintCommandHelp(os.Stdout, "cache")
		return 0
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: nflow cache <info|clean> [--harness] [--toolchains] [--all]")
		return 2
	}
	switch args[0] {
	case "info":
		return runCacheInfo(args[1:])
	case "clean":
		return runCacheClean(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "nflow cache: unknown subcommand %q\n", args[0])
		fmt.Fprintln(os.Stderr, "usage: nflow cache <info|clean> [--harness] [--toolchains] [--all]")
		return 2
	}
}

func runCacheInfo(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "usage: nflow cache info")
		return 2
	}
	report, err := builder.InspectHarnessCache()
	if err != nil {
		return fatalf("cache info: %v", err)
	}
	fmt.Fprintf(os.Stdout, "Harness cache: %s\n", report.Root)
	fmt.Fprintf(os.Stdout, "  entries: %d\n", len(report.Entries))
	fmt.Fprintf(os.Stdout, "  size:    %s\n", formatCacheBytes(report.TotalBytes))
	if report.Budget <= 0 {
		fmt.Fprintf(os.Stdout, "  budget:  unlimited\n")
	} else {
		fmt.Fprintf(os.Stdout, "  budget:  %s\n", formatCacheBytes(report.Budget))
	}
	entries := append([]builder.HarnessCacheEntry(nil), report.Entries...)
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].LastUsed.Equal(entries[j].LastUsed) {
			return entries[i].LastUsed.After(entries[j].LastUsed)
		}
		return entries[i].Key < entries[j].Key
	})
	for _, entry := range entries {
		fmt.Fprintf(os.Stdout, "    %-24s %10s  last used %s\n",
			entry.Key, formatCacheBytes(entry.Size), entry.LastUsed.Format(time.RFC3339))
	}

	root, err := toolchainCacheRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Toolchain cache: unavailable (%v)\n", err)
		return 0
	}
	count, total, statsErr := directoryStats(root)
	if statsErr != nil {
		fmt.Fprintf(os.Stderr, "Toolchain cache: %s (inspect failed: %v)\n", root, statsErr)
		return 0
	}
	fmt.Fprintf(os.Stdout, "Toolchain cache: %s\n", root)
	fmt.Fprintf(os.Stdout, "  entries: %d\n", count)
	fmt.Fprintf(os.Stdout, "  size:    %s\n", formatCacheBytes(total))
	return 0
}

func runCacheClean(args []string) int {
	cleanHarness, cleanToolchains := false, false
	for _, arg := range args {
		switch arg {
		case "--harness":
			cleanHarness = true
		case "--toolchains":
			cleanToolchains = true
		case "--all":
			cleanHarness, cleanToolchains = true, true
		default:
			fmt.Fprintf(os.Stderr, "nflow cache clean: unknown option %q\n", arg)
			fmt.Fprintln(os.Stderr, "usage: nflow cache clean [--harness] [--toolchains] [--all]")
			return 2
		}
	}
	if !cleanHarness && !cleanToolchains {
		cleanHarness = true
	}
	if cleanHarness {
		result, cleanErr := builder.CleanHarnessCache()
		fmt.Fprintf(os.Stdout, "Harness cache: removed %d runner(s), freed %s", result.Removed, formatCacheBytes(result.FreedBytes))
		if result.Skipped > 0 {
			fmt.Fprintf(os.Stdout, ", skipped %d in use", result.Skipped)
		}
		fmt.Fprintln(os.Stdout)
		if cleanErr != nil {
			return fatalf("cache clean: %v", cleanErr)
		}
	}
	if cleanToolchains {
		root, err := toolchainCacheRoot()
		if err != nil {
			return fatalf("cache clean: %v", err)
		}
		removed, freed, cleanErr := cleanToolchainCache(root)
		fmt.Fprintf(os.Stdout, "Toolchain cache: removed %d entr(y/ies), freed %s\n", removed, formatCacheBytes(freed))
		if cleanErr != nil {
			return fatalf("cache clean: %v", cleanErr)
		}
	}
	return 0
}

func directoryStats(root string) (entries int, total int64, err error) {
	children, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	for _, child := range children {
		if !child.IsDir() {
			continue
		}
		entries++
		sizeErr := filepath.WalkDir(filepath.Join(root, child.Name()), func(_ string, entry fs.DirEntry, walkErr error) error {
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
		if sizeErr != nil {
			return entries, total, sizeErr
		}
	}
	return entries, total, nil
}

func cleanToolchainCache(root string) (removed int, freed int64, err error) {
	children, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	var firstErr error
	for _, child := range children {
		path := filepath.Join(root, child.Name())
		var size int64
		if walkErr := filepath.WalkDir(path, func(_ string, entry fs.DirEntry, walkErr error) error {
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
				size += info.Size()
			}
			return nil
		}); walkErr != nil && firstErr == nil {
			firstErr = walkErr
		}
		if removeErr := os.RemoveAll(path); removeErr != nil {
			if firstErr == nil {
				firstErr = removeErr
			}
			continue
		}
		removed++
		freed += size
	}
	return removed, freed, firstErr
}

func formatCacheBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for value := n / unit; value >= unit; value /= unit {
		div *= unit
		exp++
	}
	suffix := []string{"KiB", "MiB", "GiB", "TiB"}
	if exp >= len(suffix) {
		exp = len(suffix) - 1
	}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), suffix[exp])
}
