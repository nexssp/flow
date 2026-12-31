// Package fs ships the native file-system actions fs.download and fs.read_lines,
// the fs.walk stream source, and fs.filter, fs.read, fs.sort, fs.write, and the
// terminal sinks out.stdout and out.file as stream operators.
//
// The pipeline carries fs.FileMeta between stages; fs.read replaces it
// with fs.FileContent (metadata + bytes) so downstream stages can
// inspect and transform file bodies.
//
// Typical use:
//
//	fs.walk:ext="go" -> fs.filter:tests=true -> fs.read -> fs.sort:by="size" -> collect
package fs

import (
	"embed"
	"maps"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

const ID = "fs"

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

// RuntimeBundle exposes the complete filesystem capability library without
// Flow fixtures or compile-time registration metadata.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	argSchemas := compiler.DeriveArgSchemas(Download, ReadLinesAction, RedactSecretsAction)
	maps.Copy(argSchemas, compiler.DeriveStreamArgSchemas(WalkSource()))
	return compiler.RuntimeBundle{
		ID:         ID,
		Libraries:  []action.Library{Library()},
		ArgSchemas: argSchemas,
	}
}

func Library() action.Library {
	return action.Library{
		Name: ID,
		Actions: []action.AnyAction{
			Download,
			ReadLinesAction,
			RedactSecretsAction,
		},
		Sources: []action.AnyStreamAction{
			WalkSource(),
		},
		Operators: []action.NamedOperator{
			FilterOperator(),
			ReadOperator(),
			WriteOperator(),
			SortOperator(),
			StdoutOperator(),
			OutFileOperator(),
			RedactSecretsOperator(),
			BudgetOperator(),
			ExcludeRegexOperator(),
		},
	}
}
