package projection

import (
	"strings"

	"github.com/nexssp/flow/internal/identifier"
	"github.com/nexssp/flow/internal/lexical"
)

func wrapCollectionClosureMapLiterals(source string) string {
	if !strings.ContainsRune(source, '{') || !strings.ContainsRune(source, '(') {
		return source
	}
	var out strings.Builder
	out.Grow(len(source))
	var quote byte
	for index := 0; index < len(source); {
		if quote != 0 {
			next, nextQuote := advanceProjectionQuote(source, index, quote)
			out.WriteString(source[index:next])
			index, quote = next, nextQuote
			continue
		}
		if isProjectionQuote(source[index]) {
			quote = source[index]
			out.WriteByte(source[index])
			index++
			continue
		}
		if next, handled := skipClosureScanTrivia(source, index); handled {
			out.WriteString(source[index:next])
			index = next
			continue
		}
		if identifier.IsStartByte(source[index]) && !isClosureMemberAccessBefore(source, index) {
			end := scanClosureIdentifierEnd(source, index)
			name := source[index:end]
			open := skipClosureSpaceAndComments(source, end)
			if isCollectionClosureBuiltin(name) && open < len(source) && source[open] == '(' {
				if closeParen, ok := findClosureMatchingParen(source, open); ok {
					out.WriteString(source[index : open+1])
					out.WriteString(wrapBuiltinCallArguments(source[open+1 : closeParen]))
					out.WriteByte(')')
					index = closeParen + 1
					continue
				}
			}
			out.WriteString(name)
			index = end
			continue
		}
		out.WriteByte(source[index])
		index++
	}
	return out.String()
}

func wrapBuiltinCallArguments(args string) string {
	spans := splitProjectionEntrySpans(args)
	var out strings.Builder
	out.Grow(len(args) + 4)
	cursor := 0
	for _, span := range spans {
		out.WriteString(args[cursor:span.start])
		rawArg := args[span.start:span.end]
		out.WriteString(wrapBuiltinClosureArgument(rawArg))
		cursor = span.end
	}
	out.WriteString(args[cursor:])
	return out.String()
}

func wrapBuiltinClosureArgument(rawArg string) string {
	leading := skipClosureSpaceAndComments(rawArg, 0)
	if leading >= len(rawArg) || rawArg[leading] != '{' {
		return wrapCollectionClosureMapLiterals(rawArg)
	}
	closeBrace, ok := findClosureMatchingBrace(rawArg, leading)
	if !ok || !projectionTailIsTrivia(rawArg, closeBrace+1) {
		return wrapCollectionClosureMapLiterals(rawArg)
	}
	inner := rawArg[leading+1 : closeBrace]
	if !looksLikeClosureMapLiteral(inner) {
		return wrapCollectionClosureMapLiterals(rawArg)
	}
	transformedInner := wrapCollectionClosureMapLiterals(inner)
	return rawArg[:leading] + "({" + transformedInner + "})" + rawArg[closeBrace+1:]
}

func looksLikeClosureMapLiteral(inner string) bool {
	pos := skipClosureSpaceAndComments(inner, 0)
	if pos >= len(inner) || inner[pos] == '{' {
		return false
	}
	if strings.HasPrefix(inner[pos:], "...") {
		return true
	}
	var keyEnd int
	switch {
	case inner[pos] == '"' || inner[pos] == '\'':
		end, ok := projectionQuotedLiteralEnd(inner, pos)
		if !ok {
			return false
		}
		keyEnd = end
	case identifier.IsStartByte(inner[pos]):
		keyEnd = scanClosureIdentifierEnd(inner, pos)
	default:
		return false
	}
	afterKey := skipClosureSpaceAndComments(inner, keyEnd)
	return afterKey < len(inner) && inner[afterKey] == ':'
}

func isCollectionClosureBuiltin(name string) bool {
	switch name {
	case "all", "any", "one", "none", "map", "filter", "count",
		"sortBy", "groupBy", "find", "findIndex", "findLast", "findLastIndex", "reduce":
		return true
	default:
		return false
	}
}

func isClosureMemberAccessBefore(source string, index int) bool {
	if index > 0 && identifier.IsContinueByte(source[index-1]) {
		return true
	}
	return previousProjectionSignificant(source, index) == '.'
}

func scanClosureIdentifierEnd(source string, start int) int {
	pos := start
	for pos < len(source) && identifier.IsContinueByte(source[pos]) {
		pos++
	}
	return pos
}

func skipClosureSpaceAndComments(source string, pos int) int {
	for pos < len(source) {
		if isProjectionWhitespace(source[pos]) {
			pos++
			continue
		}
		if next, handled := skipClosureScanTrivia(source, pos); handled {
			pos = next
			continue
		}
		break
	}
	return pos
}

func skipClosureScanTrivia(source string, index int) (int, bool) {
	if source[index] == '#' && lexical.IsHashLineComment(source, index) {
		return skipProjectionComment(source, index), true
	}
	if source[index] == '/' && index+1 < len(source) {
		if source[index+1] == '/' {
			return skipProjectionComment(source, index), true
		}
		if source[index+1] == '*' {
			if end, ok := projectionBlockCommentEnd(source, index); ok {
				return end, true
			}
		}
	}
	return index, false
}

func findClosureMatchingParen(source string, open int) (int, bool) {
	depth := 1
	var quote byte
	for index := open + 1; index < len(source); {
		if quote != 0 {
			index, quote = advanceProjectionQuote(source, index, quote)
			continue
		}
		current := source[index]
		if isProjectionQuote(current) {
			quote = current
			index++
			continue
		}
		if next, handled := skipClosureScanTrivia(source, index); handled {
			index = next
			continue
		}
		switch current {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return index, true
			}
		}
		index++
	}
	return 0, false
}

func findClosureMatchingBrace(source string, open int) (int, bool) {
	depth := 1
	var quote byte
	for index := open + 1; index < len(source); {
		if quote != 0 {
			index, quote = advanceProjectionQuote(source, index, quote)
			continue
		}
		current := source[index]
		if isProjectionQuote(current) {
			quote = current
			index++
			continue
		}
		if next, handled := skipClosureScanTrivia(source, index); handled {
			index = next
			continue
		}
		switch current {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return index, true
			}
		}
		index++
	}
	return 0, false
}
