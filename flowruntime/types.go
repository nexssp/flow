// Package flowruntime contains lightweight runtime metadata types shared by
// generated programs and the compiler without depending on the expression
// parser, checker, or VM.
package flowruntime

import (
	"fmt"
)

// Position identifies a source location.
type Position struct {
	File string
	Line int
	Col  int
}

func (p Position) String() string {
	file := p.File
	if file == "" {
		file = "<input>"
	}
	switch {
	case p.Line <= 0:
		return file
	case p.Col <= 0:
		return fmt.Sprintf("%s:%d", file, p.Line)
	default:
		return fmt.Sprintf("%s:%d:%d", file, p.Line, p.Col)
	}
}

// Positioned is implemented by errors that carry a source position.
// Walk the chain with errors.As to find the first one.
type Positioned interface {
	Position() Position
}

// SourceLine identifies a rendered source line through its embedding ancestry.
type SourceLine struct {
	Origins []Position
}

// SymbolNamespace groups compile-time symbolic values referenced as
// <namespace>.<name>.
type SymbolNamespace struct {
	Name    string
	Symbols map[string]any
}

// TypedSymbolValue carries an explicitly annotated symbol value.
type TypedSymbolValue struct {
	Type  string
	Value any
}

const sourceLinesKey = "compiler.source.lines"

// SourceLinesFromMeta returns immutable-during-use source provenance.
func SourceLinesFromMeta(meta map[string]any) []SourceLine {
	lines, _ := meta[sourceLinesKey].([]SourceLine)
	return lines
}

// SetSourceLines stores a defensive copy of source provenance in metadata.
func SetSourceLines(meta map[string]any, lines []SourceLine) {
	if meta == nil {
		return
	}
	copyOfLines := make([]SourceLine, len(lines))
	for i := range lines {
		copyOfLines[i].Origins = append([]Position(nil), lines[i].Origins...)
	}
	meta[sourceLinesKey] = copyOfLines
}
