package compiler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

// SourceLoader resolves a directive-referenced source fragment such as
// the target of @include. CurrentFile is the path of the file that
// issued the reference; Target is the raw path from the directive.
// Implementations may enforce an application-specific source boundary.
//
// The returned resolvedPath is used for cycle detection and error
// reporting. Its only requirement is stability for the same file
// across calls within one preprocess run.
type SourceLoader interface {
	Load(currentFile, target string) (data []byte, resolvedPath string, err error)
}

type sourceLoaderContextKey struct{}

// WithSourceLoader installs a loader for directive-referenced sources. A
// custom loader owns its source boundary; the default filesystem loader
// confines includes to the directory containing the original source file.
func WithSourceLoader(ctx context.Context, loader SourceLoader) context.Context {
	if loader == nil {
		return ctx
	}
	return context.WithValue(ctx, sourceLoaderContextKey{}, loader)
}

// WithBundleSourceModulesForPreflight adds the exported source modules from
// bundles to the current source loader for metadata-only discovery. Filesystem
// includes continue through the existing loader. Qualified modules absent from
// these bundles are treated as empty sources because an external harness may
// provide them; callers must still compile the original source normally.
func WithBundleSourceModulesForPreflight(ctx context.Context, bundles []Bundle) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	loader := newBundleSourceLoader(bundles)
	if loader == nil {
		loader = &bundleSourceLoader{byName: make(map[string][]*bundleSource)}
	}
	loader.skipUnavailable = true
	loader.fallback = sourceLoaderFrom(ctx)
	return WithSourceLoader(ctx, loader)
}

// WithTrustedFilesystemIncludes opts into the legacy filesystem include
// behavior, which permits absolute paths and parent traversal. Use this only
// when all included sources are trusted.
func WithTrustedFilesystemIncludes(ctx context.Context) context.Context {
	return WithSourceLoader(ctx, fileSystemLoader{trusted: true})
}

// WithFilesystemSourceRoot confines filesystem @include resolution to root.
// Without this option, includes remain confined to the directory containing
// the original source file.
func WithFilesystemSourceRoot(ctx context.Context, root string) (context.Context, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if root == "" {
		return nil, errors.New("filesystem source root is empty")
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve filesystem source root %q: %w", root, err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(absoluteRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve filesystem source root %q: %w", root, err)
	}
	info, err := os.Stat(resolvedRoot)
	if err != nil {
		return nil, fmt.Errorf("inspect filesystem source root %q: %w", root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("filesystem source root %q is not a directory", root)
	}
	return WithSourceLoader(ctx, fileSystemLoader{
		root:      filepath.Clean(resolvedRoot),
		rootInput: filepath.Clean(absoluteRoot),
	}), nil
}

func sourceLoaderFrom(ctx context.Context) SourceLoader {
	if loader, ok := ctx.Value(sourceLoaderContextKey{}).(SourceLoader); ok {
		return loader
	}
	return fileSystemLoader{}
}

type sourceRootBinder interface {
	withSourceRoot(file string) SourceLoader
}

func bindSourceLoaderRoot(ctx context.Context, file string) context.Context {
	loader := sourceLoaderFrom(ctx)
	if binder, ok := loader.(sourceRootBinder); ok {
		return WithSourceLoader(ctx, binder.withSourceRoot(file))
	}
	return ctx
}

type fileSystemLoader struct {
	root      string
	rootInput string
	rootErr   error
	trusted   bool
}

func (loader fileSystemLoader) withSourceRoot(file string) SourceLoader {
	if loader.trusted || loader.root != "" || loader.rootErr != nil {
		return loader
	}
	root := "."
	if file != "" {
		root = filepath.Dir(file)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return fileSystemLoader{rootErr: err}
	}
	return fileSystemLoader{root: root}
}

func (loader fileSystemLoader) currentSourcePath(currentFile string) (string, error) {
	if currentFile == "" {
		return loader.root, nil
	}
	currentAbs, err := filepath.Abs(currentFile)
	if err != nil || loader.rootInput == "" {
		return currentAbs, err
	}
	if relative, relErr := filepath.Rel(loader.rootInput, currentAbs); relErr == nil && filepath.IsLocal(relative) {
		return filepath.Join(loader.root, relative), nil
	}
	if resolved, resolveErr := filepath.EvalSymlinks(currentAbs); resolveErr == nil {
		return resolved, nil
	}
	return currentAbs, nil
}

