// Package formatter provides conservative, deterministic formatting for NFlow source.
// It preserves expression text, comments, strings, and opaque directive bodies.
package formatter

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nexssp/flow/compiler"
	requireext "github.com/nexssp/flow/extensions/require"
	"github.com/nexssp/flow/internal/lexical"
)

// Formatter formats source using the parser extensions supplied by the caller.
const pipelineDirectiveName = "pipeline"

type Formatter struct {
	operators        *compiler.OperatorTable
	primaries        *compiler.PrimaryExtensionTable
	requireEnabled   bool
	opaqueBlocks     map[string]struct{}
	opaqueEndFinders map[string]func(lines []string, start int) (end int, found bool)
}

// New builds a formatter from the active Flow bundles. The same bundles should
// be supplied by the host that exposes the formatter, so extension syntax is
// parsed consistently with that host.
func New(bundles []compiler.Bundle) *Formatter {
	var operators []compiler.Operator
	var primaries []compiler.PrimaryExtension
	var directives []compiler.Directive
	requireEnabled := false
	for index := range bundles {
		bundle := &bundles[index]
		operators = append(operators, bundle.Operators...)
		primaries = append(primaries, bundle.Primaries...)
		for _, directive := range bundle.Directives {
			directives = append(directives, directive)
			if directive.Name == "require" {
				requireEnabled = true
			}
		}
	}
	return NewWithParserTables(
		compiler.NewOperatorTable(operators...),
		compiler.NewPrimaryExtensionTable(primaries...),
		requireEnabled,
		directives...,
	)
}

// NewWithParserTables builds a formatter from the active compiler tables.
// Hosts that prepare a source with dynamically selected bundles should use
// these tables so formatting and compilation recognize the same syntax.
func NewWithParserTables(
	operators *compiler.OperatorTable,
	primaries *compiler.PrimaryExtensionTable,
	requireEnabled bool,
	directives ...compiler.Directive,
) *Formatter {
	if operators == nil {
		operators = compiler.NewOperatorTable()
	}
	if primaries == nil {
		primaries = compiler.DefaultPrimaryExtensions()
	}
	opaqueBlocks := make(map[string]struct{})
	opaqueEndFinders := make(map[string]func(lines []string, start int) (end int, found bool))
	for _, directive := range directives {
		if directive.OpaqueBlock {
			opaqueBlocks[directive.Name] = struct{}{}
		}
		if directive.FindOpaqueBlockEnd != nil {
			opaqueEndFinders[directive.Name] = directive.FindOpaqueBlockEnd
		}
	}
	return &Formatter{
		operators:        operators,
		primaries:        primaries,
		requireEnabled:   requireEnabled,
		opaqueBlocks:     opaqueBlocks,
		opaqueEndFinders: opaqueEndFinders,
	}
}

