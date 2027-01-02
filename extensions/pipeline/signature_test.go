package pipeline

import (
	"strings"
	"testing"

	compiler "github.com/nexssp/flow/compiler"
	includeext "github.com/nexssp/flow/extensions/include"
)

type pipelineSignatureTestLoader string

func (loader pipelineSignatureTestLoader) Load(_, target string) (data []byte, resolvedPath string, err error) {
	return []byte(loader), target, nil
}

func TestParsePipelineDeclarationHeaderSignatures(t *testing.T) {
	tests := []struct {
		name          string
		header        string
		wantSignature bool
		wantInputName string
		wantInput     string
		wantOutput    string
		wantModifiers []string
	}{
		{
			name:          "typed input and output with a legacy modifier",
			header:        `@pipeline create_order(order_req: !CreateRequest): !CreateResponse :timeout=5s {`,
			wantSignature: true,
			wantInputName: "order_req",
			wantInput:     "!CreateRequest",
			wantOutput:    "!CreateResponse",
			wantModifiers: []string{"timeout=5s"},
		},
		{
			name:          "input only",
			header:        `@pipeline lookup(req: LookupRequest) {`,
			wantSignature: true,
			wantInputName: "req",
			wantInput:     "LookupRequest",
		},
		{
			name:          "output only",
			header:        `@pipeline response(): !Response {`,
			wantSignature: true,
			wantOutput:    "!Response",
		},
		{
			name:          "empty signature",
			header:        `@pipeline empty() {`,
			wantSignature: true,
		},
		{
			name:          "existing untyped form",
			header:        `@pipeline legacy :retry=2 {`,
			wantModifiers: []string{"retry=2"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lines := []string{tc.header, "  noop", "}"}
			header, signature, hasSignature, err := parsePipelineDeclarationHeader(compiler.DirectiveReq{
				Lines: lines, File: "signature.nflow",
			})
			if err != nil {
				t.Fatalf("parsePipelineDeclarationHeader() error = %v", err)
			}
			if hasSignature != tc.wantSignature {
				t.Fatalf("hasSignature = %t, want %t", hasSignature, tc.wantSignature)
			}
			if header.Name == "" {
				t.Fatal("parsed pipeline name is empty")
			}
			if len(header.Modifiers) != len(tc.wantModifiers) {
				t.Fatalf("modifiers = %#v, want %#v", header.Modifiers, tc.wantModifiers)
			}
			for i := range tc.wantModifiers {
				if header.Modifiers[i] != tc.wantModifiers[i] {
					t.Fatalf("modifiers = %#v, want %#v", header.Modifiers, tc.wantModifiers)
				}
			}
			if signature.inputName != tc.wantInputName {
				t.Fatalf("input name = %q, want %q", signature.inputName, tc.wantInputName)
			}
			if got := selectionValue(signature.input); got != tc.wantInput {
				t.Fatalf("input selection = %q, want %q", got, tc.wantInput)
			}
			if got := selectionValue(signature.output); got != tc.wantOutput {
				t.Fatalf("output selection = %q, want %q", got, tc.wantOutput)
			}
			if hasSignature && header.HeaderSpan.End != len(tc.header) {
				t.Fatalf("header span end = %d, want original header length %d", header.HeaderSpan.End, len(tc.header))
			}
		})
	}
}

