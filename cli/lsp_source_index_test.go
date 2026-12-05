package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
)

func TestLSPSourceIndexUsesDirectiveParserSpans(t *testing.T) {
	source := "@schema Base { ID string }\n" +
		"@schema Request {\n  Base\n}\n" +
		"@pipeline submit\n  :request-schema=!Request\n  runtime.noop\n@end\n"
	index := lspSourceIndexFromText(source)

	declarations := make(map[string]compiler.SourceDeclaration)
	for _, declaration := range index.Declarations {
		declarations[declaration.Kind+":"+declaration.Name] = declaration
	}
	for key, expected := range map[string]string{
		"schema:Base":              "Base",
		"schema:Request":           "Request",
		"pipeline:pipeline.submit": "submit",
	} {
		declaration, exists := declarations[key]
		if !exists {
			t.Fatalf("missing indexed declaration %q: %#v", key, index.Declarations)
		}
		if got := source[declaration.NameSpan.Start:declaration.NameSpan.End]; got != expected {
			t.Errorf("%s name span selects %q, want %q", key, got, expected)
		}
		if declaration.KeywordSpan.End <= declaration.KeywordSpan.Start || declaration.Span.End <= declaration.Span.Start {
			t.Errorf("%s has incomplete source spans: %#v", key, declaration)
		}
	}

	foundEmbed, foundModifier := false, false
	for _, reference := range index.References {
		switch reference.Kind {
		case "schema-embed":
			foundEmbed = true
			if got := source[reference.NameSpan.Start:reference.NameSpan.End]; got != "Base" {
				t.Errorf("embed reference span selects %q, want Base", got)
			}
		case "schema":
			if reference.Modifier != "request-schema" {
				continue
			}
			foundModifier = true
			if got := source[reference.NameSpan.Start:reference.NameSpan.End]; got != "Request" {
				t.Errorf("strict schema reference span selects %q, want Request", got)
			}
		}
	}
	if !foundEmbed || !foundModifier {
		t.Fatalf("SourceIndex references missing embed or modifier spans: %#v", index.References)
	}

	foundSchemaBlock, foundPipelineBlock := false, false
	for _, block := range index.Blocks {
		if block.Span.End <= block.Span.Start || block.BodySpan.End < block.BodySpan.Start {
			t.Errorf("invalid indexed block spans: %#v", block)
		}
		if block.Kind == "schema" && source[block.Span.Start:block.Span.End][0] == '@' {
			foundSchemaBlock = true
		}
		if block.Kind == "pipeline" {
			foundPipelineBlock = true
		}
	}
	if !foundSchemaBlock || !foundPipelineBlock {
		t.Fatalf("SourceIndex blocks missing schema or pipeline: %#v", index.Blocks)
	}
}