// Format returns canonical source or a source-positioned parse error. It does
// not preprocess the file, load includes, resolve actions, or execute code.
func (f *Formatter) Format(ctx context.Context, source, file string) (string, error) {
	if f == nil || f.operators == nil || f.primaries == nil {
		return "", errors.New("formatter: parser tables are unavailable")
	}
	source = strings.ReplaceAll(strings.ReplaceAll(source, "\r\n", "\n"), "\r", "\n")
	if source == "" {
		return "", nil
	}
	lines := strings.Split(source, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	originalLines := append([]string(nil), lines...)
	endDelimitedLines, err := f.endDelimitedOpaqueLines(lines, file)
	if err != nil {
		return "", err
	}
	protectedLines := f.opaqueDirectiveLines(lines)
	for index := range endDelimitedLines {
		protectedLines[index] = true
	}
	if validationErr := f.validate(ctx, lines, file, endDelimitedLines); validationErr != nil {
		return "", validationErr
	}
	formatSource, formatLines := maskProtectedLines(lines, protectedLines)
	lines = formatAtBraceBlocks(formatSource, formatLines)
	lines = formatParenthesizedArgumentLists(formatSource, lines, multilineStringLines(formatSource, lines))
	for index := range opaqueSourceLines(formatSource, lines) {
		protectedLines[index] = true
	}
	lines = formatProjectionBlocks(formatSource, lines, protectedLines)
	for index := range protectedLines {
		if index < len(lines) {
			lines[index] = originalLines[index]
		}
	}
	out, outputProtection, err := f.formatLines(lines, file, protectedLines)
	if err != nil {
		return "", err
	}
	return canonicalSourceWithProtection(out, outputProtection), nil
}

func maskProtectedLines(lines []string, protected map[int]bool) (maskedSource string, maskedLines []string) {
	maskedLines = append([]string(nil), lines...)
	for index := range protected {
		if index >= 0 && index < len(maskedLines) {
			maskedLines[index] = strings.Repeat(" ", len(maskedLines[index]))
		}
	}
	return strings.Join(maskedLines, "\n"), maskedLines
}

func (f *Formatter) endDelimitedOpaqueLines(lines []string, file string) (map[int]bool, error) {
	protected := make(map[int]bool)
	for index, line := range lines {
		name := directiveName(strings.TrimSpace(line))
		findEnd, ok := f.opaqueEndFinders[name]
		if !ok {
			continue
		}
		end, found := findEnd(lines, index)
		if !found {
			return nil, compiler.SourceError(compiler.Position{File: file, Line: index + 1}, "@%s block is missing @end", name)
		}
		for lineIndex := index; lineIndex <= end; lineIndex++ {
			protected[lineIndex] = true
		}
	}
	return protected, nil
}

func (f *Formatter) opaqueDirectiveLines(lines []string) map[int]bool {
	protected := make(map[int]bool)
	depth := 0
	var scanState braceScanState
	for index, line := range lines {
		if depth > 0 {
			protected[index] = true
			depth += braceDeltaWithCommentState(line, &scanState)
			if depth <= 0 {
				depth = 0
				scanState = braceScanState{}
			}
			continue
		}
		if f.isRawBlockDirective(strings.TrimSpace(line)) {
			protected[index] = true
			scanState = braceScanState{}
			depth = max(braceDeltaWithCommentState(line, &scanState), 0)
			if depth == 0 {
				scanState = braceScanState{}
			}
		}
	}
	return protected
}

type formatState struct {
	rawDepth  int
	scanState braceScanState
}

func (f *Formatter) formatLines(lines []string, file string, opaqueLines map[int]bool) (formattedLines []string, protectedLines map[int]bool, err error) {
	state := formatState{}
	out := make([]string, 0, len(lines)+8)
	outputProtection := make(map[int]bool)
	for i := 0; i < len(lines); {
		formatted, next, err := f.formatLine(lines, i, file, opaqueLines, &state)
		if err != nil {
			return nil, nil, err
		}
		start := len(out)
		out = append(out, formatted...)
		if opaqueLines[i] {
			for line := start; line < len(out); line++ {
				outputProtection[line] = true
			}
		}
		i = next
	}
	return out, outputProtection, nil
}

func (f *Formatter) formatLine(lines []string, index int, file string, opaqueLines map[int]bool, state *formatState) (formatted []string, next int, err error) {
	line := lines[index]
	trimmed := strings.TrimSpace(line)
	indent := leadingWhitespace(line)
	if state.rawDepth > 0 {
		state.rawDepth += braceDeltaWithCommentState(line, &state.scanState)
		if state.rawDepth <= 0 {
			state.rawDepth = 0
			state.scanState = braceScanState{}
		}
		return []string{line}, index + 1, nil
	}
	if opaqueLines[index] {
		return []string{line}, index + 1, nil
	}
	if trimmed == "" {
		return []string{""}, index + 1, nil
	}
	if directive, ok := declarationDirective(trimmed); ok {
		return formatDeclaration(lines, index, file, directive)
	}
	if trimmed == "@end" {
		return nil, index + 1, compiler.SourceError(compiler.Position{File: file, Line: index + 1},
			"@end closes opaque foreign blocks such as @go action; Flow-native blocks such as @pipeline use '{ ... }' (run `nflow fmt --migrate` to convert legacy @pipeline blocks)")
	}
	if trimmed == "}" || lexical.IsHeaderComment(trimmed) {
		return []string{indent + trimmed}, index + 1, nil
	}
	if isDirectiveLine(trimmed) || containsMacroInvocation(trimmed) {
		return f.formatDirectiveLine(lines, index, file, trimmed, state)
	}
	return formatExpressionLines(line), index + 1, nil
}

func formatDeclaration(lines []string, index int, file, directive string) (formatted []string, next int, err error) {
	headerLines, signature := declarationLinesForParsing(lines, index, directive)
	header, err := compiler.ParseDeclarationHeaderWithSpans(compiler.DirectiveReq{
		Lines: headerLines, I: index, File: file,
	}, directive)
	if err != nil {
		return nil, index + 1, err
	}
	name, next := header.Name, header.Next
	if next <= index {
		next = index + 1
	}
	indent := leadingWhitespace(lines[index])
	base, firstMods, firstComment := splitDeclarationLine(lines[index], directive, name, signature)
	out := []string{base}
	appendHeaderParts(&out, indent, firstMods, firstComment)
	for i := index + 1; i < next; i++ {
		part := strings.TrimSpace(lines[i])
		if part == "" {
			out = append(out, "")
			continue
		}
		if lexical.IsHeaderComment(part) {
			out = append(out, indent+"  "+part)
			continue
		}
		mods, comment := splitHeaderModifiers(part)
		appendHeaderParts(&out, indent, mods, comment)
	}
	if directive == pipelineDirectiveName {
		// Strip every unquoted '{' the source carried, then place exactly
		// one where the source put it: on the first formatted line when
		// the brace was on the first header line, otherwise at the end
		// of the formatted header.
		for i := range out {
			out[i] = stripHeaderBrace(out[i])
		}
		if header.BraceLine <= index {
			out[0] = insertBraceBeforeComment(out[0])
		} else {
			out = appendBraceToHeader(out)
		}
	}
	return out, next, nil
}

// appendBraceToHeader puts the opening brace at the end of the last header
// line, before a trailing comment when one is present.
func appendBraceToHeader(out []string) []string {
	if len(out) == 0 {
		return out
	}
	out[len(out)-1] = insertBraceBeforeComment(out[len(out)-1])
	return out
}

// insertBraceBeforeComment puts the opening brace at the end of one header
// line, before a trailing comment when one is present.
func insertBraceBeforeComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if lexical.BackslashEscapesNext(quote, c, i+1 < len(line)) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'', '`':
			quote = c
		case '#':
			return strings.TrimRight(line[:i], " \t") + " { " + strings.TrimSpace(line[i:])
		case '/':
			if i+1 < len(line) && line[i+1] == '/' {
				return strings.TrimRight(line[:i], " \t") + " { " + strings.TrimSpace(line[i:])
			}
		}
	}
	return strings.TrimRight(line, " \t") + " {"
}

// stripHeaderBrace removes one unquoted '{' (and anything after it except a
// trailing comment) from a formatted header fragment.
func stripHeaderBrace(text string) string {
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			if lexical.BackslashEscapesNext(quote, c, i+1 < len(text)) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'', '`':
			quote = c
		case '{':
			rest := strings.TrimSpace(text[i+1:])
			if rest == "" || lexical.IsHeaderComment(rest) {
				if rest != "" {
					return strings.TrimRight(text[:i], " \t") + " " + rest
				}
				return strings.TrimRight(text[:i], " \t")
			}
			return strings.TrimRight(text[:i], " \t")
		}
	}
	return text
}

