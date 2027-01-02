package formatter

import (
	"strings"

	"github.com/nexssp/flow/internal/lexical"
)

// MigrateLegacyBlocks rewrites legacy @pipeline blocks to braced form:
// `@pipeline name ... @end` gains its opening brace, and the standalone
// `@end` closing the pipeline becomes `}` at the same indentation. The
// rewrite is lexical-aware: `@end` and braces inside quoted strings
// (including multi-line) and comments are left untouched, nested @scope
// blocks and braced expressions keep their depth, and already-braced
// sources pass through unchanged (idempotent). Opaque foreign blocks such
// as `@go action ... @end` are never touched: `@end` stays their terminator.
func MigrateLegacyBlocks(source string) string {
	source = strings.ReplaceAll(strings.ReplaceAll(source, "\r\n", "\n"), "\r", "\n")
	if source == "" {
		return source
	}
	lines := strings.Split(source, "\n")
	out := append([]string(nil), lines...)
	var flow flowScanState
	var goBody goBodyScanState
	blockDepth := 0 // open legacy pipeline blocks awaiting their '@end'
	goDepth := 0    // open @go blocks (0 = outside); their '@end' is kept
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if goDepth > 0 {
			// Inside an opaque @go body: only the terminating '@end'
			// outside Go raw strings and block comments matters;
			// everything else stays verbatim.
			if trimmed == "@end" && !goBody.inRaw && !goBody.inBlockComment {
				goDepth = 0
			}
			goBody.scanLine(line)
			continue
		}
		if blockDepth > 0 {
			// Body of a legacy pipeline: watch for the terminator, but
			// never rewrite '@end' inside strings or comments.
			if trimmed == "@end" && !flow.inString() && !flow.inComment() {
				out[index] = leadingWhitespace(line) + "}"
				blockDepth--
				flow.scanLine(line)
				continue
			}
			flow.scanLine(line)
			continue
		}
		// Top level. Opaque foreign blocks (@go action ... @end) pass
		// through untouched; only a legacy @pipeline header is rewritten.
		if isGoActionHeader(trimmed) {
			goDepth = 1
			goBody = goBodyScanState{}
			continue
		}
		if isPipelineHeader(trimmed) {
			if headerHasBrace(line) || pipelineHeaderBracedOnContinuation(lines, index) {
				flow.scanLine(line)
			} else {
				out[index] = appendBraceToHeaderLine(line)
				blockDepth++
				flow.scanLine(line)
			}
			continue
		}
		if trimmed == "@end" && !flow.inString() && !flow.inComment() {
			// Stray legacy terminator with no open pipeline: still rewrite
			// to '}' so a subsequent format/compile reports the real
			// problem instead of a stale '@end'.
			out[index] = leadingWhitespace(line) + "}"
			flow.scanLine(line)
			continue
		}
		flow.scanLine(line)
	}
	return strings.Join(out, "\n")
}

func isPipelineHeader(trimmed string) bool {
	return trimmed == "@pipeline" ||
		strings.HasPrefix(trimmed, "@pipeline ") ||
		strings.HasPrefix(trimmed, "@pipeline\t") ||
		strings.HasPrefix(trimmed, "@pipeline:") ||
		strings.HasPrefix(trimmed, "@pipeline#") ||
		strings.HasPrefix(trimmed, "@pipeline//") ||
		strings.HasPrefix(trimmed, "@pipeline(")
}

func isGoActionHeader(trimmed string) bool {
	fields := strings.Fields(trimmed)
	return len(fields) >= 2 && fields[0] == "@go" && fields[1] == "action"
}

// goBodyScanState tracks only the Go lexical state that can hide a
// terminator-looking line inside an opaque @go body: raw strings and
// block comments. Interpreted strings and runes cannot span lines in Go.
type goBodyScanState struct {
	inRaw          bool
	inBlockComment bool
}

