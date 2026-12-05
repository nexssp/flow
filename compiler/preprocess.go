package compiler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SourceLoader resolves a directive-referenced source fragment such as
// the target of @include. CurrentFile is the path of the file that
// issued the reference; Target is the raw path from the directive.
//
// The returned resolvedPath is used for cycle detection and error
// reporting. Its only requirement is stability for the same file
// across calls within one preprocess run.
type SourceLoader interface {
	Load(currentFile, target string) (data []byte, resolvedPath string, err error)
}

type sourceLoaderContextKey struct{}

// WithSourceLoader installs a loader for directive-referenced sources.
// The default loader reads from the filesystem.
func WithSourceLoader(ctx context.Context, loader SourceLoader) context.Context {
	if loader == nil {
		return ctx
	}
	return context.WithValue(ctx, sourceLoaderContextKey{}, loader)
}

func sourceLoaderFrom(ctx context.Context) SourceLoader {
	if loader, ok := ctx.Value(sourceLoaderContextKey{}).(SourceLoader); ok {
		return loader
	}
	return fileSystemLoader{}
}

type fileSystemLoader struct{}

func (fileSystemLoader) Load(currentFile, target string) (data []byte, resolvedPath string, err error) {
	if qualifier, _, ok := splitBundleSourceTarget(target); ok {
		return nil, "", fmt.Errorf("bundle source qualifier %q requires a loaded @require bundle", qualifier)
	}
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
	if meta == nil {
		meta = make(map[string]any)
	}
	if err := ctx.Err(); err != nil {
		if partial {
			return "", meta, err
		}
		return "", nil, err
	}
	stack := &includeStack{seen: make(map[string]bool, 8)}
	if file != "" {
		stack.push(file)
	}
	return preprocess(ctx, dt, source, file, stack, meta, partial)
}

type includeStack struct {
	seen map[string]bool
	path []string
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
	if dt == nil {
		return preprocessWithoutDirectives(ctx, file, source, meta)
	}

	loader := sourceLoaderFrom(ctx)

	baseDir := ""
	if file != "" {
		baseDir = filepath.Dir(file)
	}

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
