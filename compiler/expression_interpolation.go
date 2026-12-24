package compiler

import (
	"fmt"
	"strings"

	"github.com/nexssp/flow/internal/lexical"
)

// RewriteInterpolatedStrings lowers Flow f-strings (`f"text ${expr}"` and
// `f'text ${expr}'`) into ordinary expr-lang string concatenation. Literal
// segments keep their original escapes; interpolation expressions are wrapped
// with string(...) so scalar values format consistently. Escaped `\$` produces
// a literal dollar sign.
func RewriteInterpolatedStrings(source string) (string, error) {
	var out strings.Builder
	out.Grow(len(source))
	for i := 0; i < len(source); {
		if source[i] == '#' && lexical.HashStartsComment(source, i) {
			end := sourceLineEnd(source, i)
			out.WriteString(source[i:end])
			i = end
			continue
		}
		if source[i] == '/' && i+1 < len(source) && source[i+1] == '/' {
			end := sourceLineEnd(source, i)
			out.WriteString(source[i:end])
			i = end
			continue
		}
		if source[i] == '/' && i+1 < len(source) && source[i+1] == '*' {
			end := strings.Index(source[i+2:], "*/")
			if end < 0 {
				out.WriteString(source[i:])
				break
			}
			end = i + 2 + end + 2
			out.WriteString(source[i:end])
			i = end
			continue
		}
		if source[i] == 'f' && i+1 < len(source) && (source[i+1] == '"' || source[i+1] == '\'') &&
			(i == 0 || !isExpressionIdentContinue(source[i-1])) {
			rewritten, end, err := rewriteInterpolatedString(source, i+1)
			if err != nil {
				return "", err
			}
			out.WriteString(rewritten)
			i = end
			continue
		}
		if source[i] == '"' || source[i] == '\'' || source[i] == '`' {
			end, err := skipExpressionQuoted(source, i)
			if err != nil {
				out.WriteString(source[i:])
				break
			}
			out.WriteString(source[i:end])
			i = end
			continue
		}
		out.WriteByte(source[i])
		i++
	}
	return out.String(), nil
}

func sourceLineEnd(source string, index int) int {
	for index < len(source) && source[index] != '\n' && source[index] != '\r' {
		index++
	}
	return index
}

func rewriteInterpolatedString(source string, quoteIndex int) (string, int, error) {
	quote := source[quoteIndex]
	i := quoteIndex + 1
	var literal strings.Builder
	var parts []string
	flush := func() {
		if literal.Len() == 0 {
			return
		}
		parts = append(parts, string(quote)+literal.String()+string(quote))
		literal.Reset()
	}
	for i < len(source) {
		c := source[i]
		if c == '\\' && i+1 < len(source) {
			if source[i+1] == '$' {
				literal.WriteByte('$')
				i += 2
				continue
			}
			literal.WriteByte(c)
			literal.WriteByte(source[i+1])
			i += 2
			continue
		}
		if c == quote {
			i++
			if len(parts) == 0 {
				if literal.Len() == 0 {
					return string([]byte{quote, quote}), i, nil
				}
				return string(quote) + literal.String() + string(quote), i, nil
			}
			flush()
			return "(" + strings.Join(parts, " + ") + ")", i, nil
		}
		if c == '$' && i+1 < len(source) && source[i+1] == '{' {
			flush()
			expressionStart := i + 2
			end, err := scanInterpolatedExpressionEnd(source, expressionStart)
			if err != nil {
				return "", i, interpolationError(source, i, err.Error())
			}
			expression := strings.TrimSpace(source[expressionStart:end])
			if expression == "" {
				return "", i, interpolationError(source, i, `empty interpolation after "${"`)
			}
			nested, err := RewriteInterpolatedStrings(expression)
			if err != nil {
				return "", i, err
			}
			parts = append(parts, "string(("+nested+"))")
			i = end + 1
			continue
		}
		literal.WriteByte(c)
		i++
	}
	return "", i, interpolationError(source, quoteIndex, "unterminated interpolated string")
}

func scanInterpolatedExpressionEnd(source string, start int) (int, error) {
	depth := 1
	var quote byte
	for i := start; i < len(source); i++ {
		c := source[i]
		if quote != 0 {
			if quote != '`' && c == '\\' && i+1 < len(source) {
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
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, nil
			}
		}
	}
	return len(source), fmt.Errorf(`unclosed interpolation; expected "}"`)
}

func skipExpressionQuoted(source string, start int) (int, error) {
	quote := source[start]
	for i := start + 1; i < len(source); i++ {
		c := source[i]
		if quote != '`' && c == '\\' && i+1 < len(source) {
			i++
			continue
		}
		if c == quote {
			return i + 1, nil
		}
	}
	return len(source), fmt.Errorf("unterminated string literal")
}

func interpolationError(source string, offset int, message string) error {
	offset = min(max(offset, 0), len(source))
	line := 1 + strings.Count(source[:offset], "\n")
	column := offset - strings.LastIndex(source[:offset], "\n")
	return fmt.Errorf("f-string at line %d, column %d: %s", line, column, message)
}