func (f *Formatter) formatDirectiveLine(lines []string, index int, file, trimmed string, state *formatState) (formatted []string, next int, err error) {
	line := lines[index]
	if f.requireEnabled && directiveName(trimmed) == "require" {
		return f.formatRequireDirective(lines, index, file)
	}
	if f.isRawBlockDirective(trimmed) {
		state.scanState = braceScanState{}
		state.rawDepth = max(braceDeltaWithCommentState(line, &state.scanState), 0)
		if state.rawDepth == 0 {
			state.scanState = braceScanState{}
		}
	}
	return []string{line}, index + 1, nil
}

func canonicalSourceWithProtection(lines []string, protected map[int]bool) string {
	canonical := make([]string, 0, len(lines))
	canonicalProtection := make([]bool, 0, len(lines))
	for index, line := range lines {
		lineProtected := protected[index]
		if line == "" && !lineProtected && len(canonical) > 0 && canonical[len(canonical)-1] == "" && !canonicalProtection[len(canonicalProtection)-1] {
			continue
		}
		canonical = append(canonical, line)
		canonicalProtection = append(canonicalProtection, lineProtected)
	}
	for len(canonical) > 0 && canonical[0] == "" && !canonicalProtection[0] {
		canonical = canonical[1:]
		canonicalProtection = canonicalProtection[1:]
	}
	for len(canonical) > 0 && canonical[len(canonical)-1] == "" && !canonicalProtection[len(canonicalProtection)-1] {
		canonical = canonical[:len(canonical)-1]
		canonicalProtection = canonicalProtection[:len(canonicalProtection)-1]
	}
	if len(canonical) == 0 {
		return ""
	}
	return strings.Join(canonical, "\n") + "\n"
}

func opaqueSourceLines(source string, lines []string) map[int]bool {
	opaque := make(map[int]bool)
	lexer := compiler.NewLexer(source)
	for {
		token := lexer.Next()
		if token.Type == compiler.TokEOF {
			break
		}
		if token.Type != compiler.TokString && token.Type != compiler.TokAtBrace {
			continue
		}
		span := strings.Count(token.Lit, "\n")
		if span == 0 {
			continue
		}
		first := token.Line - 1
		last := min(len(lines)-1, first+span)
		for line := first; line <= last; line++ {
			if line >= 0 {
				opaque[line] = true
			}
		}
	}
	return opaque
}

func multilineStringLines(source string, lines []string) map[int]bool {
	opaque := make(map[int]bool)
	lexer := compiler.NewLexer(source)
	for {
		token := lexer.Next()
		if token.Type == compiler.TokEOF {
			return opaque
		}
		if token.Type != compiler.TokString {
			continue
		}
		span := strings.Count(token.Lit, "\n")
		if span == 0 {
			continue
		}
		first := token.Line - 1
		last := min(len(lines)-1, first+span)
		for line := first; line <= last; line++ {
			if line >= 0 {
				opaque[line] = true
			}
		}
	}
}

func (f *Formatter) validate(ctx context.Context, lines []string, file string, endDelimitedLines map[int]bool) error {
	state := validationState{}
	for index := 0; index < len(lines); {
		if endDelimitedLines[index] {
			if err := state.flush(ctx, f.operators, f.primaries, file); err != nil {
				return err
			}
			index++
			continue
		}
		next, err := f.validateLine(ctx, lines, index, file, &state)
		if err != nil {
			return err
		}
		if next <= index {
			next = index + 1
		}
		index = next
	}
	if err := state.flush(ctx, f.operators, f.primaries, file); err != nil {
		return err
	}
	switch {
	case state.pipelineDepth > 0:
		return compiler.SourceError(compiler.Position{File: file, Line: state.pipelineOpenLine},
			"@pipeline: unclosed '{' block opened at line %d; add a closing '}'", state.pipelineOpenLine)
	case state.rawDepth > 0:
		return compiler.SourceError(compiler.Position{File: file, Line: len(lines)}, "@%s block is not closed", state.rawDirective)
	case state.scopeDepth > 0:
		return compiler.SourceError(compiler.Position{File: file, Line: len(lines)}, "@scope block is not closed")
	default:
		return nil
	}
}

type validationState struct {
	segment          []string
	segmentLine      int
	pipelineDepth    int
	pipelineOpenLine int
	pipelineScan     braceScanState
	scopeDepth       int
	rawDepth         int
	rawDirective     string
	scanState        braceScanState
}

func (state *validationState) flush(ctx context.Context, operators *compiler.OperatorTable, primaries *compiler.PrimaryExtensionTable, file string) error {
	if len(state.segment) == 0 {
		return nil
	}
	text := strings.Join(state.segment, "\n")
	state.segment = nil
	if strings.TrimSpace(text) == "" || compiler.NewLexer(text).Next().Type == compiler.TokEOF || containsMacroInvocation(text) {
		return nil
	}
	_, err := compiler.NewParserWithFileOffset(ctx, operators, primaries, text, file, state.segmentLine-1).Parse()
	return err
}

func (state *validationState) addLine(index int, line string) {
	if len(state.segment) == 0 {
		state.segmentLine = index + 1
	}
	state.segment = append(state.segment, line)
}

