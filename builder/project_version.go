package builder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nexssp/kernel/xfs"
	"golang.org/x/mod/semver"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/flow_version"
	"github.com/nexssp/flow/extensions/require"
)

const (
	// ProjectVersionNFlowVersion marks an @nflow_version constraint.
	ProjectVersionNFlowVersion = "nflow_version"
	// ProjectVersionRequire marks a versioned @require selector of a module
	// shipped by the flow repository.
	ProjectVersionRequire = "require"
	// ProjectVersionLock marks an nflow.lock pin.
	ProjectVersionLock = "lock"

	projectVersionLockName = "nflow.lock"
	// flowModulePrefix is the Go module path owned by the flow repository.
	flowModulePrefix = "github.com/nexssp/flow"
)

// ProjectVersionChange describes one NFlow version reference rewritten (or
// reported during a dry run) by UpdateProjectVersions.
type ProjectVersionChange struct {
	File   string
	Line   int
	Kind   string
	Target string
	From   string
	To     string
}

// ProjectVersionOptions configures UpdateProjectVersions.
type ProjectVersionOptions struct {
	Root    string // directory to scan; empty means the current directory
	Version string // stable release version such as "v0.139.1"
	Write   bool   // false reports the changes without writing files
}

// ProjectVersionResult summarizes a project-wide version update.
type ProjectVersionResult struct {
	Version string
	Scanned int
	Changes []ProjectVersionChange
	Errors  []error
}

// UpdateProjectVersions rewrites NFlow version references under opts.Root so
// they name opts.Version: @nflow_version constraints, versioned selectors of
// github.com/nexssp/flow modules in @require directives, and nflow.lock pins.
// It returns every change; when opts.Write is false nothing is written. Files
// that cannot be preprocessed are reported in result.Errors while the
// @nflow_version lines they contain are still updated.
func UpdateProjectVersions(ctx context.Context, opts ProjectVersionOptions) (ProjectVersionResult, error) {
	version, err := normalizeProjectVersion(opts.Version)
	if err != nil {
		return ProjectVersionResult{}, err
	}
	root := opts.Root
	if root == "" {
		root = "."
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return ProjectVersionResult{}, err
	}
	info, err := os.Stat(root)
	if err != nil {
		return ProjectVersionResult{}, err
	}
	if !info.IsDir() {
		return ProjectVersionResult{}, fmt.Errorf("%s is not a directory", root)
	}
	directives, err := nativeDirectives()
	if err != nil {
		return ProjectVersionResult{}, err
	}
	// Preprocessing resolves @include relative to the scanned root so files in
	// subdirectories keep their project-level include paths.
	inspectCtx, err := compiler.WithFilesystemSourceRoot(ctx, root)
	if err != nil {
		return ProjectVersionResult{}, err
	}
	files, err := projectVersionFiles(inspectCtx, root)
	if err != nil {
		return ProjectVersionResult{}, err
	}
	result := ProjectVersionResult{Version: version, Scanned: len(files)}
	for _, file := range files {
		changes, updated, changed, fileErr := updateProjectVersionFile(inspectCtx, file, version, directives)
		if fileErr != nil {
			result.Errors = append(result.Errors, fmt.Errorf("%s: %w", file, fileErr))
		}
		if !changed {
			continue
		}
		if opts.Write {
			if err := writeProjectVersionFile(file, updated); err != nil {
				result.Errors = append(result.Errors, fmt.Errorf("%s: %w", file, err))
				continue
			}
		}
		result.Changes = append(result.Changes, changes...)
	}
	return result, nil
}

// projectVersionFiles returns the .nflow files and nflow.lock pins under root.
func projectVersionFiles(ctx context.Context, root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			if path != root && skipProjectVersionDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".nflow") || name == projectVersionLockName {
			files = append(files, path)
		}
		return nil
	})
	return files, err
}

// skipProjectVersionDir reports whether directory traversal skips a
// directory: VCS metadata, dependency trees, and other hidden directories are
// not project sources.
func skipProjectVersionDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor"
}

// updateProjectVersionFile computes the rewritten content of one project file.
// It returns the changes, the new content, and whether anything changed.
func updateProjectVersionFile(ctx context.Context, file, version string, directives *compiler.DirectiveTable) (changes []ProjectVersionChange, updated []byte, changed bool, err error) {
	info, err := os.Lstat(file)
	if err != nil {
		return nil, nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, false, errors.New("not a regular file")
	}
	original, err := os.ReadFile(file)
	if err != nil {
		return nil, nil, false, err
	}
	if filepath.Base(file) == projectVersionLockName {
		lockChange, lockUpdated, ok := rewriteProjectLock(file, original, version)
		if !ok {
			return nil, nil, false, nil
		}
		return []ProjectVersionChange{lockChange}, lockUpdated, true, nil
	}
	lines := strings.Split(string(original), "\n")
	// @require selectors are rewritten through the parsed declaration spans so
	// quotes, attached selectors, aliases and options are preserved; files that
	// cannot be preprocessed fall back to a line-based rewrite.
	changes = rewriteFlowRequireSelectors(ctx, file, lines, version, directives)
	// @nflow_version constraints are rewritten line by line and work even when
	// the rest of the file cannot be preprocessed here.
	changes = append(changes, rewriteNFlowVersionLines(file, lines, version)...)
	updated = []byte(strings.Join(lines, "\n"))
	if bytes.Equal(updated, original) {
		return nil, nil, false, nil
	}
	return changes, updated, true, nil
}

