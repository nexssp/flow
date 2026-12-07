package require

import (
	"fmt"
	"strings"

	"github.com/nexssp/kernel/xerr"

	compiler "github.com/nexssp/flow/compiler"
)

// parseInlineOptions reads a `{ ... }` block whose opening brace is
// inside a line that already carries the module spec.
func parseInlineOptions(inline string, lines []string, startLine int) (opts map[string]string, next int, err error) {
	inline = stripRequirementComment(inline)
	if closeIndex := optionCloseBrace(inline); closeIndex >= 0 {
		if trailing := strings.TrimSpace(inline[closeIndex+1:]); trailing != "" {
			return nil, 0, xerr.Validation(fmt.Sprintf("unexpected content after options block: %q", trailing))
		}
		options, err := splitOptions(inline[1:closeIndex])
		return options, startLine + 1, err
	}

	var buffer strings.Builder
	buffer.WriteString(inline[1:])
	buffer.WriteByte(' ')

	for i := startLine + 1; i < len(lines); i++ {
		line := stripRequirementComment(lines[i])
		if closeIndex := optionCloseBrace(line); closeIndex >= 0 {
			if trailing := strings.TrimSpace(line[closeIndex+1:]); trailing != "" {
				return nil, 0, xerr.Validation(fmt.Sprintf("unexpected content after options block: %q", trailing))
			}
			buffer.WriteString(line[:closeIndex])
			options, err := splitOptions(buffer.String())
			return options, i + 1, err
		}
		buffer.WriteString(line)
		buffer.WriteByte('\n')
	}
	return nil, 0, xerr.Validation("unclosed `{`")
}

// parseBlockOptions reads a `{ ... }` block that starts on its own line.
func parseBlockOptions(lines []string, start int) (opts map[string]string, next int, err error) {
	var buffer strings.Builder
	for i := start; i < len(lines); i++ {
		line := stripRequirementComment(lines[i])
		if i == start {
			if openIndex := strings.IndexByte(line, '{'); openIndex >= 0 {
				line = line[openIndex+1:]
			}
		}
		if closeIndex := optionCloseBrace(line); closeIndex >= 0 {
			if trailing := strings.TrimSpace(line[closeIndex+1:]); trailing != "" {
				return nil, 0, xerr.Validation(fmt.Sprintf("unexpected content after options block: %q", trailing))
			}
			buffer.WriteString(line[:closeIndex])
			options, err := splitOptions(buffer.String())
			return options, i + 1, err
		}
		buffer.WriteString(line)
		buffer.WriteByte('\n')
	}
	return nil, 0, xerr.Validation("unclosed `{`")
}

// splitOptions parses `key: value, key: value` pairs.
func splitOptions(raw string) (map[string]string, error) {
	out := make(map[string]string)
	for _, commaPart := range compiler.SplitTopLevel(raw, ',') {
		for _, pair := range compiler.SplitTopLevel(commaPart, '\n') {
			pair = strings.TrimSpace(pair)
			if pair == "" {
				continue
			}
			colon := compiler.IndexTopLevel(pair, ':')
			if colon < 0 {
				return nil, xerr.Validation(fmt.Sprintf("expected `key: value`, got %q", pair))
			}
			key := strings.TrimSpace(pair[:colon])
			if key == "" {
				return nil, xerr.Validation(fmt.Sprintf("empty key in %q", pair))
			}
			if _, exists := out[key]; exists {
				return nil, xerr.Validation(fmt.Sprintf("duplicate option %q", key))
			}
			out[key] = compiler.TrimQuotes(strings.TrimSpace(pair[colon+1:]))
		}
	}
	return out, nil
}

// optionCloseBrace finds a structural '}' while ignoring braces inside quoted values.
func optionCloseBrace(s string) int {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(s) {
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
		if c == '}' {
			return i
		}
	}
	return -1
}