func (state *validationState) hasUnterminatedArgumentBlock() bool {
	lexer := compiler.NewLexer(strings.Join(state.segment, "\n"))
	parenDepth, braceDepth, bracketDepth := 0, 0, 0
	for {
		token := lexer.Next()
		if token.Type == compiler.TokEOF {
			return parenDepth > 0 || braceDepth > 0 || bracketDepth > 0
		}
		if token.Type == compiler.TokAtBrace && token.Unterminated {
			return true
		}
		switch token.Type {
		case compiler.TokLParen:
			parenDepth++
		case compiler.TokRParen:
			parenDepth--
		case compiler.TokLBrace:
			braceDepth++
		case compiler.TokRBrace:
			braceDepth--
		case compiler.TokLBracket:
			bracketDepth++
		case compiler.TokRBracket:
			bracketDepth--
		case compiler.TokEOF, compiler.TokIdent, compiler.TokString, compiler.TokNumber,
			compiler.TokArrow, compiler.TokPipe, compiler.TokAmpersand, compiler.TokOrOr,
			compiler.TokColon, compiler.TokEquals, compiler.TokComma, compiler.TokQuestion,
			compiler.TokHash, compiler.TokTilde, compiler.TokAtBrace, compiler.TokAtPrompt, compiler.TokInvalid:
			// Non-delimiter tokens do not affect the tracked depths.
		}
	}
}

func (f *Formatter) validateBlankLine(ctx context.Context, lines []string, index int, file, line string, state *validationState) (int, error) {
	if state.hasUnterminatedArgumentBlock() || nextSignificantLineContinuesPipeline(lines, index+1) {
		state.addLine(index, line)
		return index + 1, nil
	}
	return index + 1, state.flush(ctx, f.operators, f.primaries, file)
}

func nextSignificantLineContinuesPipeline(lines []string, start int) bool {
	for _, line := range lines[start:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || lexical.IsHeaderComment(trimmed) {
			continue
		}
		return strings.HasPrefix(trimmed, "->")
	}
	return false
}

func (f *Formatter) validateLine(ctx context.Context, lines []string, index int, file string, state *validationState) (int, error) {
	line := lines[index]
	trimmed := strings.TrimSpace(line)
	if state.rawDepth > 0 {
		return f.validateRawBlockLine(index, line, state)
	}
	if state.pipelineDepth > 0 {
		return f.validatePipelineBodyLine(ctx, lines, index, file, state)
	}
	if trimmed == "" {
		return f.validateBlankLine(ctx, lines, index, file, line, state)
	}
	if lexical.IsHeaderComment(trimmed) {
		state.addLine(index, line)
		return index + 1, nil
	}
	if trimmed == "@end" {
		return index + 1, compiler.SourceError(compiler.Position{File: file, Line: index + 1},
			"@end closes opaque foreign blocks such as @go action; Flow-native blocks such as @pipeline use '{ ... }' (run `nflow fmt --migrate` to convert legacy @pipeline blocks)")
	}
	if strings.HasPrefix(trimmed, "@pipeline") {
		return f.validateDeclaration(ctx, lines, index, file, pipelineDirectiveName, state)
	}
	if strings.HasPrefix(trimmed, "@profile") {
		return f.validateDeclaration(ctx, lines, index, file, "profile", state)
	}
	if strings.HasPrefix(trimmed, "@scope") {
		if err := state.flush(ctx, f.operators, f.primaries, file); err != nil {
			return index + 1, err
		}
		if strings.HasSuffix(trimmed, "{") {
			state.scopeDepth++
		}
		return index + 1, nil
	}
	if state.scopeDepth > 0 && trimmed == "}" {
		if err := state.flush(ctx, f.operators, f.primaries, file); err != nil {
			return index + 1, err
		}
		state.scopeDepth--
		return index + 1, nil
	}
	if isDirectiveLine(trimmed) {
		return f.validateDirective(ctx, lines, index, file, line, trimmed, state)
	}
	if isTopLevelMacroInvocation(trimmed, state) {
		return index + 1, state.flush(ctx, f.operators, f.primaries, file)
	}
	state.addLine(index, line)
	return index + 1, nil
}

func (f *Formatter) validateRawBlockLine(index int, line string, state *validationState) (int, error) {
	state.rawDepth += braceDeltaWithCommentState(line, &state.scanState)
	if state.rawDepth <= 0 {
		state.rawDepth = 0
		state.rawDirective = ""
		state.scanState = braceScanState{}
	}
	return index + 1, nil
}

// validatePipelineBodyLine tracks the pipeline's brace depth (nested
// @scope blocks and braced expressions included) while still validating
// body lines as expressions. The closing line itself is not expression
// content.
func (f *Formatter) validatePipelineBodyLine(ctx context.Context, lines []string, index int, file string, state *validationState) (int, error) {
	line := lines[index]
	trimmed := strings.TrimSpace(line)
	before := state.pipelineDepth
	state.pipelineDepth += braceDeltaWithCommentState(line, &state.pipelineScan)
	if state.pipelineDepth <= 0 {
		state.pipelineDepth = 0
		state.pipelineOpenLine = 0
		state.pipelineScan = braceScanState{}
		if err := state.flush(ctx, f.operators, f.primaries, file); err != nil {
			return index + 1, err
		}
		if before == 1 && trimmed != "}" && trimmed != "" {
			state.addLine(index, line)
			if err := state.flush(ctx, f.operators, f.primaries, file); err != nil {
				return index + 1, err
			}
		}
		return index + 1, nil
	}
	if trimmed == "@end" {
		return index + 1, compiler.SourceError(compiler.Position{File: file, Line: index + 1},
			"@end closes opaque foreign blocks such as @go action; Flow-native blocks such as @pipeline use '{ ... }' (run `nflow fmt --migrate` to convert legacy @pipeline blocks)")
	}
	return index + 1, nil
}

func isTopLevelMacroInvocation(trimmed string, state *validationState) bool {
	return state.pipelineDepth == 0 && state.scopeDepth == 0 && isMacroInvocation(trimmed)
}

