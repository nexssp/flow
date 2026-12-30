package lexical

import "strings"

// SkipQuoted returns the index after a quoted string starting at start. It
// treats backslash escapes literally except in raw backtick strings and
// returns len(source) when the string is unterminated.
func SkipQuoted(source string, start int) int {
	quote := source[start]
	for index := start + 1; index < len(source); index++ {
		if source[index] == '\\' && quote != '`' {
			index++
			continue
		}
		if source[index] == quote {
			return index + 1
		}
	}
	return len(source)
}

// SkipLineComment returns the newline index ending a line comment, or
// len(source) when the comment reaches the end of the input. The newline is
// left for the caller.
func SkipLineComment(source string, start int) int {
	if end := strings.IndexByte(source[start:], '\n'); end >= 0 {
		return start + end
	}
	return len(source)
}

// SkipBlockComment returns the index after the closing delimiter, or
// len(source) for an unterminated comment.
func SkipBlockComment(source string, start int) int {
	if end := strings.Index(source[start+2:], "*/"); end >= 0 {
		return start + 2 + end + 2
	}
	return len(source)
}
