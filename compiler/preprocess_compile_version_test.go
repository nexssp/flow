package compiler

import (
	"context"
	"strings"
	"testing"
)

func TestPreprocessCompileVersionConstantWithoutDirectives(t *testing.T) {
	t.Parallel()

	source := `{"version":"${nflow.compile.version}"}`
	var event PreprocessEvent
	ctx := WithPreprocessObserver(t.Context(), func(value PreprocessEvent) { event = value })

	clean, meta, err := Preprocess(ctx, nil, source, "version.nflow")
	if err != nil {
		t.Fatal(err)
	}
	want := `{"version":"` + Version + `"}`
	if clean != want {
		t.Fatalf("clean source = %q, want %q", clean, want)
	}
	if event.Original != source || event.Source != want || event.Clean != want {
		t.Fatalf("preprocess event = %#v, want original input and expanded source %q", event, want)
	}
	if _, exists := meta["constants"]; exists {
		t.Fatalf("compiler version appeared as source-declared constants metadata: %#v", meta["constants"])
	}
}

func TestPreprocessCompileVersionPreservesOriginalSourceOffsets(t *testing.T) {
	t.Parallel()

	source := `{"version":"${nflow.compile.version}"}` + "\n@mark"
	directives := NewDirectiveTable(Directive{
		Name: "mark",
		Handler: func(_ context.Context, req DirectiveReq) (DirectiveRes, error) {
			req.RecordBlock(SourceBlock{Kind: "mark", Span: req.LineSpan(req.I)})
			return DirectiveRes{Next: req.I + 1}, nil
		},
	})

	_, meta, err := Preprocess(t.Context(), directives, source, "version.nflow")
	if err != nil {
		t.Fatal(err)
	}
	blocks := BuildSourceIndex(source, meta).Blocks
	if len(blocks) != 1 {
		t.Fatalf("source blocks = %#v, want one recorded block", blocks)
	}
	wantStart := strings.Index(source, "@mark")
	if blocks[0].Span != (SourceSpan{Start: wantStart, End: wantStart + len("@mark")}) {
		t.Fatalf("block span = %#v, want original-source span [%d,%d)", blocks[0].Span, wantStart, wantStart+len("@mark"))
	}
	if got := source[blocks[0].Span.Start:blocks[0].Span.End]; got != "@mark" {
		t.Fatalf("source text at recorded span = %q, want @mark", got)
	}
}

func TestPreprocessCompileVersionPreservesBlockSpans(t *testing.T) {
	t.Parallel()

	source := `{"version":"${nflow.compile.version}"}` + "\n" + "@schema Sample {\n  Name string\n\n}\n"
	var entries []BlockEntry
	directives := NewDirectiveTable(Directive{
		Name: "schema",
		Handler: func(_ context.Context, req DirectiveReq) (DirectiveRes, error) {
			block, err := req.ReadBlockWithSpans(req.I)
			if err != nil {
				return DirectiveRes{Next: block.Next}, err
			}
			entries = append(entries, block.Entries...)
			req.RecordBlock(SourceBlock{Kind: "schema", Span: block.Span, BodySpan: block.BodySpan})
			return DirectiveRes{Next: block.Next}, nil
		},
	})
	_, meta, err := Preprocess(t.Context(), directives, source, "block-spans.nflow")
	if err != nil {
		t.Fatal(err)
	}

	start := strings.Index(source, "@schema Sample")
	closingBrace := strings.Index(source[start:], "}\n") + start
	openBrace := strings.Index(source[start:], "{") + start
	wantBlock := SourceSpan{Start: openBrace, End: closingBrace + 1}
	blocks := BuildSourceIndex(source, meta).Blocks
	if len(blocks) != 1 || blocks[0].Span != wantBlock {
		t.Fatalf("block spans = %#v, want [%d,%d)", blocks, wantBlock.Start, wantBlock.End)
	}
	if got := source[blocks[0].Span.Start:blocks[0].Span.End]; got != "{\n  Name string\n\n}" {
		t.Fatalf("source at block span = %q, want original brace-delimited block", got)
	}
	if got := source[blocks[0].BodySpan.Start:blocks[0].BodySpan.End]; got != "\n  Name string\n\n" {
		t.Fatalf("source at body span = %q, want original schema body", got)
	}
	if len(entries) != 1 {
		t.Fatalf("block entries = %#v, want one", entries)
	}
	entryStart := strings.Index(source, "Name string")
	wantEntry := SourceSpan{Start: entryStart, End: entryStart + len("Name string")}
	if entries[0].Span != wantEntry || source[entries[0].Span.Start:entries[0].Span.End] != "Name string" {
		t.Fatalf("entry span = %#v, want %#v selecting original field text", entries[0].Span, wantEntry)
	}
}

func TestCompileVersionOffsetMappingUsesUnknownFallbackWhenUnset(t *testing.T) {
	t.Parallel()

	source := `${nflow.compile.version}/suffix`
	got := sourceColumnOffsets(source, "")
	want := sourceColumnOffsets(source, VersionUnknown)
	if len(got) != len(want) {
		t.Fatalf("empty-version offsets length = %d, want fallback length %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("empty-version offset %d = %d, want fallback %d", i, got[i], want[i])
		}
	}
	lines := []string{source}
	applyCompileVersionConstant(source, lines, "")
	if wantLine := strings.ReplaceAll(source, compileVersionPlaceholder, VersionUnknown); lines[0] != wantLine {
		t.Fatalf("empty-version expansion = %q, want %q", lines[0], wantLine)
	}
}