func (f *Formatter) validateDeclaration(ctx context.Context, lines []string, index int, file, directive string, state *validationState) (int, error) {
	if err := state.flush(ctx, f.operators, f.primaries, file); err != nil {
		return index + 1, err
	}
	headerLines, _ := declarationLinesForParsing(lines, index, directive)
	header, err := compiler.ParseDeclarationHeaderWithSpans(compiler.DirectiveReq{Lines: headerLines, I: index, File: file}, directive)
	if err != nil {
		return index + 1, err
	}
	next := header.Next
	if directive == pipelineDirectiveName {
		if !header.HasBrace {
			return next, compiler.SourceError(compiler.Position{File: file, Line: index + 1},
				"@pipeline: missing '{' — declare the body as @pipeline %s { ... } and close it with '}' (run `nflow fmt --migrate` to convert legacy @end blocks)", header.Name)
		}
		state.pipelineOpenLine = header.BraceLine + 1
		state.pipelineScan = braceScanState{}
		// Sum brace deltas from the header line through the brace line
		// (the brace may sit on the first line or on the last indented
		// continuation); the opening '{' contributes +1. Trailing
		// content after it was rejected by the header parser.
		state.pipelineDepth = 0
		for i := index; i <= header.BraceLine; i++ {
			state.pipelineDepth += braceDeltaWithCommentState(lines[i], &state.pipelineScan)
		}
		if state.pipelineDepth < 1 {
			state.pipelineDepth = 1
		}
	}
	return next, nil
}

func (f *Formatter) validateDirective(ctx context.Context, lines []string, index int, file, line, trimmed string, state *validationState) (int, error) {
	if err := state.flush(ctx, f.operators, f.primaries, file); err != nil {
		return index + 1, err
	}
	if f.requireEnabled && directiveName(trimmed) == "require" {
		_, next, err := requireext.ParseDirectiveOptions(lines, index, file)
		if err != nil {
			return next, err
		}
		if openLine, openOffset := requireOptionsBlockPosition(lines, index); openLine >= 0 {
			_, _, blockNext, blockErr := requireOptionsText(lines, openLine, openOffset)
			if blockErr != nil {
				return index + 1, compiler.SourceError(
					compiler.Position{File: file, Line: index + 1}, "@require options: %v", blockErr)
			}
			next = blockNext
		}
		return next, nil
	}
	assertion, hasAssertion := strings.CutPrefix(trimmed, "@assert:")
	if hasAssertion {
		if err := validateAssertion(strings.TrimSpace(assertion), file, index); err != nil {
			return index + 1, err
		}
	}
	// @datause expands to data.rows during preprocessing; preserve that head for parsing its arrow chain.
	if directiveName(trimmed) == "datause" && nextSignificantLineContinuesPipeline(lines, index+1) {
		state.addLine(index, "data.rows")
	}
	if f.isRawBlockDirective(trimmed) {
		state.scanState = braceScanState{}
		state.rawDepth = braceDeltaWithCommentState(line, &state.scanState)
		if state.rawDepth > 0 {
			state.rawDirective = directiveName(trimmed)
		} else {
			state.scanState = braceScanState{}
		}
	}
	return index + 1, nil
}

func validateAssertion(assertion, file string, index int) error {
	if assertion == "" || strings.HasPrefix(assertion, "{") {
		return nil
	}
	if _, err := compiler.CompileExpression(assertion); err != nil {
		return compiler.SourceError(compiler.Position{File: file, Line: index + 1}, "invalid @assert expression: %v", err)
	}
	return nil
}

func (f *Formatter) formatRequireDirective(lines []string, index int, file string) (formattedLines []string, nextLine int, formatErr error) {
	line := lines[index]
	indent := leadingWhitespace(line)
	prefixEnd := len(indent) + len("@require")
	tailRaw := line[prefixEnd:]
	tailLeading := len(tailRaw) - len(strings.TrimLeft(tailRaw, " \t"))
	tailStart := prefixEnd + tailLeading
	tail := strings.TrimSpace(tailRaw)
	body, headerComment := splitRequireComment(tail)
	openInTail := firstUnquotedRequireBrace(body)
	spec := body
	openLine, openOffset := -1, -1
	if openInTail >= 0 {
		spec = body[:openInTail]
		openLine, openOffset = index, tailStart+openInTail
	}
	canonicalSpec, err := requireext.CanonicalizeSpec(strings.TrimSpace(spec))
	if err != nil {
		return nil, index + 1, compiler.SourceError(
			compiler.Position{File: file, Line: index + 1}, "@require: %v", err)
	}
	header := indent + "@require"
	if canonicalSpec != "" {
		header += " " + canonicalSpec
	}

	if openLine < 0 && index+1 < len(lines) {
		if strings.HasPrefix(strings.TrimSpace(lines[index+1]), "{") {
			openLine = index + 1
			openOffset = strings.IndexByte(lines[openLine], '{')
		}
	}
	if openLine < 0 {
		if headerComment != "" {
			header += " " + headerComment
		}
		return []string{header}, index + 1, nil
	}

	_, _, err = requireext.ParseDirectiveOptions(lines, index, file)
	if err != nil {
		return nil, index + 1, err
	}
	options, blockComment, next, err := requireOptionsText(lines, openLine, openOffset)
	if err != nil {
		return nil, index + 1, compiler.SourceError(
			compiler.Position{File: file, Line: index + 1}, "@require options: %v", err)
	}
	entries := canonicalRequireOptionEntries(options)
	trailingComment := blockComment
	if headerComment != "" && headerComment != blockComment {
		if trailingComment == "" {
			trailingComment = headerComment
		} else {
			trailingComment = headerComment + " " + trailingComment
		}
	}
	if len(entries) == 0 {
		formatted := header + " {}"
		if trailingComment != "" {
			formatted += " " + trailingComment
		}
		return []string{formatted}, next, nil
	}

	formatted := []string{header + " {"}
	for _, entry := range entries {
		formatted = append(formatted, indent+"  "+entry)
	}
	closing := indent + "}"
	if trailingComment != "" {
		closing += " " + trailingComment
	}
	formatted = append(formatted, closing)
	return formatted, next, nil
}