func (loader fileSystemLoader) Load(currentFile, target string) (data []byte, resolvedPath string, err error) {
	if qualifier, _, ok := SplitBundleSourceTarget(target); ok {
		return nil, "", fmt.Errorf("bundle source qualifier %q requires a loaded @require bundle", qualifier)
	}
	if loader.trusted {
		return loader.loadTrusted(currentFile, target)
	}
	if loader.root == "" && loader.rootErr == nil {
		rooted, ok := loader.withSourceRoot(currentFile).(fileSystemLoader)
		if !ok {
			return nil, "", errors.New("filesystem loader returned an unexpected source loader type")
		}
		loader = rooted
	}
	if loader.rootErr != nil {
		return nil, "", loader.rootErr
	}
	if target == "" || filepath.IsAbs(target) || filepath.VolumeName(target) != "" {
		return nil, "", fmt.Errorf("include path %q must stay within source root %q", target, loader.root)
	}
	currentAbs, err := loader.currentSourcePath(currentFile)
	if err != nil {
		return nil, "", err
	}
	currentRel, err := filepath.Rel(loader.root, currentAbs)
	if err != nil || !filepath.IsLocal(currentRel) {
		return nil, "", fmt.Errorf("current source %q is outside source root %q", currentFile, loader.root)
	}
	relPath := filepath.Clean(filepath.Join(filepath.Dir(currentRel), target))
	if !filepath.IsLocal(relPath) {
		return nil, "", fmt.Errorf("include path %q escapes source root %q", target, loader.root)
	}
	root, err := os.OpenRoot(loader.root)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	source, err := root.Open(relPath)
	if err != nil {
		return nil, "", err
	}
	defer source.Close()
	data, err = io.ReadAll(source)
	if err != nil {
		return nil, "", err
	}
	return data, filepath.Join(loader.root, relPath), nil
}

func (loader fileSystemLoader) loadTrusted(currentFile, target string) (data []byte, resolvedPath string, err error) {
	resolved := target
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(filepath.Dir(currentFile), target)
	}
	var absPath string
	absPath, err = filepath.Abs(resolved)
	if err != nil {
		return nil, "", err
	}
	data, err = os.ReadFile(absPath)
	if err != nil {
		return nil, "", err
	}
	return data, absPath, nil
}

// Preprocess executes directives from the dt table.
//
// Cycle detection uses a call-stack, not a global set. This allows
// diamond dependencies (A → B → common, A → C → common) while still
// catching true cycles (A → B → A). The error message carries the
// exact include chain so the user sees which edge closes the loop.
//
// Source fragments referenced by directives are read through the
// loader installed with WithSourceLoader; the default reads from the
// filesystem.
func Preprocess(ctx context.Context, dt *DirectiveTable, source, file string) (clean string, meta map[string]any, err error) {
	return preprocessWithMeta(ctx, dt, source, file, nil)
}

func preprocessWithMeta(ctx context.Context, dt *DirectiveTable, source, file string, meta map[string]any) (clean string, out map[string]any, err error) {
	return preprocessWithMetaMode(ctx, dt, source, file, meta, false)
}

func preprocessWithMetaMode(ctx context.Context, dt *DirectiveTable, source, file string, meta map[string]any, partial bool) (clean string, out map[string]any, err error) {
	ctx = bindSourceLoaderRoot(ctx, file)
	if meta == nil {
		meta = make(map[string]any)
	}
	if err := ctx.Err(); err != nil {
		if partial {
			return "", meta, err
		}
		return "", nil, err
	}
	stack := &includeStack{
		seen:  make(map[string]bool, 8),
		cache: make(map[string]includedSource, 16),
	}
	if file != "" {
		stack.push(file)
	}
	return preprocess(ctx, dt, source, file, stack, meta, partial)
}

type includeStack struct {
	seen  map[string]bool
	path  []string
	cache map[string]includedSource
}

// includedSource is the immutable result of preprocessing one included file.
// Include namespaces are applied by the importing scope, so a child result can
// be reused across diamond edges in the same preprocess run.
type includedSource struct {
	clean    string
	meta     map[string]any
	prepared *PreparedSource
	err      error
	events   []PreprocessEvent
}

