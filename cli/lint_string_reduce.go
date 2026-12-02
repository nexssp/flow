package cli

import (
	"strings"

	"github.com/expr-lang/expr/ast"
	exprparser "github.com/expr-lang/expr/parser"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/internal/lexical"
)

const lintStringReduceMessage = "string accumulation in reduce may repeatedly copy the growing string; prefer join(...) for string parts, or template.render for structured text"

func lintStringReduceIssues(path, source string) []LintIssue {
	var issues []LintIssue
	for offset := 0; offset < len(source); {
		switch source[offset] {
		case '"', '\'', '`':
			offset = lintSkipQuotedSource(source, offset)
			continue
		case '/':
			if offset+1 < len(source) && source[offset+1] == '/' {
				offset = lintSkipLineComment(source, offset)
				continue
			}
			if offset+1 < len(source) && source[offset+1] == '*' {
				offset = lintSkipBlockComment(source, offset)
				continue
			}
		case '#':
			if lexical.IsHashLineComment(source, offset) {
				offset = lintSkipLineComment(source, offset)
				continue
			}
		}

		if !lintIdentifierStart(source[offset]) {
			offset++
			continue
		}

		start := offset
		for offset < len(source) && lintIdentifierByte(source[offset]) {
			offset++
		}
		if source[start:offset] != "reduce" {
			continue
		}
		open := lintBareCallOpen(source, start, offset)
		if open < 0 {
			continue
		}
		callEnd, ok := lintCallClose(source, open)
		if !ok || !lintIsStringAccumulatorReduce(source[start:callEnd+1]) {
			continue
		}

		position := lintPositionAtOffset(path, source, start)
		issues = append(issues, LintIssue{
			File:    position.File,
			Line:    position.Line,
			Column:  position.Col,
			Kind:    lintIssueWarning,
			Message: lintStringReduceMessage,
		})
	}
	return issues
}

func lintIsStringAccumulatorReduce(source string) bool {
	tree, err := exprparser.Parse(compiler.PreprocessDots(source))
	if err != nil || tree == nil {
		return false
	}
	call, ok := tree.Node.(*ast.BuiltinNode)
	if !ok || call.Name != "reduce" || len(call.Arguments) != 3 {
		return false
	}
	seed, ok := call.Arguments[2].(*ast.StringNode)
	if !ok || seed.Value != "" {
		return false
	}
	return lintHasAccumulatorAddition(call.Arguments[1])
}

func lintHasAccumulatorAddition(root ast.Node) bool {
	return ast.Find(root, func(node ast.Node) bool {
		binary, ok := node.(*ast.BinaryNode)
		if !ok || binary.Operator != "+" {
			return false
		}
		return lintExpressionHasAccumulator(binary.Left) || lintExpressionHasAccumulator(binary.Right)
	}) != nil
}

func lintExpressionHasAccumulator(root ast.Node) bool {
	return ast.Find(root, func(node ast.Node) bool {
		pointer, ok := node.(*ast.PointerNode)
		return ok && pointer.Name == "acc"
	}) != nil
}

func lintBareCallOpen(source string, start, end int) int {
	previous := start - 1
	for previous >= 0 && isLintWhitespace(source[previous]) {
		previous--
	}
	if previous >= 0 && (source[previous] == '.' || lintIdentifierByte(source[previous])) {
		return -1
	}
	for end < len(source) && isLintWhitespace(source[end]) {
		end++
	}
	if end >= len(source) || source[end] != '(' {
		return -1
	}
	return end
}

func lintCallClose(source string, open int) (int, bool) {
	closers := []byte{')'}
	for offset := open + 1; offset < len(source); offset++ {
		switch source[offset] {
		case '"', '\'', '`':
			offset = lintSkipQuotedSource(source, offset) - 1
		case '/':
			if offset+1 < len(source) && source[offset+1] == '/' {
				offset = lintSkipLineComment(source, offset) - 1
			} else if offset+1 < len(source) && source[offset+1] == '*' {
				offset = lintSkipBlockComment(source, offset) - 1
			}
		case '#':
			if lexical.IsHashLineComment(source, offset) {
				offset = lintSkipLineComment(source, offset) - 1
			}
		case '(':
			closers = append(closers, ')')
		case '[':
			closers = append(closers, ']')
		case '{':
			closers = append(closers, '}')
		case ')', ']', '}':
			if source[offset] != closers[len(closers)-1] {
				continue
			}
			closers = closers[:len(closers)-1]
			if len(closers) == 0 {
				return offset, true
			}
		}
	}
	return 0, false
}

func lintSkipQuotedSource(source string, start int) int {
	quote := source[start]
	for offset := start + 1; offset < len(source); offset++ {
		if source[offset] == '\\' && quote != '`' {
			offset++
			continue
		}
		if source[offset] == quote {
			return offset + 1
		}
	}
	return len(source)
}

func lintSkipBlockComment(source string, start int) int {
	if end := strings.Index(source[start+2:], "*/"); end >= 0 {
		return start + 2 + end + 2
	}
	return len(source)
}

func lintSkipLineComment(source string, start int) int {
	if end := strings.IndexByte(source[start:], '\n'); end >= 0 {
		return start + end + 1
	}
	return len(source)
}

func lintPositionAtOffset(path, source string, offset int) compiler.Position {
	offset = min(max(offset, 0), len(source))
	prefix := source[:offset]
	lineStart := strings.LastIndexByte(prefix, '\n')
	return compiler.Position{
		File: path,
		Line: strings.Count(prefix, "\n") + 1,
		Col:  offset - lineStart,
	}
}

func isLintWhitespace(value byte) bool {
	return value == ' ' || value == '\t' || value == '\r' || value == '\n'
}

func lintIdentifierStart(value byte) bool {
	return value == '_' || value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z'
}

func lintIdentifierByte(value byte) bool {
	return lintIdentifierStart(value) || value >= '0' && value <= '9' || value >= 0x80
}