func splitRequireComment(text string) (body, comment string) {
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			if c == '\\' {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if (c == '#' || c == '/' && i+1 < len(text) && text[i+1] == '/') &&
			(i == 0 || strings.ContainsRune(" \t\r\n", rune(text[i-1]))) {
			return strings.TrimRight(text[:i], " \t"), strings.TrimSpace(text[i:])
		}
	}
	return text, ""
}

func firstUnquotedRequireBrace(text string) int {
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			if c == '\\' {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '{' {
			return i
		}
	}
	return -1
}

func requireOptionsBlockPosition(lines []string, index int) (openLine, openOffset int) {
	if index < 0 || index >= len(lines) {
		return -1, -1
	}
	line := lines[index]
	prefixEnd := len(leadingWhitespace(line)) + len("@require")
	if prefixEnd > len(line) {
		return -1, -1
	}
	tailRaw := line[prefixEnd:]
	tailLeading := len(tailRaw) - len(strings.TrimLeft(tailRaw, " \t"))
	body, _ := splitRequireComment(strings.TrimSpace(tailRaw))
	if openInTail := firstUnquotedRequireBrace(body); openInTail >= 0 {
		return index, prefixEnd + tailLeading + openInTail
	}
	if index+1 < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[index+1]), "{") {
		return index + 1, strings.IndexByte(lines[index+1], '{')
	}
	return -1, -1
}

func requireOptionsText(lines []string, openLine, openOffset int) (optionsText, trailingComment string, next int, parseErr error) {
	if openLine < 0 || openLine >= len(lines) || openOffset < 0 || openOffset >= len(lines[openLine]) || lines[openLine][openOffset] != '{' {
		return "", "", 0, errors.New("invalid options block position")
	}
	blockLines := make([]string, 0, len(lines)-openLine)
	blockLines = append(blockLines, lines[openLine][openOffset:])
	blockLines = append(blockLines, lines[openLine+1:]...)
	block, err := compiler.ReadBlockWithSpans(blockLines, 0)
	if err != nil {
		return "", "", 0, err
	}
	source := strings.Join(blockLines, "\n")
	optionsText = source[block.BodySpan.Start:block.BodySpan.End]
	trailing := source[block.Span.End:]
	if lineEnd := strings.IndexAny(trailing, "\r\n"); lineEnd >= 0 {
		trailing = trailing[:lineEnd]
	}
	trailingComment = strings.TrimSpace(trailing)
	return optionsText, trailingComment, openLine + block.Next, nil
}

func canonicalRequireOptionEntries(options string) []string {
	var entries []string
	for _, commaPart := range compiler.SplitTopLevel(options, ',') {
		for _, line := range compiler.SplitTopLevel(commaPart, '\n') {
			if entry := strings.TrimSpace(line); entry != "" {
				entries = append(entries, entry)
			}
		}
	}
	return entries
}

func declarationDirective(line string) (string, bool) {
	for _, name := range []string{"pipeline", "profile"} {
		if line == "@"+name || strings.HasPrefix(line, "@"+name+" ") || strings.HasPrefix(line, "@"+name+"\t") || strings.HasPrefix(line, "@"+name+":") || strings.HasPrefix(line, "@"+name+"#") || strings.HasPrefix(line, "@"+name+"//") {
			return name, true
		}
	}
	return "", false
}

func splitDeclarationLine(line, directive, name, signature string) (base string, mods []string, comment string) {
	indent := leadingWhitespace(line)
	trimmed := strings.TrimSpace(line)
	prefix := "@" + directive
	tail := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
	tail = strings.TrimPrefix(tail, name)
	tail = strings.TrimPrefix(tail, signature)
	mods, comment = splitHeaderModifiers(tail)
	base = indent + prefix + " " + name + signature
	if len(mods) == 0 && comment != "" {
		base += " " + comment
		comment = ""
	}
	return base, mods, comment
}

func declarationLinesForParsing(lines []string, index int, directive string) (parsedLines []string, signature string) {
	if directive != pipelineDirectiveName {
		return lines, ""
	}
	start, end, ok := pipelineSignatureSpan(lines[index])
	if !ok {
		return lines, ""
	}
	line := lines[index]
	parsedLines = append([]string(nil), lines...)
	parsedLines[index] = line[:start] + strings.Repeat(" ", end-start) + line[end:]
	return parsedLines, line[start:end]
}

func pipelineSignatureSpan(line string) (start, end int, ok bool) {
	keywordStart := strings.Index(line, "@pipeline")
	if keywordStart < 0 {
		return 0, 0, false
	}
	nameEnd := keywordStart + len("@pipeline")
	for nameEnd < len(line) && (line[nameEnd] == ' ' || line[nameEnd] == '\t') {
		nameEnd++
	}
	for nameEnd < len(line) && !strings.ContainsRune("( :\t#", rune(line[nameEnd])) {
		nameEnd++
	}
	if nameEnd >= len(line) || line[nameEnd] != '(' {
		return 0, 0, false
	}
	closeOffset := strings.IndexByte(line[nameEnd+1:], ')')
	if closeOffset < 0 {
		return 0, 0, false
	}
	end = nameEnd + 1 + closeOffset + 1
	if outputEnd, ok := pipelineSignatureOutputEnd(line, end); ok {
		end = outputEnd
	}
	return nameEnd, end, true
}