// push returns false when file is already on the current path.
func (s *includeStack) push(file string) bool {
	if s.seen[file] {
		return false
	}
	s.seen[file] = true
	s.path = append(s.path, file)
	return true
}

func (s *includeStack) pop() {
	if n := len(s.path); n > 0 {
		last := s.path[n-1]
		delete(s.seen, last)
		s.path = s.path[:n-1]
	}
}

func (s *includeStack) chain(extra string) string {
	parts := make([]string, len(s.path), len(s.path)+1)
	copy(parts, s.path)
	parts = append(parts, extra)
	return strings.Join(parts, " → ")
}

func preprocessBaseDir(loader SourceLoader, file string) string {
	baseDir := ""
	if file != "" {
		baseDir = filepath.Dir(file)
	}
	if bundleLoader, ok := loader.(*bundleSourceLoader); ok {
		if sourceBaseDir := bundleLoader.sourceBaseDir(file); sourceBaseDir != "" {
			baseDir = sourceBaseDir
		}
	}
	return baseDir
}

func preprocess(
	ctx context.Context,
	dt *DirectiveTable,
	source, file string,
	stack *includeStack,
	initialMeta map[string]any,
	partial bool,
) (clean string, meta map[string]any, err error) {
	meta = initialMeta
	if meta == nil {
		meta = make(map[string]any)
	}
	if hostConfig, _ := compileConfigFromCtx(ctx); len(hostConfig) > 0 {
		existing, _ := meta[HostConfigMetaKey].(map[string]string)
		merged := make(map[string]string, len(existing)+len(hostConfig))
		maps.Copy(merged, existing)
		maps.Copy(merged, hostConfig)
		meta[HostConfigMetaKey] = merged
	}
	if dt == nil {
		return preprocessWithoutDirectives(ctx, file, source, meta)
	}

	loader := sourceLoaderFrom(ctx)
	baseDir := preprocessBaseDir(loader, file)

	lines := strings.Split(source, "\n")
	// Source spans are in original-source coordinates, so compute line starts
	// before built-in substitutions can change line lengths.
	lineOffsets := sourceLineOffsets(lines)
	version := compileVersionValue(Version)
	lineColumnOffsets := compileVersionColumnOffsets(lines, version)
	applyCompileVersionConstant(source, lines, version)
	body := make([]string, len(lines))
	embedded := make(map[int][]SourceLine)
	blanked := make(map[int]bool)
	var directives []string
	var partialErrors []error

	i := 0
	for i < len(lines) {
		if err := ctx.Err(); err != nil {
			return preprocessAbort(meta, partial, partialErrors, err)
		}
		line := strings.TrimSpace(lines[i])

		if !strings.HasPrefix(line, "@") || strings.HasPrefix(line, "@{") {
			if !blanked[i] {
				body[i] = lines[i]
			}
			i++
			continue
		}

		name := directiveName(line)
		handler, ok := dt.ByName(name)
		if !ok {
			if !blanked[i] {
				body[i] = lines[i]
			}
			i++
			continue
		}

		expandedLineOffsets := sourceLineOffsets(lines)
		req := DirectiveReq{
			Lines:               lines,
			Body:                body,
			I:                   i,
			Out:                 meta,
			File:                file,
			BaseDir:             baseDir,
			Table:               dt,
			lineOffsets:         lineOffsets,
			expandedLineOffsets: expandedLineOffsets,
			lineColumnOffsets:   lineColumnOffsets,
			embedSource:         func(clean string, lineage []SourceLine) { body[i] = clean; embedded[i] = lineage },
			Recurse: func(target string) (string, map[string]any, error) {
				data, resolvedPath, loadErr := loader.Load(file, target)
				if loadErr != nil {
					return "", nil, loadErr
				}
				if !stack.push(resolvedPath) {
					return "", nil, SourceError(
						Position{File: file, Line: i + 1},
						"@include cycle detected: %s", stack.chain(resolvedPath))
				}
				defer stack.pop()
				return preprocess(ctx, dt, string(data), resolvedPath, stack, nil, partial)
			},
		}
		req.Import = func(target, namespace string) error {
			return importSourceAt(ctx, dt, loader, stack, req, target, namespace, SourceSpan{}, SourceSpan{}, SourceSpan{}, partial)
		}
		req.ImportAt = func(target, namespace string, span, targetSpan, namespaceSpan SourceSpan) error {
			return importSourceAt(ctx, dt, loader, stack, req, target, namespace, span, targetSpan, namespaceSpan, partial)
		}
		res, err := handler.Do(ctx, req)
		if err != nil {
			if canRecoverIndexDirective(partial, res, i, len(lines)) {
				partialErrors = append(partialErrors, err)
				i = res.Next
				continue
			}
			return preprocessAbort(meta, partial, partialErrors, err)
		}
		directives = append(directives, name)

		for _, bl := range res.BlankLines {
			if bl >= 0 && bl < len(body) {
				blanked[bl] = true
				body[bl] = ""
			}
		}

		next := res.Next
		if next <= i {
			next = i + 1
		}
		i = next
	}

	if err := ctx.Err(); err != nil {
		return preprocessAbort(meta, partial, partialErrors, err)
	}
	meta[sourceLinesKey] = renderedSourceLines(file, body, embedded)
	clean = strings.Join(body, "\n")
	observePreprocess(ctx, PreprocessEvent{
		File: file, Original: source, Source: strings.Join(lines, "\n"),
		Clean: clean, Metadata: meta, Directives: directives,
	})
	return clean, meta, errors.Join(partialErrors...)
}