// rewriteFlowRequireSelectors rewrites versioned selectors of flow-owned
// modules in @require directives and returns the changes. It prefers the
// parsed declaration spans and falls back to a line-based rewrite for sources
// that cannot be preprocessed with the native directive table.
func rewriteFlowRequireSelectors(ctx context.Context, file string, lines []string, version string, directives *compiler.DirectiveTable) []ProjectVersionChange {
	work := append([]string(nil), lines...)
	changes, err := rewriteFlowRequireSelectorsParsed(ctx, file, work, version, directives)
	if err == nil {
		copy(lines, work)
		return changes
	}
	return rewriteFlowRequireSelectorsLines(file, lines, version)
}

// rewriteFlowRequireSelectorsParsed rewrites flow-owned @require selectors
// through the parsed declaration spans.
func rewriteFlowRequireSelectorsParsed(ctx context.Context, file string, lines []string, version string, directives *compiler.DirectiveTable) ([]ProjectVersionChange, error) {
	inspectCtx := flow_version.WithDeferredCompatibilityCheck(ctx)
	_, meta, err := compiler.Preprocess(inspectCtx, directives, strings.Join(lines, "\n"), file)
	if err != nil {
		return nil, err
	}
	var changes []ProjectVersionChange
	declarations := require.DirectDeclarations(meta)
	for i := range declarations {
		declaration := &declarations[i]
		r := declaration.Requirement
		if !isFlowModuleImport(r.Import) || r.Version == "" || r.Version == version {
			continue
		}
		if err := replaceRequirementSelector(lines, *declaration, version); err != nil {
			return nil, err
		}
		changes = append(changes, ProjectVersionChange{
			File:   file,
			Line:   declaration.Line,
			Kind:   ProjectVersionRequire,
			Target: r.Import,
			From:   r.Version,
			To:     version,
		})
	}
	return changes, nil
}

// flowRequireLinePattern matches a versioned @require of a flow-owned module
// for the line-based fallback. Groups: directive and spacing, module path,
// separator, opening quote, selector, closing quote.
var flowRequireLinePattern = regexp.MustCompile(`^(\s*@require\s+)(github\.com/nexssp/flow(?:/[A-Za-z0-9_.\-]+)*)(\s*@\s*|\s+)(["']?)([^\s"'{}#]+)(["']?)`)

// rewriteFlowRequireSelectorsLines is the fallback for sources that cannot be
// preprocessed: it rewrites versioned selectors of flow-owned modules found on
// @require lines, leaving unversioned requirements, aliases, and options
// untouched.
func rewriteFlowRequireSelectorsLines(file string, lines []string, version string) []ProjectVersionChange {
	var changes []ProjectVersionChange
	for i, line := range lines {
		match := flowRequireLinePattern.FindStringSubmatchIndex(line)
		if match == nil {
			continue
		}
		openQuote := line[match[8]:match[9]]
		closeQuote := line[match[12]:match[13]]
		selector := line[match[10]:match[11]]
		if openQuote != closeQuote || selector == "as" || strings.HasPrefix(selector, "//") || selector == version {
			continue
		}
		lines[i] = line[:match[10]] + version + line[match[11]:]
		changes = append(changes, ProjectVersionChange{
			File:   file,
			Line:   i + 1,
			Kind:   ProjectVersionRequire,
			Target: line[match[4]:match[5]],
			From:   selector,
			To:     version,
		})
	}
	return changes
}

// isFlowModuleImport reports whether an import path names a module or package
// shipped by the flow repository itself (for example
// github.com/nexssp/flow/extensions/embed), whose versions follow the nflow
// release version.
func isFlowModuleImport(importPath string) bool {
	importPath = strings.TrimSuffix(importPath, "/")
	return importPath == flowModulePrefix || strings.HasPrefix(importPath, flowModulePrefix+"/")
}

// rewriteProjectLock updates an nflow.lock pin to version.
func rewriteProjectLock(file string, original []byte, version string) (ProjectVersionChange, []byte, bool) {
	current := strings.TrimSpace(string(original))
	if current == version {
		return ProjectVersionChange{}, nil, false
	}
	change := ProjectVersionChange{File: file, Kind: ProjectVersionLock, Target: projectVersionLockName, From: current, To: version}
	return change, []byte(version + "\n"), true
}

// writeProjectVersionFile atomically replaces file with updated, preserving
// its permission bits.
func writeProjectVersionFile(file string, updated []byte) error {
	info, err := os.Stat(file)
	if err != nil {
		return err
	}
	return xfs.WriteFileAtomicPreserveMode(file, updated, info.Mode().Perm())
}

