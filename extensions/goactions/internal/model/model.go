package model

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/nexssp/flow/compiler"
)

const MetadataKey = "goactions.actions"

// ActionSource is one source-defined Go action and its original header position.
type ActionSource struct {
	Name     string
	Function string
	Source   string
	Position compiler.Position
}

// ActionsFromMeta returns a copy of source-defined Go actions in metadata.
func ActionsFromMeta(meta map[string]any) []ActionSource {
	actions, _ := meta[MetadataKey].([]ActionSource)
	return append([]ActionSource(nil), actions...)
}

// ParseHeader accepts an @go action header with arbitrary whitespace and an
// optional trailing Flow line comment.
func ParseHeader(line string) (string, error) {
	fields := strings.Fields(stripHeaderComment(strings.TrimSpace(line)))
	if len(fields) != 3 || fields[0] != "@go" || fields[1] != "action" {
		return "", errors.New("expected `@go action <name>`")
	}
	if !ValidActionName(fields[2]) {
		return "", fmt.Errorf("invalid action name %q; use a Go identifier that begins with a letter", fields[2])
	}
	return fields[2], nil
}

// IsActionHeader recognizes the directive head even when the name is malformed,
// allowing preprocessing and source masking to consume the intended opaque block.
func IsActionHeader(line string) bool {
	fields := strings.Fields(stripHeaderComment(strings.TrimSpace(line)))
	return len(fields) >= 2 && fields[0] == "@go" && fields[1] == "action"
}

func stripHeaderComment(line string) string {
	for index := range len(line) {
		if index > 0 && line[index-1] != ' ' && line[index-1] != '\t' {
			continue
		}
		if line[index] == '#' || line[index] == '/' && index+1 < len(line) && line[index+1] == '/' {
			return strings.TrimRight(line[:index], " \t")
		}
	}
	return line
}

// FindBlockEnd returns the index of the standalone @end that closes an action
// block. It ignores marker-looking lines inside Go raw strings and block comments.
func FindBlockEnd(lines []string, start int) (int, bool) {
	if start < 0 || start >= len(lines) {
		return 0, false
	}
	var state goLexState
	for index := start + 1; index < len(lines); index++ {
		if !state.rawString && !state.blockComment && strings.TrimSpace(lines[index]) == "@end" {
			return index, true
		}
		state.scanLine(lines[index])
	}
	return len(lines), false
}

type goLexState struct {
	rawString    bool
	blockComment bool
}

func (state *goLexState) scanLine(line string) {
	for index := 0; index < len(line); index++ {
		char := line[index]
		if state.rawString {
			if char == '`' {
				state.rawString = false
			}
			continue
		}
		if state.blockComment {
			if char == '*' && index+1 < len(line) && line[index+1] == '/' {
				state.blockComment = false
				index++
			}
			continue
		}
		if char == '/' && index+1 < len(line) {
			switch line[index+1] {
			case '/':
				return
			case '*':
				state.blockComment = true
				index++
				continue
			}
		}
		if char == '`' {
			state.rawString = true
			continue
		}
		if char != '"' && char != '\'' {
			continue
		}
		quote := char
		for index++; index < len(line); index++ {
			if line[index] == '\\' {
				index++
				continue
			}
			if line[index] == quote {
				break
			}
		}
	}
}

// MaskSource blanks action blocks while preserving every byte offset and line
// ending, so Flow's source-level build analysis never tokenizes Go identifiers.
func MaskSource(source string) string {
	lines := strings.Split(source, "\n")
	for index := 0; index < len(lines); index++ {
		if !IsActionHeader(lines[index]) {
			continue
		}
		end, found := FindBlockEnd(lines, index)
		if !found {
			end = len(lines) - 1
		}
		for line := index; line <= end; line++ {
			lines[line] = blankLine(lines[line])
		}
		index = end
	}
	return strings.Join(lines, "\n")
}

func blankLine(line string) string {
	bytes := []byte(line)
	for index := range bytes {
		if bytes[index] != '\r' {
			bytes[index] = ' '
		}
	}
	return string(bytes)
}

// ValidActionName rejects names that cannot be exported as generated handler
// functions, including the blank identifier and leading underscores.
func ValidActionName(name string) bool {
	if name == "" {
		return false
	}
	for index, char := range name {
		if index == 0 {
			return unicode.IsLetter(char)
		}
		if char != '_' && !unicode.IsLetter(char) && !unicode.IsDigit(char) {
			return false
		}
	}
	return true
}

// ExportedName maps the action identifier to the generated handler identifier.
func ExportedName(name string) string {
	for index, char := range name {
		return string(unicode.ToUpper(char)) + name[index+len(string(char)):]
	}
	return ""
}