func preprocessWithoutDirectives(ctx context.Context, file, source string, meta map[string]any) (clean string, out map[string]any, err error) {
	clean = source
	out = meta
	if strings.Contains(source, compileVersionPlaceholder) {
		lines := strings.Split(source, "\n")
		applyCompileVersionConstant(source, lines, Version)
		clean = strings.Join(lines, "\n")
	}
	observePreprocess(ctx, PreprocessEvent{File: file, Original: source, Source: clean, Clean: clean, Metadata: meta})
	return clean, out, nil
}

func applyCompileVersionConstant(source string, lines []string, version string) {
	if !strings.Contains(source, compileVersionPlaceholder) {
		return
	}
	version = compileVersionValue(version)
	ApplyConstants(lines, 0, map[string]string{CompileVersionConstant: version})
}

func compileVersionColumnOffsets(lines []string, version string) [][]int {
	version = compileVersionValue(version)
	var offsets [][]int
	for i, line := range lines {
		if !strings.Contains(line, compileVersionPlaceholder) {
			continue
		}
		if offsets == nil {
			offsets = make([][]int, len(lines))
		}
		offsets[i] = sourceColumnOffsets(line, version)
	}
	return offsets
}

func sourceColumnOffsets(source, version string) []int {
	version = compileVersionValue(version)
	offsets := make([]int, 1, len(source)+1)
	for column := 0; column < len(source); {
		if strings.HasPrefix(source[column:], compileVersionPlaceholder) {
			end := column + len(compileVersionPlaceholder)
			for range len(version) {
				offsets = append(offsets, column)
			}
			offsets[len(offsets)-1] = end
			column = end
			continue
		}
		column++
		offsets = append(offsets, column)
	}
	return offsets
}

func compileVersionValue(version string) string {
	if version == "" {
		return VersionUnknown
	}
	return version
}

func preprocessAbort(meta map[string]any, partial bool, priorErrors []error, err error) (clean string, resultMeta map[string]any, resultErr error) {
	if !partial {
		return "", nil, err
	}
	return "", meta, errors.Join(append(priorErrors, err)...)
}

func canRecoverIndexDirective(partial bool, res DirectiveRes, current, lineCount int) bool {
	return partial && res.Next > current && res.Next <= lineCount
}

func sourceLineOffsets(lines []string) []int {
	offsets := make([]int, len(lines))
	for i := 1; i < len(lines); i++ {
		offsets[i] = nextSourceLineOffset(offsets[i-1], lines[i-1])
	}
	return offsets
}

func sourceLineStartOffset(lines []string, line int) int {
	offset := 0
	for i := range line {
		offset = nextSourceLineOffset(offset, lines[i])
	}
	return offset
}

func nextSourceLineOffset(offset int, line string) int {
	return offset + len(line) + 1
}

func directiveName(line string) string {
	if len(line) < 2 || line[0] != '@' {
		return ""
	}
	rest := line[1:]
	for i := range len(rest) {
		switch rest[i] {
		case ' ', '\t', ':', '=', '{':
			return rest[:i]
		}
	}
	return rest
}
