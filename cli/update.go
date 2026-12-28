package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nexssp/flow/builder"
	"github.com/nexssp/flow/compiler"
)

const (
	updateDryRunFlag  = "--dry-run"
	updateDryRunShort = "-n"
)

// runUpdateCommand implements `nflow update`: it walks the project in the
// current directory (or the supplied paths) and rewrites NFlow version
// references to the version of the running nflow build.
func runUpdateCommand(ctx context.Context, args []string) int {
	if wantsHelp(args) {
		PrintCommandHelp(os.Stdout, updateCommand)
		return 0
	}
	dryRun, paths, err := parseUpdateArgs(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "update: %v\n", err)
		fmt.Fprintln(os.Stderr, "usage: nflow update [--dry-run] [path...]")
		return 2
	}
	version := updateTargetVersion()
	if version == "" {
		fmt.Fprintf(os.Stderr, "update: running nflow %q has no release version to apply; install a release with `nflow self up`\n", compiler.Version)
		return 1
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	exitCode := 0
	for _, root := range paths {
		result, err := builder.UpdateProjectVersions(ctx, builder.ProjectVersionOptions{
			Root:    root,
			Version: version,
			Write:   !dryRun,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "update: %v\n", err)
			return 1
		}
		if printUpdateResult(os.Stdout, os.Stderr, cwd, result, dryRun) != 0 {
			exitCode = 1
		}
	}
	return exitCode
}

// parseUpdateArgs parses the flags and paths of `nflow update`.
func parseUpdateArgs(args []string) (dryRun bool, paths []string, err error) {
	positionalOnly := false
	for _, arg := range args {
		switch {
		case positionalOnly:
			paths = append(paths, arg)
		case arg == "--":
			positionalOnly = true
		case arg == updateDryRunFlag || arg == updateDryRunShort:
			dryRun = true
		case strings.HasPrefix(arg, "-") && arg != "-":
			return false, nil, fmt.Errorf("unknown flag %q", arg)
		default:
			paths = append(paths, arg)
		}
	}
	return dryRun, paths, nil
}

// updateTargetVersion returns the stable release version of the running nflow
// build, or "" when the build has no release identity.
func updateTargetVersion() string {
	if version := currentToolchainVersion(); version != "" {
		return version
	}
	version, _, _ := resolvedBuildInfo()
	return normalizeComparableRelease(version)
}

// printUpdateResult writes the changes of one root and returns 0 when every
// file was handled, or 1 when some files could not be processed.
func printUpdateResult(stdout, stderr io.Writer, cwd string, result builder.ProjectVersionResult, dryRun bool) int {
	for _, change := range result.Changes {
		fmt.Fprintln(stdout, formatProjectVersionChange(cwd, change))
	}
	for _, err := range result.Errors {
		fmt.Fprintf(stderr, "warning: %v\n", err)
	}
	files := map[string]struct{}{}
	for _, change := range result.Changes {
		files[change.File] = struct{}{}
	}
	summary := fmt.Sprintf("%d changes in %d files", len(result.Changes), len(files))
	switch {
	case dryRun && len(result.Changes) > 0:
		fmt.Fprintf(stdout, "dry run: %s would be written for %s (%d files scanned)\n", summary, result.Version, result.Scanned)
	case dryRun:
		fmt.Fprintf(stdout, "dry run: all NFlow version references already use %s (%d files scanned)\n", result.Version, result.Scanned)
	case len(result.Changes) > 0:
		fmt.Fprintf(stdout, "✓ updated %s to %s (%d files scanned)\n", summary, result.Version, result.Scanned)
	default:
		fmt.Fprintf(stdout, "✓ all NFlow version references already use %s (%d files scanned)\n", result.Version, result.Scanned)
	}
	if len(result.Errors) > 0 {
		return 1
	}
	return 0
}

// formatProjectVersionChange renders one change as a single line.
func formatProjectVersionChange(cwd string, change builder.ProjectVersionChange) string {
	file := change.File
	if cwd != "" {
		if rel, err := filepath.Rel(cwd, change.File); err == nil {
			file = filepath.ToSlash(rel)
		}
	}
	location := file
	if change.Line > 0 {
		location = fmt.Sprintf("%s:%d", file, change.Line)
	}
	switch change.Kind {
	case builder.ProjectVersionNFlowVersion:
		return fmt.Sprintf("%s: @nflow_version %q -> %q", location, change.From, change.To)
	case builder.ProjectVersionRequire:
		return fmt.Sprintf("%s: @require %s: %s -> %s", location, change.Target, change.From, change.To)
	default:
		return fmt.Sprintf("%s: %s -> %s", location, change.From, change.To)
	}
}