// normalizeProjectVersion validates a stable release version and returns it in
// canonical v-prefixed form.
func normalizeProjectVersion(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("project version is required")
	}
	version := "v" + strings.TrimPrefix(trimmed, "v")
	if semver.Prerelease(version) != "" || semver.Build(version) != "" || semver.Canonical(version) != version {
		return "", fmt.Errorf("invalid stable release version %q: expected vMAJOR.MINOR.PATCH", raw)
	}
	return version, nil
}

// rewriteNFlowVersionLines rewrites @nflow_version directive lines in place
// and returns the changes.
func rewriteNFlowVersionLines(file string, lines []string, version string) []ProjectVersionChange {
	var changes []ProjectVersionChange
	for i, line := range lines {
		updated, from, to, ok := rewriteNFlowVersionDirective(line, version)
		if !ok {
			continue
		}
		lines[i] = updated
		changes = append(changes, ProjectVersionChange{
			File:   file,
			Line:   i + 1,
			Kind:   ProjectVersionNFlowVersion,
			Target: "@nflow_version",
			From:   from,
			To:     to,
		})
	}
	return changes
}

// rewriteNFlowVersionDirective rewrites one @nflow_version line to use
// version. It returns the updated line, the old and new constraint values,
// and whether the line changed. Lines that are not @nflow_version directives
// or carry a constraint this code cannot parse are returned unchanged.
func rewriteNFlowVersionDirective(line, version string) (updated, from, to string, ok bool) {
	const directive = "@nflow_version"
	trimmed := strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(trimmed, directive) {
		return line, "", "", false
	}
	rest := trimmed[len(directive):]
	if rest != "" && rest[0] != ':' && !isDirectiveSpace(rest[0]) {
		return line, "", "", false
	}
	pos := 0
	if strings.HasPrefix(rest, ":") {
		pos++
	}
	for pos < len(rest) && isDirectiveSpace(rest[pos]) {
		pos++
	}
	argStart := len(line) - len(rest) + pos
	arg := line[argStart:]
	if arg == "" {
		return line, "", "", false
	}
	var value, tail string
	quote := byte(0)
	if arg[0] == '"' || arg[0] == '\'' || arg[0] == '`' {
		quote = arg[0]
		end := strings.IndexByte(arg[1:], quote)
		if end < 0 {
			return line, "", "", false
		}
		value = arg[1 : 1+end]
		tail = arg[2+end:]
	} else {
		end := strings.IndexAny(arg, " \t\r")
		if end < 0 {
			value = arg
		} else {
			value = arg[:end]
			tail = arg[end:]
		}
	}
	newValue, ok := rewriteNFlowVersionConstraint(value, version)
	if !ok || newValue == value {
		return line, "", "", false
	}
	var b strings.Builder
	b.WriteString(line[:argStart])
	if quote != 0 {
		b.WriteByte(quote)
		b.WriteString(newValue)
		b.WriteByte(quote)
	} else {
		b.WriteString(newValue)
	}
	b.WriteString(tail)
	return b.String(), value, newValue, true
}

func isDirectiveSpace(c byte) bool {
	return c == ' ' || c == '\t'
}

// rewriteNFlowVersionConstraint rewrites a @nflow_version constraint to name
// version. The leading comparison operator and optional v prefix of the first
// term are preserved; upper bounds (<, <=) become an exact == pin because they
// cannot express "use this version", and multi-term constraints collapse to
// their first operator.
func rewriteNFlowVersionConstraint(constraint, version string) (string, bool) {
	terms := strings.Fields(constraint)
	if len(terms) == 0 {
		return "", false
	}
	op, raw := splitConstraintOperator(terms[0])
	if raw == "" && len(terms) > 1 {
		raw = terms[1]
	}
	_, hasV, ok := parseConstraintVersion(raw)
	if !ok {
		return "", false
	}
	if op == "<" || op == "<=" {
		op = "=="
	}
	if hasV {
		return op + "v" + strings.TrimPrefix(version, "v"), true
	}
	return op + strings.TrimPrefix(version, "v"), true
}

// splitConstraintOperator splits a constraint term into its comparison
// operator and version text. A bare version returns an empty operator.
func splitConstraintOperator(term string) (op, version string) {
	for _, prefix := range []string{">=", "<=", "==", ">", "<", "="} {
		if after, ok := strings.CutPrefix(term, prefix); ok {
			return prefix, strings.TrimSpace(after)
		}
	}
	return "", strings.TrimSpace(term)
}

// parseConstraintVersion validates a constraint version (optionally v-prefixed,
// optionally with pre-release or build metadata) and returns the numeric
// MAJOR.MINOR.PATCH text plus whether the original carried a v prefix.
func parseConstraintVersion(raw string) (number string, hasV, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false, false
	}
	hasV = raw[0] == 'v' || raw[0] == 'V'
	number = raw
	if hasV {
		number = raw[1:]
	}
	core := number
	if i := strings.IndexAny(core, "-+"); i >= 0 {
		core = core[:i]
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return "", false, false
	}
	for _, part := range parts {
		if part == "" || strings.Trim(part, "0123456789") != "" {
			return "", false, false
		}
	}
	return core, hasV, true
}
