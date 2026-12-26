package builder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/require"
)

var errOutsideBuildRoot = errors.New("outside the build root")

// packageBuildSources snapshots the inputs used by the existing directive
// lifecycle, rather than flattening executable source or interpreting @include.
// The generated binary installs a SourceMap, so no packaged reference can fall
// back to a source file that happens to exist on the runtime machine.
func packageBuildSources(ctx context.Context, path, source string, requirements []require.Requirement, sourceBundles ...[]compiler.Bundle) (inventory []compiler.BuildSource, snapshots map[string]string, err error) {
	return packageBuildSourcesWithSnapshot(ctx, path, source, requirements, nil, sourceBundles...)
}

func packageBuildSourcesWithSnapshot(ctx context.Context, path, source string, requirements []require.Requirement, expectedSourceSnapshot map[string]string, sourceBundles ...[]compiler.Bundle) (inventory []compiler.BuildSource, snapshots map[string]string, err error) {
	files := make(map[string]string)
	seenSourceFiles := make(map[string]bool)
	var snapshotErr error
	root, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, nil, err
	}
	ctx = compiler.WithSourceLoader(ctx, buildSourceLoader{root: root})
	if len(sourceBundles) > 0 && len(sourceBundles[0]) > 0 {
		ctx = compiler.WithBundleSourceModulesForPreflight(ctx, sourceBundles[0])
	}
	ctx = compiler.WithPreprocessObserver(ctx, func(event compiler.PreprocessEvent) {
		if strings.HasPrefix(event.File, "bundle://") {
			return
		}
		name, nameErr := relativeBuildSourceName(root, event.File)
		if nameErr != nil {
			snapshotErr = xerr.Conflict("build source path cannot be made relative: " + nameErr.Error())
			return
		}
		if expectedSourceSnapshot != nil {
			expected, exists := expectedSourceSnapshot[name]
			if !exists {
				snapshotErr = xerr.Conflict("build source graph changed during build: unexpected source in package pass: " + name)
				return
			}
			if event.Original != expected {
				snapshotErr = xerr.Conflict("build source changed during build: " + name)
				return
			}
			seenSourceFiles[name] = true
		}
		rewrittenSource, includeErr := rewriteAbsoluteIncludePaths(event.Original, root, event.Metadata)
		if includeErr != nil {
			snapshotErr = xerr.Conflict("build source include path cannot be made relative: " + event.File)
			return
		}
		content := rewriteEmbeddedRequires(rewrittenSource, filepath.Dir(event.File), requirements)
		if previous, exists := files[name]; exists && previous != content {
			snapshotErr = xerr.Conflict("build source changed between include evaluations: " + name)
			return
		}
		files[name] = content
	})
	sources, err := buildSourcesFrom(ctx, path, source)
	if err != nil {
		return nil, nil, err
	}
	if snapshotErr != nil {
		return nil, nil, snapshotErr
	}
	if expectedSourceSnapshot != nil {
		names := make([]string, 0, len(expectedSourceSnapshot))
		for name := range expectedSourceSnapshot {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if !seenSourceFiles[name] {
				return nil, nil, xerr.Conflict("build source graph changed during build: source missing from package pass: " + name)
			}
		}
	}
	return sources, files, nil
}

type buildSourceSnapshot struct {
	root  string
	files map[string]string
	err   error
}

func newBuildSourceSnapshot(root string) *buildSourceSnapshot {
	return &buildSourceSnapshot{root: root, files: make(map[string]string)}
}

func (snapshot *buildSourceSnapshot) observe(event compiler.PreprocessEvent) {
	if snapshot.err != nil || strings.HasPrefix(event.File, "bundle://") {
		return
	}
	name, err := relativeBuildSourceName(snapshot.root, event.File)
	if err != nil {
		snapshot.err = xerr.Conflict("build source path cannot be snapshotted: " + err.Error())
		return
	}
	if previous, exists := snapshot.files[name]; exists && previous != event.Original {
		snapshot.err = xerr.Conflict("build source changed during discovery: " + name)
		return
	}
	snapshot.files[name] = event.Original
}