func pipelineSignatureOutputEnd(line string, start int) (end int, ok bool) {
	returnColon := pipelineReturnColon(line, start)
	if returnColon < 0 {
		return start, false
	}
	typeStart, hasWhitespaceAfterColon := pipelineOutputTypeStart(line, returnColon)
	if !hasWhitespaceAfterColon && !hasPipelineTypePrefix(line, typeStart) {
		return start, false
	}
	typeEnd := pipelineTypeEnd(line, typeStart)
	if !validPipelineTypeSpan(line, typeStart, typeEnd) {
		return start, false
	}
	return typeEnd, true
}

func pipelineReturnColon(line string, start int) int {
	returnColon := start
	for returnColon < len(line) && (line[returnColon] == ' ' || line[returnColon] == '\t') {
		returnColon++
	}
	if returnColon >= len(line) || line[returnColon] != ':' {
		return -1
	}
	return returnColon
}

func pipelineOutputTypeStart(line string, returnColon int) (typeStart int, hasWhitespace bool) {
	typeStart = returnColon + 1
	hasWhitespace = typeStart < len(line) && (line[typeStart] == ' ' || line[typeStart] == '\t')
	for typeStart < len(line) && (line[typeStart] == ' ' || line[typeStart] == '\t') {
		typeStart++
	}
	return typeStart, hasWhitespace
}

func hasPipelineTypePrefix(line string, typeStart int) bool {
	return typeStart < len(line) && (line[typeStart] == '!' || strings.HasPrefix(line[typeStart:], "[]"))
}

func pipelineTypeEnd(line string, typeStart int) int {
	typeEnd := typeStart
	for typeEnd < len(line) && !strings.ContainsRune(" \t:#", rune(line[typeEnd])) {
		typeEnd++
	}
	return typeEnd
}

func validPipelineTypeSpan(line string, start, end int) bool {
	if start == end {
		return false
	}
	typeText := line[start:end]
	return typeText != "!" && typeText != "[]"
}

func appendHeaderParts(out *[]string, indent string, mods []string, comment string) {
	for index, mod := range mods {
		line := indent + "  " + mod
		if index == len(mods)-1 && comment != "" {
			line += " " + comment
		}
		*out = append(*out, line)
	}
	if len(mods) == 0 && comment != "" {
		*out = append(*out, indent+"  "+comment)
	}
}

// splitHeaderModifiers returns the ordered colon-prefixed modifiers and an
// optional trailing line comment. The caller separately validates syntax with
// compiler.ParseDeclarationHeader.
func splitHeaderModifiers(text string) (modifiers []string, comment string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, ""
	}
	if lexical.IsHeaderComment(text) {
		return nil, text
	}
	var parts []string
	quote := byte(0)
	start := -1
	for i := 0; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(text) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			quote = c
			continue
		}
		if headerCommentAt(text, i) {
			if start >= 0 {
				if part := strings.TrimSpace(text[start:i]); part != "" {
					parts = append(parts, part)
				}
			}
			return parts, strings.TrimSpace(text[i:])
		}
		if c == ':' {
			if start >= 0 {
				if part := strings.TrimSpace(text[start:i]); part != "" {
					parts = append(parts, part)
				}
			}
			start = i
		}
	}
	if start >= 0 {
		if part := strings.TrimSpace(text[start:]); part != "" {
			parts = append(parts, part)
		}
	}
	return parts, ""
}

func headerCommentAt(text string, i int) bool {
	return text[i] == '#' || i+1 < len(text) && text[i] == '/' && text[i+1] == '/'
}

func formatExpressionLines(line string) []string {
	indent := leadingWhitespace(line)
	body := strings.TrimSpace(line)
	if body == "" {
		return []string{""}
	}
	lexer := compiler.NewLexer(body)
	var tokens []compiler.Token
	for {
		token := lexer.Next()
		tokens = append(tokens, token)
		if token.Type == compiler.TokEOF {
			break
		}
	}
	var arrows []int
	depth := 0
	for _, token := range tokens {
		switch token.Type {
		case compiler.TokLParen, compiler.TokLBrace, compiler.TokLBracket:
			depth++
		case compiler.TokRParen, compiler.TokRBrace, compiler.TokRBracket:
			if depth > 0 {
				depth--
			}
		case compiler.TokArrow:
			if depth == 0 {
				arrows = append(arrows, token.Offset)
			}
		case compiler.TokEOF, compiler.TokIdent, compiler.TokString, compiler.TokNumber, compiler.TokInvalid,
			compiler.TokPipe, compiler.TokAmpersand, compiler.TokOrOr, compiler.TokColon,
			compiler.TokEquals, compiler.TokComma, compiler.TokQuestion, compiler.TokHash,
			compiler.TokTilde, compiler.TokAtBrace, compiler.TokAtPrompt:
			// These tokens do not affect delimiter nesting or arrow positions.
		}
	}
	if len(arrows) > 0 && strings.TrimSpace(body[:arrows[0]]) != "" && !hasSourceComment(body) {
		formatted := make([]string, 0, len(arrows)+1)
		first := formatModifierSpacing(strings.TrimSpace(body[:arrows[0]]))
		formatted = append(formatted, indent+first)
		for i, arrow := range arrows {
			end := len(body)
			if i+1 < len(arrows) {
				end = arrows[i+1]
			}
			part := strings.TrimSpace(body[arrow+2 : end])
			part = formatModifierSpacing(part)
			arrowLine := indent + "  ->"
			if part != "" {
				arrowLine += " " + part
			}
			formatted = append(formatted, arrowLine)
		}
		return formatted
	}
	formatted := formatModifierSpacing(body)
	return []string{indent + formatted}
}

