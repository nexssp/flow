// Package macros extends the compiler with a @macro engine.
//
// A @macro directive stores a declaration; OnPreprocess turns each
// declaration into a PrimaryExtension dispatching on TokAtPrompt; and
// every expansion re-enters the parser with the caller's arguments
// substituted into the body.
//
// Typical use:
//
//	@macro greet(name) { $name }
//	@greet("World")   // expands to: "World"
//
// Without this bundle, @name is "unexpected token @name".
package macros

import (
	"embed"
	"maps"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

const ID = "macros"

// DeclarationKey is the meta slot where @macro declarations land before
// OnPreprocess converts them to a PrimaryExtension.
const DeclarationKey = "macros"

//go:embed nflows
var fixturesFS embed.FS

// Declaration is the parsed form of `@macro name(params) { body }`.
//
// DefLine and BodyLine are 1-based file lines. DefLine is the line of
// the @macro directive itself. BodyLine is the line where body content
// begins — the same line for an inline body like `@macro x { ... }`,
// or the line after the opening brace for a multi-line body. They are
// used to remap parse errors from inside the expanded body back to
// the correct file position so diagnostics are clickable.
type Declaration struct {
	Name       string
	Params     []string
	ParamKinds []string // aligned with Params; empty kinds preserve legacy raw substitution
	Body       string
	DefFile    string
	DefLine    int
	BodyLine   int
}

func init() {
	compiler.Register(ID, Bundle)
}

func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{
		ID:         ID,
		Libraries:  []action.Library{{Name: ID}},
		Directives: []compiler.Directive{Directive},
		OnPreprocess: func(meta map[string]any) compiler.PreprocessContributions {
			// Always install the macro primary, even when this source declares
			// no macros. This is what makes `@unknown_name` produce
			// "unknown macro @unknown_name" instead of the parser's generic
			// "unexpected token".
			//
			// Sub-pipelines inherit the parent's macro primary through
			// CompileReq.InheritedPrimaries and also contribute their own here.
			// Ordinary source imports remain separate modules; only their macro
			// declarations are made callable through the existing include alias.
			declarations, _ := meta[DeclarationKey].([]Declaration)
			byName := make(map[string]Declaration, len(declarations))
			for _, declaration := range declarations {
				byName[declaration.Name] = declaration
			}
			for _, imported := range compiler.SourceImports(meta) {
				if imported.Source == nil {
					continue
				}
				// Imported keys are alias-qualified; local macro names are validated as unqualified identifiers.
				maps.Copy(byName, importedMacroDeclarations(imported.Source.MetadataReadOnly(), imported.Namespace))
			}
			return compiler.PreprocessContributions{
				Primaries:                 []compiler.PrimaryExtension{&macroPrimary{byName: byName}},
				PrecompiledBareActionSafe: len(byName) == 0,
			}
		},
		Fixtures: fixturesFS,
	}
}