type buildSourceLoader struct {
	root string
}

func (loader buildSourceLoader) Load(currentFile, target string) (data []byte, resolvedPath string, err error) {
	if qualifier, ok := buildBundleSourceQualifier(target); ok {
		return nil, "", fmt.Errorf("bundle source qualifier %q requires a loaded @require bundle", qualifier)
	}
	currentPath, err := filepath.Abs(currentFile)
	if err != nil {
		return nil, "", err
	}
	if _, pathErr := relativeBuildSourceName(loader.root, currentPath); pathErr != nil {
		return nil, "", fmt.Errorf("current source %q: %w", currentFile, pathErr)
	}
	targetPath := target
	if !filepath.IsAbs(targetPath) {
		targetPath = filepath.Join(filepath.Dir(currentPath), targetPath)
	}
	name, err := relativeBuildSourceName(loader.root, targetPath)
	if err != nil {
		if errors.Is(err, errOutsideBuildRoot) {
			return nil, "", fmt.Errorf("include path %q is outside the build root: %w", target, err)
		}
		return nil, "", err
	}
	root, err := os.OpenRoot(loader.root)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	source, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		return nil, "", err
	}
	defer source.Close()
	data, err = io.ReadAll(source)
	if err != nil {
		return nil, "", err
	}
	return data, filepath.Join(loader.root, filepath.FromSlash(name)), nil
}

func buildBundleSourceQualifier(target string) (string, bool) {
	separator := strings.IndexByte(target, ':')
	if separator <= 0 || separator == len(target)-1 {
		return "", false
	}
	qualifier, modulePath := target[:separator], target[separator+1:]
	if strings.ContainsAny(qualifier, "/\\ \t\r\n") {
		return "", false
	}
	if len(qualifier) == 1 && ((qualifier[0] >= 'a' && qualifier[0] <= 'z') || (qualifier[0] >= 'A' && qualifier[0] <= 'Z')) && (strings.HasPrefix(modulePath, "/") || strings.HasPrefix(modulePath, `\`)) {
		return "", false
	}
	return qualifier, true
}

func relativeBuildSourceName(root, path string) (string, error) {
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	resolvedRoot, err := filepath.EvalSymlinks(absoluteRoot)
	if err != nil {
		return "", err
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(absoluteRoot, absolute)
	if err != nil {
		return "", err
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("source path is %w", errOutsideBuildRoot)
	}
	resolvedPath, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", err
	}
	resolvedRelative, err := filepath.Rel(resolvedRoot, resolvedPath)
	if err != nil {
		return "", err
	}
	if resolvedRelative == ".." || strings.HasPrefix(resolvedRelative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("source resolves %w", errOutsideBuildRoot)
	}
	return filepath.ToSlash(filepath.Clean(relative)), nil
}

func rewriteAbsoluteIncludePaths(source, root string, metadata map[string]any) (string, error) {
	type replacement struct {
		start int
		end   int
		path  string
	}
	var replacements []replacement
	for _, imported := range compiler.SourceImports(metadata) {
		span := imported.TargetSpan
		if span.Start < 0 || span.End <= span.Start || span.End > len(source) {
			continue
		}
		target := source[span.Start:span.End]
		if !filepath.IsAbs(target) {
			continue
		}
		resolvedTarget := imported.Source.SourceName()
		if resolvedTarget == "" {
			resolvedTarget = target
		}
		absoluteTarget, err := filepath.Abs(resolvedTarget)
		if err != nil {
			return "", err
		}
		relativeTarget, err := filepath.Rel(root, absoluteTarget)
		if err != nil {
			return "", err
		}
		replacements = append(replacements, replacement{
			start: span.Start,
			end:   span.End,
			path:  filepath.ToSlash(filepath.Clean(relativeTarget)),
		})
	}
	sort.Slice(replacements, func(i, j int) bool { return replacements[i].start > replacements[j].start })
	for _, item := range replacements {
		source = source[:item.start] + item.path + source[item.end:]
	}
	return source, nil
}
