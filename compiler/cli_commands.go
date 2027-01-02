package compiler

import (
	"strings"

	"github.com/nexssp/flow/internal/lexical"
)

// SourceDeclaresCLICommand reports whether any source in the snapshot declares
// a TCLI route for command. Only @pipeline declaration headers are considered;
// comments, strings, and @config blocks are ignored. The :cli modifier syntax
// is parsed with Flow's own declaration-header rules.
func SourceDeclaresCLICommand(sources SourceMap, command string) bool {
	command = strings.TrimSpace(command)
	if command == "" {
		return false
	}
	for _, source := range sources {
		if _, ok := sourceCLICommands(source)[command]; ok {
			return true
		}
	}
	return false
}

func sourceCLICommands(source string) map[string]struct{} {
	commands := make(map[string]struct{})
	lines := strings.Split(source, "\n")
	for index := range lines {
		lines[index] = strings.TrimSuffix(lines[index], "\r")
	}
	for index := range pipelineDeclarationLines(source) {
		if index < 0 || index >= len(lines) {
			continue
		}
		addCLICommandNames(commands, pipelineDeclarationModifiers(lines, index))
	}
	return commands
}

func pipelineDeclarationLines(source string) map[int]struct{} {
	lines := make(map[int]struct{})
	sourceLines := strings.Split(source, "\n")
	lexer := NewLexer(source)
	for token := lexer.Next(); token.Type != TokEOF; token = lexer.Next() {
		if token.Type == TokAtPrompt && strings.HasPrefix(token.Lit, "pipeline") &&
			(len(token.Lit) == len("pipeline") || token.Lit[len("pipeline")] == ' ' || token.Lit[len("pipeline")] == '\t') {
			index := token.Line - 1
			if index < 0 || index >= len(sourceLines) {
				continue
			}
			trimmed := strings.TrimLeft(sourceLines[index], " \t\r")
			if strings.HasPrefix(trimmed, "@pipeline") &&
				(len(trimmed) == len("@pipeline") || trimmed[len("@pipeline")] == ' ' || trimmed[len("@pipeline")] == '\t') {
				lines[index] = struct{}{}
			}
		}
	}
	return lines
}

func pipelineDeclarationModifiers(lines []string, index int) []string {
	line := lines[index]
	keywordStart := strings.Index(line, "@pipeline")
	if keywordStart < 0 {
		return nil
	}
	pos := skipSpaces(line, keywordStart+len("@pipeline"))
	for pos < len(line) && !strings.ContainsRune("( :\t#", rune(line[pos])) {
		pos++
	}
	if pos < len(line) && line[pos] == '(' {
		pos = skipSpaces(line, skipPipelineSignature(line, pos))
		if pos < len(line) && line[pos] == ':' {
			pos = skipPipelineReturnType(line, pos)
		}
	}

	var mods []string
	headerText := strings.TrimSpace(line[pos:])
	if strings.HasPrefix(headerText, "{") {
		headerText = ""
	} else if trimmed, found := strings.CutSuffix(headerText, "{"); found {
		headerText = strings.TrimSpace(trimmed)
	}
	if headerText != "" && !lexical.IsHeaderComment(headerText) {
		parsed, _, err := parseDeclarationModifiersDetailed(headerText, Position{Line: index + 1})
		if err != nil {
			return nil
		}
		mods = append(mods, parsed...)
	}
	indent := headerIndent(line)
	for next := index + 1; next < len(lines); next++ {
		text := strings.TrimSpace(lines[next])
		if text == "" || lexical.IsHeaderComment(text) {
			continue
		}
		if text == "{" {
			continue
		}
		if !strings.HasPrefix(text, ":") || headerIndent(lines[next]) <= indent {
			break
		}
		parsed, _, err := parseDeclarationModifiersDetailed(text, Position{Line: next + 1})
		if err != nil {
			break
		}
		mods = append(mods, parsed...)
	}
	return mods
}

func skipPipelineReturnType(line string, pos int) int {
	typeStart := pos + 1
	hasWhitespaceAfterColon := typeStart < len(line) && (line[typeStart] == ' ' || line[typeStart] == '\t')
	typeStart = skipSpaces(line, typeStart)
	isPrefixedType := typeStart < len(line) && (line[typeStart] == '!' || strings.HasPrefix(line[typeStart:], "[]"))
	if !hasWhitespaceAfterColon && !isPrefixedType {
		return pos
	}
	for typeStart < len(line) && !strings.ContainsRune(" \t:#", rune(line[typeStart])) {
		typeStart++
	}
	return typeStart
}

func skipSpaces(line string, pos int) int {
	for pos < len(line) && (line[pos] == ' ' || line[pos] == '\t') {
		pos++
	}
	return pos
}

func addCLICommandNames(commands map[string]struct{}, mods []string) {
	for _, mod := range mods {
		value, ok := strings.CutPrefix(mod, "cli=")
		if !ok {
			continue
		}
		names, _, _ := strings.Cut(value, ":")
		for name := range strings.SplitSeq(names, "|") {
			if name = strings.TrimSpace(name); name != "" {
				commands[name] = struct{}{}
			}
		}
	}
}

func skipPipelineSignature(line string, pos int) int {
	depth := 0
	var quote byte
	for pos < len(line) {
		char := line[pos]
		if quote != 0 {
			if char == '\\' && quote != '`' && pos+1 < len(line) {
				pos += 2
				continue
			}
			if char == quote {
				quote = 0
			}
			pos++
			continue
		}
		switch char {
		case '"', '\'', '`':
			quote = char
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return pos + 1
			}
		}
		pos++
	}
	return pos
}
