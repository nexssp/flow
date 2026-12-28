package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/nexssp/flow/compiler"
)

// parseSourceRootFlag parses --source-root VALUE or --source-root=VALUE and
// reports how many argv entries were consumed.
func parseSourceRootFlag(args []string, index int, seen *bool) (value string, consumed int, matched bool, err error) {
	arg := args[index]
	switch {
	case arg == "--source-root":
		if *seen {
			return "", 0, true, errors.New("--source-root may only be supplied once")
		}
		if index+1 >= len(args) || args[index+1] == "" || strings.HasPrefix(args[index+1], "-") {
			return "", 0, true, errors.New("--source-root requires a directory")
		}
		*seen = true
		return args[index+1], 2, true, nil
	case strings.HasPrefix(arg, "--source-root="):
		if *seen {
			return "", 0, true, errors.New("--source-root may only be supplied once")
		}
		value = strings.TrimPrefix(arg, "--source-root=")
		if value == "" {
			return "", 0, true, errors.New("--source-root requires a directory")
		}
		*seen = true
		return value, 1, true, nil
	default:
		return "", 0, false, nil
	}
}

func withSourceRoot(ctx context.Context, sourceRoot string) (context.Context, error) {
	if sourceRoot == "" {
		return ctx, nil
	}
	return compiler.WithFilesystemSourceRoot(ctx, sourceRoot)
}

func validateSourceRootFiles(sourceRoot string, files []string) error {
	if sourceRoot == "" {
		return nil
	}
	root, err := filepath.Abs(sourceRoot)
	if err != nil {
		return fmt.Errorf("resolve filesystem source root %q: %w", sourceRoot, err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("resolve filesystem source root %q: %w", sourceRoot, err)
	}
	for _, path := range files {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return fmt.Errorf("resolve source file %q: %w", path, err)
		}
		resolved, err := filepath.EvalSymlinks(absolute)
		if err != nil {
			return fmt.Errorf("resolve source file %q: %w", path, err)
		}
		relative, err := filepath.Rel(root, resolved)
		if err != nil || !filepath.IsLocal(relative) {
			return fmt.Errorf("source file %q is outside source root %q", path, sourceRoot)
		}
	}
	return nil
}