func TestLSPSourceIndexPreservesBlockRangesAfterCompileVersionExpansion(t *testing.T) {
	source := `{"version":"${nflow.compile.version}"}` + "\n" + "@schema Shifted {\n  Name string\n}\n" + "@pipeline shifted\n  runtime.noop\n@end\n"
	index := lspSourceIndexFromText(source)
	var schemaBlock, pipelineBlock *compiler.SourceBlock
	for i := range index.Blocks {
		switch index.Blocks[i].Kind {
		case lspSourceKindSchema:
			schemaBlock = &index.Blocks[i]
		case lspSourceKindPipeline:
			pipelineBlock = &index.Blocks[i]
		}
	}
	if schemaBlock == nil || pipelineBlock == nil {
		t.Fatalf("schema or pipeline block missing from source index: %#v", index.Blocks)
	}
	start := strings.Index(source, "@schema Shifted")
	closingBrace := strings.Index(source[start:], "}\n") + start
	wantSpan := compiler.SourceSpan{Start: start, End: closingBrace + 1}
	if schemaBlock.Span != wantSpan || source[schemaBlock.Span.Start:schemaBlock.Span.End] != "@schema Shifted {\n  Name string\n}" {
		t.Fatalf("schema block span = %#v, want %#v over original source", schemaBlock.Span, wantSpan)
	}
	open := strings.Index(source[start:], "{") + start
	wantBody := compiler.SourceSpan{Start: open + 1, End: closingBrace}
	if schemaBlock.BodySpan != wantBody || source[schemaBlock.BodySpan.Start:schemaBlock.BodySpan.End] != "\n  Name string\n" {
		t.Fatalf("schema body span = %#v, want original schema body", schemaBlock.BodySpan)
	}
	pipelineStart := strings.Index(source, "@pipeline shifted")
	pipelineEnd := strings.Index(source[pipelineStart:], "@end") + pipelineStart + len("@end")
	wantPipelineSpan := compiler.SourceSpan{Start: pipelineStart, End: pipelineEnd}
	if pipelineBlock.Span != wantPipelineSpan || source[pipelineBlock.Span.Start:pipelineBlock.Span.End] != "@pipeline shifted\n  runtime.noop\n@end" {
		t.Fatalf("pipeline block span = %#v, want %#v over original source", pipelineBlock.Span, wantPipelineSpan)
	}
	pipelineBodyStart := strings.Index(source[pipelineStart:], "\n") + pipelineStart + 1
	pipelineBodyEnd := strings.Index(source[pipelineStart:], "@end") + pipelineStart
	wantPipelineBody := compiler.SourceSpan{Start: pipelineBodyStart, End: pipelineBodyEnd}
	if pipelineBlock.BodySpan != wantPipelineBody || source[pipelineBlock.BodySpan.Start:pipelineBlock.BodySpan.End] != "  runtime.noop\n" {
		t.Fatalf("pipeline body span = %#v, want original pipeline body", pipelineBlock.BodySpan)
	}

	ranges := lspFoldingRangesFromIndex(source, index)
	if len(ranges) != 2 || ranges[0]["startLine"] != 1 || ranges[0]["endLine"] != 3 ||
		ranges[1]["startLine"] != 4 || ranges[1]["endLine"] != 6 {
		t.Fatalf("folding ranges = %#v, want schema lines 1-3 and pipeline lines 4-6", ranges)
	}
	symbols := lspDocumentSymbolsFromIndex(source, index)
	if len(symbols) != 2 {
		t.Fatalf("document symbols = %#v, want the Shifted schema and shifted pipeline", symbols)
	}
	wantRanges := map[string]lspRange{
		"Shifted": lspRangeForByteOffsets(source, wantSpan.Start, wantSpan.End),
		"shifted": lspRangeForByteOffsets(source, wantPipelineSpan.Start, wantPipelineSpan.End),
	}
	for _, symbol := range symbols {
		name, _ := symbol["name"].(string)
		gotRange, ok := symbol[lspRangeKey].(lspRange)
		if !ok || gotRange != wantRanges[name] {
			t.Fatalf("document symbol %q range = %#v, want original range %#v", name, symbol[lspRangeKey], wantRanges[name])
		}
		delete(wantRanges, name)
	}
	if len(wantRanges) != 0 {
		t.Fatalf("document symbols missing expected names: %#v", wantRanges)
	}
}

func TestLSPSourceIndexPreservesNamespaceImportSpans(t *testing.T) {
	dir := t.TempDir()
	rootPath := filepath.Join(dir, "main.nflow")
	childPath := filepath.Join(dir, "shared.nflow")
	if err := os.WriteFile(childPath, []byte("@schema Input { ID string }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := "@include \"shared.nflow\" AS shared\n"
	index, _, err := compiler.IndexSourceWithMetadata(context.Background(), lspIndexDirectives(), source, rootPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(index.Imports) != 1 {
		t.Fatalf("indexed imports = %#v, want one namespace-aware import", index.Imports)
	}
	imported := index.Imports[0]
	if got := source[imported.TargetSpan.Start:imported.TargetSpan.End]; got != "shared.nflow" {
		t.Errorf("import target span selects %q, want shared.nflow", got)
	}
	if got := source[imported.NamespaceSpan.Start:imported.NamespaceSpan.End]; got != "shared" {
		t.Errorf("import namespace span selects %q, want shared", got)
	}
	if !strings.Contains(source[imported.Span.Start:imported.Span.End], "@include") {
		t.Errorf("import span does not cover directive: %#v", imported.Span)
	}
	if imported.Source == nil || imported.Source.SourceText() != "@schema Input { ID string }\n" {
		t.Errorf("imported source was not preserved: %#v", imported.Source)
	}
}