func formatModifierSpacing(body string) string {
	lexer := compiler.NewLexer(body)
	var tokens []compiler.Token
	for {
		token := lexer.Next()
		tokens = append(tokens, token)
		if token.Type == compiler.TokEOF {
			break
		}
	}
	var changes []int
	depth := 0
	for i := 0; i+1 < len(tokens); i++ {
		current, next := tokens[i], tokens[i+1]
		changes = appendSpacingChanges(changes, body, current, next, depth)
		switch current.Type {
		case compiler.TokLParen, compiler.TokLBrace, compiler.TokLBracket:
			depth++
		case compiler.TokRParen, compiler.TokRBrace, compiler.TokRBracket:
			if depth > 0 {
				depth--
			}
		case compiler.TokEOF, compiler.TokIdent, compiler.TokString, compiler.TokNumber, compiler.TokInvalid,
			compiler.TokArrow, compiler.TokPipe, compiler.TokAmpersand, compiler.TokOrOr, compiler.TokColon,
			compiler.TokEquals, compiler.TokComma, compiler.TokQuestion, compiler.TokHash,
			compiler.TokTilde, compiler.TokAtBrace, compiler.TokAtPrompt:
			// These tokens do not affect nesting or modifier spacing.
		}
	}
	for i := range slices.Backward(changes) {
		at := changes[i]
		body = body[:at] + " " + body[at:]
	}
	return body
}

// appendSpacingChanges records one space insertion for a tight colon or
// comma pair at the given bracket depth. Colon and comma tokens are
// disjoint, so an offset can never be appended twice.
func appendSpacingChanges(changes []int, body string, current, next compiler.Token, depth int) []int {
	if current.Type == compiler.TokColon && next.Type != compiler.TokEOF && next.Offset == current.Offset+1 {
		if depth > 0 {
			return append(changes, current.Offset+1)
		}
		if current.Offset > 0 && !isSpace(body[current.Offset-1]) {
			return append(changes, current.Offset)
		}
	}
	// Normalize `a,b` to `a, b` inside brackets (selection blocks and
	// projections); top-level commas keep their existing spacing.
	if current.Type == compiler.TokComma && depth > 0 && next.Type != compiler.TokEOF &&
		next.Type != compiler.TokRBrace && next.Type != compiler.TokRBracket && next.Type != compiler.TokRParen &&
		next.Offset == current.Offset+1 {
		return append(changes, current.Offset+1)
	}
	return changes
}

func hasSourceComment(text string) bool {
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(text) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			quote = c
			continue
		}
		if c == '/' && i+1 < len(text) && text[i+1] == '/' {
			return true
		}
		if c == '#' {
			if lexical.HashStartsComment(text, i) {
				return true
			}
		}
	}
	return false
}

func leadingWhitespace(line string) string {
	return line[:len(line)-len(strings.TrimLeft(line, " \t"))]
}

func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\r' || b == '\n' }

func isDirectiveLine(line string) bool {
	return strings.HasPrefix(line, "@") && !strings.HasPrefix(line, "@{") && !isMacroInvocation(line)
}

func isMacroInvocation(line string) bool {
	if !strings.HasPrefix(line, "@") || strings.HasPrefix(line, "@{") {
		return false
	}
	open := strings.IndexByte(line, '(')
	return open > 1 && !strings.ContainsAny(line[:open], " \t")
}

func containsMacroInvocation(source string) bool {
	lexer := compiler.NewLexer(source)
	previousAtPrompt := false
	for {
		token := lexer.Next()
		if token.Type == compiler.TokEOF {
			return false
		}
		if previousAtPrompt && token.Type == compiler.TokLParen {
			return true
		}
		previousAtPrompt = token.Type == compiler.TokAtPrompt
	}
}

func directiveName(line string) string {
	name := strings.TrimPrefix(line, "@")
	for i, r := range name {
		if r == ':' || r == ' ' || r == '\t' || r == '{' {
			return name[:i]
		}
	}
	return name
}

func (f *Formatter) isRawBlockDirective(line string) bool {
	if !strings.Contains(line, "{") {
		return false
	}
	_, ok := f.opaqueBlocks[directiveName(line)]
	return ok
}

func braceDelta(line string) int {
	var scanState braceScanState
	return braceDeltaWithCommentState(line, &scanState)
}

type braceScanState struct {
	inBlockComment bool
	parenDepth     int
	quote          byte
}

// braceDeltaWithCommentState counts braces outside quoted strings and comments.
// String, comment, and parenthesis state are retained across lines so braces
// inside multi-line strings do not affect depth.
//
//nolint:gocyclo // The scanner must keep all delimiter and comment states synchronized in one pass.
func braceDeltaWithCommentState(line string, state *braceScanState) int {
	delta := 0
	for i := 0; i < len(line); i++ {
		c := line[i]
		if state.inBlockComment {
			if c == '*' && i+1 < len(line) && line[i+1] == '/' {
				i++
				state.inBlockComment = false
			}
			continue
		}
		if state.quote != 0 {
			if c == '\\' && state.quote != '`' && i+1 < len(line) {
				i++
				continue
			}
			if c == state.quote {
				state.quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			state.quote = c
			continue
		}
		if c == '/' && i+1 < len(line) && line[i+1] == '*' {
			state.inBlockComment = true
			i++
			continue
		}
		if (c == '#' && state.parenDepth == 0 && lexical.HashStartsComment(line, i)) ||
			(c == '/' && i+1 < len(line) && line[i+1] == '/') {
			break
		}
		switch c {
		case '(':
			state.parenDepth++
		case ')':
			if state.parenDepth > 0 {
				state.parenDepth--
			}
		case '{':
			delta++
		case '}':
			delta--
		}
	}
	return delta
}