func (state *goBodyScanState) scanLine(line string) {
	for i := 0; i < len(line); i++ {
		c := line[i]
		if state.inRaw {
			if c == '`' {
				state.inRaw = false
			}
			continue
		}
		if state.inBlockComment {
			if c == '*' && i+1 < len(line) && line[i+1] == '/' {
				state.inBlockComment = false
				i++
			}
			continue
		}
		switch c {
		case '`':
			state.inRaw = true
		case '/':
			if i+1 < len(line) && line[i+1] == '*' {
				state.inBlockComment = true
				i++
			} else if i+1 < len(line) && line[i+1] == '/' {
				return
			}
		case '"', '\'':
			quote := c
			for i++; i < len(line); i++ {
				if line[i] == '\\' {
					i++
					continue
				}
				if line[i] == quote {
					break
				}
			}
		}
	}
}

// pipelineHeaderBracedOnContinuation reports whether a later indented
// colon-only continuation line of this header already carries the opening
// brace, so the migrator leaves the header untouched.
func pipelineHeaderBracedOnContinuation(lines []string, index int) bool {
	indent := len(lines[index]) - len(strings.TrimLeft(lines[index], " \t"))
	for i := index + 1; i < len(lines); i++ {
		text := strings.TrimSpace(lines[i])
		if text == "" || lexical.IsHeaderComment(text) {
			continue
		}
		if !strings.HasPrefix(text, ":") {
			return false
		}
		if len(lines[i])-len(strings.TrimLeft(lines[i], " \t")) <= indent {
			return false
		}
		if headerHasBrace(lines[i]) {
			return true
		}
	}
	return false
}

// headerHasBrace reports whether the header line carries an unquoted '{'
// before any trailing comment.
func headerHasBrace(line string) bool {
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
		switch {
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case c == '{':
			return true
		case c == '#' || c == '/' && i+1 < len(line) && line[i+1] == '/':
			return false
		}
	}
	return false
}

// appendBraceToHeaderLine adds " {" at the end of the header's significant
// text, before a trailing comment when one is present.
func appendBraceToHeaderLine(line string) string {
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
		if c == '"' || c == '\'' || c == '`' {
			quote = c
			continue
		}
		if c == '#' || c == '/' && i+1 < len(line) && line[i+1] == '/' {
			return strings.TrimRight(line[:i], " \t") + " { " + strings.TrimSpace(line[i:])
		}
	}
	return strings.TrimRight(line, " \t") + " {"
}

// flowScanState tracks Flow string and block-comment state across lines so
// terminator-looking text inside them is never rewritten.
type flowScanState struct {
	quote          byte
	inBlockComment bool
}

func (state *flowScanState) inString() bool  { return state.quote != 0 }
func (state *flowScanState) inComment() bool { return state.inBlockComment }

//nolint:gocyclo // String/comment state machine mirrors the Flow lexer.
func (state *flowScanState) scanLine(line string) {
	for i := 0; i < len(line); i++ {
		c := line[i]
		if state.inBlockComment {
			if c == '*' && i+1 < len(line) && line[i+1] == '/' {
				state.inBlockComment = false
				i++
			}
			continue
		}
		if state.quote != 0 {
			if lexical.BackslashEscapesNext(state.quote, c, i+1 < len(line)) {
				i++
				continue
			}
			if c == state.quote {
				state.quote = 0
			}
			continue
		}
		switch {
		case c == '"' || c == '\'' || c == '`':
			state.quote = c
		case c == '/' && i+1 < len(line) && line[i+1] == '*':
			state.inBlockComment = true
			i++
		case c == '/' && i+1 < len(line) && line[i+1] == '/':
			return
		case c == '#':
			// '#' comments are line-local in Flow headers; inside a
			// pipeline body a '#' at line start also comments the rest.
			if i == 0 || line[i-1] == ' ' || line[i-1] == '\t' {
				return
			}
		}
	}
}
