// Package scope provides the `@scope :mods { ... }` directive. The
// header's modifiers become the effective policy for every atom
// declared inside the braces. Nested scopes override outer scopes on a
// per-modifier-name basis; an atom's own modifier always wins.
//
// Typical use:
//
//	@scope :timeout=5s :retry=3 {
//	  http.request
//	  json.parse
//	}
//
// The directive stores its line spans under the private meta key
// "scope.spans". compiler.Parser never sees these records; it consults a
// generic line-indexed modifier lookup that Bundle.OnPreprocess
// installs via compiler.WithLineModifiers.
package scope

import (
	"context"
	"errors"
	"fmt"
	"strings"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/internal/lexical"
)

// metaKey is the private slot where this extension keeps its parsed
// @scope declarations. Nothing outside this package reads or writes it.
const metaKey = "scope.spans"

// span is one parsed @scope block: the line range covered by its body
// and the modifiers declared in its header.
type span struct {
	file      string
	start     int
	end       int
	modifiers []string
}

func appendSpan(meta map[string]any, s span) {
	existing, _ := meta[metaKey].([]span)
	meta[metaKey] = append(existing, s)
}

func spansFromMeta(meta map[string]any) []span {
	s, _ := meta[metaKey].([]span)
	return s
}

// Directive parses `@scope :mods { ... }`.
var Directive = compiler.Directive{
	Name:    "scope",
	Example: "@scope :timeout=5s :retry=3 {\n  http.request\n}",
	Handler: handleDirective,
}

func handleDirective(_ context.Context, req compiler.DirectiveReq) (compiler.DirectiveRes, error) {
	pos := compiler.Position{File: req.File, Line: req.I + 1}
	line := strings.TrimSpace(req.Lines[req.I])

	header, after, ok := strings.Cut(line, "{")
	if !ok {
		return compiler.DirectiveRes{}, compiler.SourceError(pos, "@scope requires an opening '{'")
	}

	if strings.TrimSpace(after) != "" {
		return compiler.DirectiveRes{}, compiler.SourceError(pos,
			"@scope: body must start on the line after the opening '{'")
	}

	mods, err := parseScopeHeader(header)
	if err != nil {
		return compiler.DirectiveRes{}, compiler.SourceError(pos, "@scope: %v", err)
	}

	endLine := -1
	depth := 1
	inBlockComment := false
	for j := req.I + 1; j < len(req.Lines); j++ {
		depth += braceDelta(req.Lines[j], &inBlockComment)
		if depth <= 0 {
			endLine = j
			break
		}
	}
	if endLine < 0 {
		return compiler.DirectiveRes{}, compiler.SourceError(pos,
			"@scope: unclosed block, expected '}'")
	}

	appendSpan(req.Out, span{
		file:      req.File,
		start:     req.I + 2,
		end:       endLine,
		modifiers: mods,
	})

	return compiler.DirectiveRes{
		Next:       req.I + 1,
		BlankLines: []int{req.I, endLine},
	}, nil
}

// parseScopeHeader extracts `:mod` and `:mod=value` tokens from the
// text before `{`.
func parseScopeHeader(header string) ([]string, error) {
	header = strings.TrimSpace(header)
	if !strings.HasPrefix(header, "@scope") || (len(header) > len("@scope") && header[len("@scope")] != ' ' && header[len("@scope")] != '\t' && header[len("@scope")] != ':') {
		return nil, errors.New("malformed header")
	}
	header = strings.TrimSpace(strings.TrimPrefix(header, "@scope"))
	var mods []string
	rest := header
	for rest != "" {
		rest = strings.TrimSpace(rest)
		if rest == "" {
			break
		}
		if rest[0] != ':' {
			return nil, fmt.Errorf("unexpected header token %q", rest)
		}
		rest = rest[1:]

		key, remaining := readModKey(rest)
		rest = remaining
		if key == "" {
			return nil, errors.New("empty modifier name")
		}

		if rest == "" || rest[0] != '=' {
			mods = append(mods, key)
			rest = strings.TrimSpace(rest)
			continue
		}

		value, remaining := readModValue(rest[1:])
		if value == "" || strings.TrimSpace(remaining) != "" && !strings.HasPrefix(strings.TrimSpace(remaining), ":") {
			return nil, fmt.Errorf("invalid value for modifier %q", key)
		}
		rest = strings.TrimSpace(remaining)
		mods = append(mods, key+"="+value)
	}
	return mods, nil
}

func readModKey(rest string) (key, remaining string) {
	i := strings.IndexAny(rest, "= \t")
	if i < 0 {
		return strings.TrimSpace(rest), ""
	}
	return strings.TrimSpace(rest[:i]), rest[i:]
}

func readModValue(rest string) (value, remaining string) {
	if rest == "" {
		return "", ""
	}
	if rest[0] == '"' || rest[0] == '\'' {
		return readQuotedModValue(rest)
	}
	i := strings.IndexAny(rest, " \t")
	if i < 0 {
		return rest, ""
	}
	return rest[:i], rest[i:]
}

func readQuotedModValue(rest string) (value, remaining string) {
	quote := rest[0]
	rest = rest[1:]
	var sb strings.Builder
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if c == '\\' && i+1 < len(rest) {
			sb.WriteByte(rest[i+1])
			i++
			continue
		}
		if c == quote {
			return sb.String(), rest[i+1:]
		}
		sb.WriteByte(c)
	}
	return sb.String(), ""
}

//nolint:gocyclo // One pass keeps quote, comment, and brace state aligned.
func braceDelta(line string, inBlockComment *bool) int {
	delta := 0
	var quote byte
	i := 0
	for i < len(line) {
		c := line[i]

		if *inBlockComment {
			if c == '*' && i+1 < len(line) && line[i+1] == '/' {
				*inBlockComment = false
				i += 2
				continue
			}
			i++
			continue
		}

		if quote != 0 {
			if lexical.BackslashEscapesNext(quote, c, i+1 < len(line)) {
				i += 2
				continue
			}
			if c == quote {
				quote = 0
			}
			i++
			continue
		}

		if c == '#' {
			break
		}
		if c == '/' && i+1 < len(line) && line[i+1] == '/' {
			break
		}
		if c == '/' && i+1 < len(line) && line[i+1] == '*' {
			*inBlockComment = true
			i += 2
			continue
		}

		if c == '@' && i+1 < len(line) && line[i+1] == '{' {
			depth := 1
			i += 2
			for i < len(line) && depth > 0 {
				switch line[i] {
				case '{':
					depth++
				case '}':
					depth--
				}
				i++
			}
			continue
		}

		switch c {
		case '"', '\'', '`':
			quote = c
		case '{':
			delta++
		case '}':
			delta--
		}
		i++
	}
	return delta
}
