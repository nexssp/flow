// Package io ships process-stdio primitives: io.stdin reads newline-delimited
// items from standard input; io.stdout and io.stderr write each item as a line
// and pass it through. The io.write_text action writes raw rendered text to
// stdout; io.write_file writes raw text atomically to a file. Neither sink
// owns the stream — the CLI still writes the final payload to stdout.
package io

import (
	"embed"
	"maps"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

const ID = "io"

//go:embed nflows
var fixturesFS embed.FS

func Bundle(_ map[string]string) compiler.Bundle {
	runtimeBundle := RuntimeBundle(nil)
	return compiler.Bundle{
		ID:         runtimeBundle.ID,
		Libraries:  runtimeBundle.Libraries,
		ArgSchemas: runtimeBundle.ArgSchemas,
		Fixtures:   fixturesFS,
	}
}

// RuntimeBundle exposes the complete IO action/source/operator library without
// Flow fixtures or compile-time registration metadata.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	library := Library()
	argSchemas := compiler.DeriveArgSchemas(ReadFileAction)
	argSchemas["io.write_file"] = []compiler.ArgFieldSpec{
		{Name: "path", Kind: compiler.ArgString},
		{Name: "text", Kind: compiler.ArgString},
	}
	maps.Copy(argSchemas, compiler.DeriveStreamArgSchemas(InSource()))
	return compiler.RuntimeBundle{
		ID:         ID,
		Libraries:  []action.Library{library},
		ArgSchemas: argSchemas,
	}
}

func Library() action.Library {
	return action.Library{
		Name: ID,
		Actions: []action.AnyAction{
			WriteTextAction,
			WriteFileAction,
			ReadFileAction,
		},
		Sources: []action.AnyStreamAction{
			InSource(),
		},
		Operators: []action.NamedOperator{
			StdoutOperator(),
			StderrOperator(),
		},
	}
}