func TestPreparedSourceExposesPipelineSignatures(t *testing.T) {
	const source = `@pipeline zeta(req: ![]Request): []Response {
  noop
}
@pipeline empty() {
  noop
}
@pipeline legacy {
  noop
}
`
	prepared, err := compiler.PrepareSource(
		t.Context(), compiler.NewDirectiveTable(Directive, EndDirective), source, "signatures.nflow",
	)
	if err != nil {
		t.Fatalf("PrepareSource() error = %v", err)
	}

	signatures := prepared.PipelineSignatures()
	if len(signatures) != 2 {
		t.Fatalf("pipeline signatures = %#v, want typed declarations only", signatures)
	}
	want := []compiler.PipelineSignature{
		{
			Name:      "pipeline.zeta",
			InputName: "req",
			Input:     compiler.PipelineSchemaSelection{Name: "Request", Array: true, Strict: true},
			Output:    compiler.PipelineSchemaSelection{Name: "Response", Array: true},
		},
		{Name: "pipeline.empty"},
	}
	for i := range want {
		if got := signatures[i]; got != want[i] {
			t.Fatalf("pipeline signature[%d] = %#v, want %#v", i, got, want[i])
		}
	}
	fromMeta := compiler.PipelineSignaturesFromMap(prepared.Metadata())
	if len(fromMeta) != len(want) {
		t.Fatalf("PipelineSignaturesFromMap() = %#v, want %#v", fromMeta, want)
	}
	for i := range want {
		if got := fromMeta[i]; got != want[i] {
			t.Fatalf("metadata pipeline signature[%d] = %#v, want %#v", i, got, want[i])
		}
	}

	signatures[0].Input.Name = "changed"
	if got := prepared.PipelineSignatures()[0].Input.Name; got != "Request" {
		t.Fatalf("mutating returned signatures changed prepared signature name to %q, want Request", got)
	}
}

func TestNilPreparedSourcePipelineSignatures(t *testing.T) {
	var prepared *compiler.PreparedSource
	if got := prepared.PipelineSignatures(); got != nil {
		t.Fatalf("nil PreparedSource.PipelineSignatures() = %#v, want nil", got)
	}
}

func TestIncludedPreparedSourceExposesPipelineSignatures(t *testing.T) {
	const child = `@pipeline child(req: Request): !Response {
  noop
}
`
	directives := compiler.NewDirectiveTable(includeext.Directive, Directive, EndDirective)
	ctx := compiler.WithSourceLoader(t.Context(), pipelineSignatureTestLoader(child))
	prepared, err := compiler.PrepareSource(ctx, directives, `@include "child.nflow" AS child`, "root.nflow")
	if err != nil {
		t.Fatalf("PrepareSource() error = %v", err)
	}

	imports := prepared.SourceIndex().Imports
	if len(imports) != 1 || imports[0].Source == nil {
		t.Fatalf("source imports = %#v, want one prepared child", imports)
	}
	signatures := imports[0].Source.PipelineSignatures()
	want := []compiler.PipelineSignature{{
		Name: "pipeline.child", InputName: "req",
		Input:  compiler.PipelineSchemaSelection{Name: "Request"},
		Output: compiler.PipelineSchemaSelection{Name: "Response", Strict: true},
	}}
	if len(signatures) != len(want) || signatures[0] != want[0] {
		t.Fatalf("included pipeline signatures = %#v, want %#v", signatures, want)
	}
}

func TestParsePipelineDeclarationHeaderRejectsInvalidSignatures(t *testing.T) {
	for _, tc := range []struct {
		header string
		want   string
	}{
		{header: `@pipeline lookup(input: Request) {`, want: "reserved"},
		{header: `@pipeline lookup(bad-name: Request) {`, want: "invalid input parameter name"},
		{header: `@pipeline lookup(req: Request, req: Other) {`, want: "one named parameter"},
		{header: `@pipeline lookup(req: bad-name) {`, want: "invalid input type"},
		{header: `@pipeline response(): ! {`, want: "invalid output type"},
		{header: `@pipeline lookup(req: Request {`, want: "unterminated pipeline signature"},
	} {
		t.Run(tc.header, func(t *testing.T) {
			_, _, _, err := parsePipelineDeclarationHeader(compiler.DirectiveReq{
				Lines: []string{tc.header, "}"}, File: "invalid-signature.nflow",
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("parse error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func selectionValue(selection *schemaSelection) string {
	if selection == nil {
		return ""
	}
	return selection.value()
}
