package cli

import (
	"slices"
	"strings"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/internal/lexical"
)

type lspActionNamer interface {
	ActionNames() []string
}

const lspActionParallelBlock = "parallel"

func (s *flowLanguageServer) actionCompletions(uri, source string, position lspPosition) []map[string]any {
	offset, ok := lspPositionToByteOffset(source, position)
	if !ok {
		return nil
	}

	entry := s.schemaCacheEntry(uri, source)
	registry, ok := entry.config.Resolver.(lspActionNamer)
	if !ok {
		return nil
	}
	canonicalNames := registry.ActionNames()
	actionNames := lspActionCompletionNames(canonicalNames)
	start, end, prefix, ok := lspActionCompletionRange(source, entry.sourceIndex, offset)
	if !ok {
		return nil
	}

	rangeEdit := lspRangeForByteOffsets(source, start, end)
	items := make([]map[string]any, 0)
	for _, name := range actionNames {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		items = append(items, map[string]any{
			"label":      name,
			"kind":       3,
			"filterText": name,
			"insertText": name,
			"textEdit": map[string]any{
				lspNewTextKey: name,
				lspRangeKey:   rangeEdit,
			},
		})
	}
	return items
}

func lspActionCompletionNames(canonicalNames []string) []string {
	keywords := make(map[string]string, len(compiler.KeywordMappings()))
	for _, mapping := range compiler.KeywordMappings() {
		keywords[mapping.Target] = mapping.Keyword
	}

	names := make([]string, 0, len(canonicalNames))
	for _, name := range canonicalNames {
		if keyword, ok := keywords[name]; ok {
			names = append(names, keyword)
			continue
		}
		if strings.HasPrefix(name, "runtime.") {
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func lspActionCompletionRange(
	source string,
	index compiler.SourceIndex,
	cursor int,
) (start, end int, prefix string, ok bool) {
	if cursor < 0 || cursor > len(source) || lspActionCursorInComment(source, index, cursor) {
		return 0, 0, "", false
	}
	for tokenIndex, token := range index.Tokens {
		if token.Span.Start > cursor {
			break
		}
		if cursor >= token.Span.Start && cursor <= token.Span.End && token.Type == compiler.TokIdent {
			blocked, _ := lspActionContextAt(index, token.Span.Start)
			if token.InsideProjection || blocked || lspActionModifierPrefix(index, tokenIndex) {
				return 0, 0, "", false
			}
			return token.Span.Start, token.Span.End, source[token.Span.Start:cursor], true
		}
		if cursor >= token.Span.Start && cursor < token.Span.End {
			return 0, 0, "", false
		}
	}
	if !lspActionPositionAtOffset(source, index, cursor) {
		return 0, 0, "", false
	}
	return cursor, cursor, "", true
}

func lspActionPositionAtOffset(source string, index compiler.SourceIndex, cursor int) bool {
	if lspActionCursorInComment(source, index, cursor) {
		return false
	}
	blocked, enclosingBlock := lspActionContextAt(index, cursor)
	if blocked {
		return false
	}
	if lspActionAtPipelineBodyStart(source, index, cursor, enclosingBlock) {
		return true
	}
	previous, previousIndex, insideToken := lspActionPreviousToken(index, cursor)
	if insideToken {
		return false
	}
	if previous == nil {
		return true
	}
	if previous.InsideProjection {
		return false
	}
	return lspActionPositionAfterToken(index, previous.Type, previousIndex, enclosingBlock)
}

func lspActionAtPipelineBodyStart(source string, index compiler.SourceIndex, cursor int, enclosingBlock string) bool {
	if enclosingBlock == lspActionParallelBlock {
		return false
	}
	lineStart := strings.LastIndex(source[:cursor], "\n") + 1
	if strings.TrimSpace(source[lineStart:cursor]) != "" {
		return false
	}
	for _, block := range index.Blocks {
		if block.Kind == lspSourceKindPipeline && cursor >= block.BodySpan.Start && cursor <= block.BodySpan.End {
			return true
		}
	}
	return false
}

func lspActionPreviousToken(index compiler.SourceIndex, cursor int) (*compiler.SourceToken, int, bool) {
	var previous *compiler.SourceToken
	previousIndex := -1
	for i := range index.Tokens {
		token := &index.Tokens[i]
		if cursor > token.Span.Start && cursor < token.Span.End {
			return nil, -1, true
		}
		if token.Span.End <= cursor {
			previous = token
			previousIndex = i
			continue
		}
		break
	}
	return previous, previousIndex, false
}

func lspActionPositionAfterToken(index compiler.SourceIndex, tokenType compiler.TokenType, tokenIndex int, enclosingBlock string) bool {
	switch tokenType {
	case compiler.TokArrow, compiler.TokOrOr, compiler.TokAmpersand, compiler.TokQuestion:
		return true
	case compiler.TokComma:
		return enclosingBlock != lspActionParallelBlock
	case compiler.TokColon:
		return enclosingBlock == lspActionParallelBlock && lspActionParallelBranchValue(index, tokenIndex)
	case compiler.TokLParen:
		return true
	case compiler.TokLBrace:
		return enclosingBlock != "" && enclosingBlock != lspActionParallelBlock
	case compiler.TokEOF, compiler.TokIdent, compiler.TokString, compiler.TokNumber,
		compiler.TokPipe, compiler.TokRParen, compiler.TokRBrace, compiler.TokLBracket,
		compiler.TokRBracket, compiler.TokEquals, compiler.TokHash, compiler.TokTilde,
		compiler.TokAtBrace, compiler.TokAtPrompt, compiler.TokInvalid:
		return false
	}
	return false
}

func lspActionParallelBranchValue(index compiler.SourceIndex, colonIndex int) bool {
	if colonIndex < 2 || colonIndex >= len(index.Tokens) || index.Tokens[colonIndex].Type != compiler.TokColon {
		return false
	}
	labelIndex := colonIndex - 1
	if index.Tokens[labelIndex].Type != compiler.TokIdent {
		return false
	}
	previousType := index.Tokens[labelIndex-1].Type
	if previousType == compiler.TokComma {
		return true
	}
	if previousType != compiler.TokLBrace {
		return false
	}
	// The label directly follows a '{': it is a parallel branch label only
	// when that brace opens a `parallel { ... }` block (ident `parallel`
	// immediately before it), not a directive block such as `@pipeline`.
	braceIndex := labelIndex - 1
	return braceIndex >= 1 && index.Tokens[braceIndex-1].Type == compiler.TokIdent &&
		index.Tokens[braceIndex-1].Text == lspActionParallelBlock
}

type lspActionContextFrame struct {
	tokenType  compiler.TokenType
	blocked    bool
	projection bool
	block      string
}

func lspActionContextAt(index compiler.SourceIndex, cursor int) (blocked bool, enclosingBlock string) {
	if lspActionInsideAtBrace(index, cursor) {
		return true, ""
	}
	frames := lspActionContextFramesAt(index, cursor)
	for _, frame := range slices.Backward(frames) {
		if frame.blocked || frame.tokenType == compiler.TokLBracket || frame.projection {
			return true, ""
		}
		if frame.tokenType == compiler.TokLBrace && enclosingBlock == "" {
			enclosingBlock = frame.block
		}
	}
	return false, enclosingBlock
}

func lspActionInsideAtBrace(index compiler.SourceIndex, cursor int) bool {
	for _, token := range index.Tokens {
		if token.Span.Start >= cursor {
			return false
		}
		if token.Type == compiler.TokAtBrace && cursor < token.Span.End {
			return true
		}
	}
	return false
}

func lspActionContextFramesAt(index compiler.SourceIndex, cursor int) []lspActionContextFrame {
	frames := make([]lspActionContextFrame, 0)
	previousType := compiler.TokEOF
	previousText := ""
	for _, token := range index.Tokens {
		if token.Span.Start >= cursor {
			break
		}
		switch token.Type {
		case compiler.TokLParen:
			// loop's first argument is a Flow body; other identifier calls take values.
			blocked := previousType == compiler.TokIdent && previousText != "loop"
			frames = append(frames, lspActionContextFrame{tokenType: token.Type, blocked: blocked})
		case compiler.TokLBracket:
			frames = append(frames, lspActionContextFrame{tokenType: token.Type})
		case compiler.TokLBrace:
			// A directive header (@pipeline name { ... }) ends in TokAtPrompt;
			// its brace opens the directive block, not a projection.
			projection := lspActionHasProjection(frames) || previousType != compiler.TokIdent && previousType != compiler.TokRParen && previousType != compiler.TokAtPrompt
			block := lspActionBlockName(previousType, previousText, projection)
			frames = append(frames, lspActionContextFrame{tokenType: token.Type, projection: projection, block: block})
		case compiler.TokRParen:
			frames = lspActionPopContextFrame(frames, compiler.TokLParen)
		case compiler.TokRBracket:
			frames = lspActionPopContextFrame(frames, compiler.TokLBracket)
		case compiler.TokRBrace:
			frames = lspActionPopContextFrame(frames, compiler.TokLBrace)
		case compiler.TokEOF, compiler.TokIdent, compiler.TokString, compiler.TokNumber,
			compiler.TokArrow, compiler.TokPipe, compiler.TokAmpersand, compiler.TokOrOr,
			compiler.TokColon, compiler.TokEquals, compiler.TokComma, compiler.TokQuestion,
			compiler.TokHash, compiler.TokTilde, compiler.TokAtBrace, compiler.TokAtPrompt,
			compiler.TokInvalid:
			// These tokens do not open or close a completion context.
		}
		previousType = token.Type
		previousText = token.Text
	}
	return frames
}

func lspActionBlockName(previousType compiler.TokenType, previousText string, projection bool) string {
	if projection {
		return ""
	}
	switch previousType {
	case compiler.TokIdent:
		return previousText
	case compiler.TokRParen:
		return "control"
	case compiler.TokEOF, compiler.TokString, compiler.TokNumber, compiler.TokArrow,
		compiler.TokPipe, compiler.TokAmpersand, compiler.TokOrOr, compiler.TokLParen,
		compiler.TokLBrace, compiler.TokRBrace, compiler.TokLBracket, compiler.TokRBracket,
		compiler.TokColon, compiler.TokEquals, compiler.TokComma, compiler.TokQuestion,
		compiler.TokHash, compiler.TokTilde, compiler.TokAtBrace, compiler.TokAtPrompt,
		compiler.TokInvalid:
		return ""
	}
	return ""
}

func lspActionHasProjection(frames []lspActionContextFrame) bool {
	for _, frame := range frames {
		if frame.projection {
			return true
		}
	}
	return false
}

func lspActionPopContextFrame(frames []lspActionContextFrame, tokenType compiler.TokenType) []lspActionContextFrame {
	for index, frame := range slices.Backward(frames) {
		if frame.tokenType == tokenType {
			return frames[:index]
		}
	}
	return frames
}

func lspActionModifierPrefix(index compiler.SourceIndex, tokenIndex int) bool {
	if tokenIndex < 1 || tokenIndex >= len(index.Tokens) {
		return false
	}
	tokens := index.Tokens
	colonIndex := -1
	if tokens[tokenIndex-1].Type == compiler.TokColon && tokens[tokenIndex-1].Span.End == tokens[tokenIndex].Span.Start {
		colonIndex = tokenIndex - 1
	} else if tokens[tokenIndex-1].Type == compiler.TokEquals && tokenIndex >= 4 &&
		tokens[tokenIndex-2].Type == compiler.TokIdent && tokens[tokenIndex-3].Type == compiler.TokColon {
		colonIndex = tokenIndex - 3
	}
	if colonIndex < 0 || lspActionParallelBranchValue(index, colonIndex) {
		return false
	}
	return true
}

func lspActionCursorInComment(source string, index compiler.SourceIndex, cursor int) bool {
	start := 0
	for _, token := range index.Tokens {
		if token.Span.End <= cursor && token.Span.End > start {
			start = token.Span.End
		}
	}
	return lspActionScanCommentRegion(source, start, cursor)
}

func lspActionScanCommentRegion(source string, start, cursor int) bool {
	for offset := start; offset < cursor; {
		next, inComment := lspActionCommentAt(source, offset, cursor)
		if inComment {
			return true
		}
		offset = next
	}
	return false
}

func lspActionCommentAt(source string, offset, cursor int) (int, bool) {
	switch {
	case source[offset] == '/' && offset+1 < cursor && source[offset+1] == '/':
		return lspActionLineCommentEnd(source, offset, cursor)
	case source[offset] == '/' && offset+1 < cursor && source[offset+1] == '*':
		commentEnd := strings.Index(source[offset+2:], "*/")
		if commentEnd < 0 {
			return cursor, true
		}
		commentEnd += offset + 4
		return commentEnd, cursor < commentEnd
	case source[offset] == '#' && lexical.HashStartsComment(source, offset):
		return lspActionLineCommentEnd(source, offset, cursor)
	case source[offset] == '\'' || source[offset] == '"' || source[offset] == '`':
		return lspActionQuotedEnd(source, offset, cursor), false
	default:
		return offset + 1, false
	}
}

func lspActionLineCommentEnd(source string, offset, cursor int) (int, bool) {
	lineEnd := strings.IndexByte(source[offset:], '\n')
	if lineEnd < 0 {
		return len(source), true
	}
	lineEnd += offset
	return lineEnd + 1, cursor <= lineEnd
}

func lspActionQuotedEnd(source string, offset, cursor int) int {
	quote := source[offset]
	offset++
	for offset < cursor {
		if source[offset] == '\\' && offset+1 < len(source) {
			offset += 2
			continue
		}
		if source[offset] == quote {
			return offset + 1
		}
		offset++
	}
	return cursor
}
