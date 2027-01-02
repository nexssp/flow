package formatter

import (
	"os"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	requireext "github.com/nexssp/flow/extensions/require"
	"github.com/nexssp/flow/native"
)

func testFormatter() *Formatter { return New(native.Bundles()) }

func TestFormatIsIdempotentAndNormalizesModifiers(t *testing.T) {
	input := "action:timeout=1s:retry=2\n"
	want := "action :timeout=1s :retry=2\n"
	got, err := testFormatter().Format(t.Context(), input, "fixture.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Format() = %q, want %q", got, want)
	}
	second, err := testFormatter().Format(t.Context(), got, "fixture.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if second != got {
		t.Fatalf("format is not idempotent: %q != %q", second, got)
	}
}

// TestFormatAsMergeModifierRoundTrip pins F1a: :as=name formats like any
// other string modifier (space before, no space around =) and the
// formatted output is a fixed point. The postfix `as` binding form is
// untouched and never combined with :as= by the formatter.
func TestFormatAsMergeModifierRoundTrip(t *testing.T) {
	input := "@pipeline p {\n  { id: 1 }\n  -> noop:as=decision\n}\npipeline.p\n"
	want := "@pipeline p {\n  { id: 1 }\n  -> noop :as=decision\n}\npipeline.p\n"
	got, err := testFormatter().Format(t.Context(), input, "fixture.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Format() = %q, want %q", got, want)
	}
	second, err := testFormatter().Format(t.Context(), got, "fixture.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if second != got {
		t.Fatalf("format is not idempotent: %q != %q", second, got)
	}
}

func TestFormatNormalizesLineEndingsToLF(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		want  string
	}{
		{name: "CRLF", input: "action:timeout=1s\r\n", want: "action :timeout=1s\n"},
		{name: "lone CR", input: "action:timeout=1s\r", want: "action :timeout=1s\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := testFormatter().Format(t.Context(), tc.input, "line-endings.nflow")
			if err != nil {
				t.Fatalf("Format() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("Format() = %q, want %q", got, tc.want)
			}
			second, err := testFormatter().Format(t.Context(), got, "line-endings.nflow")
			if err != nil || second != got {
				t.Fatalf("format is not idempotent: second=%q err=%v", second, err)
			}
		})
	}
}

func TestFormatSplitsPipelineArrowsDeterministically(t *testing.T) {
	input := "source->action:timeout=2s->finish\n"
	want := "source\n  -> action :timeout=2s\n  -> finish\n"
	got, err := testFormatter().Format(t.Context(), input, "pipeline.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Format() = %q, want %q", got, want)
	}
	second, err := testFormatter().Format(t.Context(), got, "pipeline.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if second != got {
		t.Fatalf("format is not idempotent: %q != %q", second, got)
	}
}

func TestFormatKeepsPipelineContinuationAcrossBlankComments(t *testing.T) {
	input := "source\n\n# explanation\n-> finish\n"
	got, err := testFormatter().Format(t.Context(), input, "pipeline-comment.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "# explanation") {
		t.Fatalf("Format() dropped the comment: %q", got)
	}
	second, err := testFormatter().Format(t.Context(), got, "pipeline-comment.nflow")
	if err != nil || second != got {
		t.Fatalf("format is not idempotent: second=%q err=%v", second, err)
	}
}

func TestFormatKeepsDataUseAsPipelineHead(t *testing.T) {
	input := "@require data\n@data orders :from=\"orders.jsonl\"\n@datause orders\n-> data.split:partition=\"train\"\n"
	got, err := testFormatter().Format(t.Context(), input, "datause.nflow")
	if err != nil {
		t.Fatal(err)
	}
	second, err := testFormatter().Format(t.Context(), got, "datause.nflow")
	if err != nil || second != got {
		t.Fatalf("format is not idempotent: second=%q err=%v", second, err)
	}
}

func TestFormatContinuationEdgesDoNotAddTrailingWhitespace(t *testing.T) {
	for _, tt := range []struct {
		name string
		line string
		want string
	}{
		{name: "arrow", line: "  condition ->", want: "  condition\n    ->"},
		{name: "ternary colon", line: "  (condition ? yes :", want: "  (condition ? yes :"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := strings.Join(formatExpressionLines(tt.line), "\n")
			if got != tt.want {
				t.Fatalf("formatExpressionLines() = %q, want %q", got, tt.want)
			}
			for line := range strings.SplitSeq(got, "\n") {
				if strings.TrimRight(line, " \t") != line {
					t.Fatalf("formatted continuation has trailing whitespace: %q", line)
				}
			}
		})
	}
}

func TestFormatDeclarationHeadersKeepsModifierOrderAndComments(t *testing.T) {
	input := "@profile reliable:timeout=2s:retry=4\n@pipeline fetch:profile=reliable {\n  # header note\n  :tag=api:retry=2\n  http.request ( url: \"https://api.example/x:y\" )\n}\n"
	want := "@profile reliable\n  :timeout=2s\n  :retry=4\n@pipeline fetch {\n  :profile=reliable\n  # header note\n  :tag=api\n  :retry=2\n  http.request ( url: \"https://api.example/x:y\" )\n}\n"
	got, err := testFormatter().Format(t.Context(), input, "headers.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Format() =\n%s\nwant\n%s", got, want)
	}
}

func TestFormatPipelineSignatureHeaders(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "typed input and output with modifier",
			input: "@pipeline create_order(req: !CreateRequest): !CreateResponse :timeout=5s {\n  noop\n}\n",
			want:  "@pipeline create_order(req: !CreateRequest): !CreateResponse {\n  :timeout=5s\n  noop\n}\n",
		},
		{
			name:  "output only",
			input: "@pipeline status(): StatusResponse {\n  noop\n}\n",
			want:  "@pipeline status(): StatusResponse {\n  noop\n}\n",
		},
		{
			name:  "input only",
			input: "@pipeline lookup(req: LookupRequest) {\n  noop\n}\n",
			want:  "@pipeline lookup(req: LookupRequest) {\n  noop\n}\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := testFormatter().Format(t.Context(), tc.input, "signature.nflow")
			if err != nil {
				t.Fatalf("Format() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("Format() =\n%s\nwant\n%s", got, tc.want)
			}
			second, err := testFormatter().Format(t.Context(), got, "signature.nflow")
			if err != nil {
				t.Fatalf("Format() rejected its own output: %v", err)
			}
			if second != got {
				t.Fatalf("format is not idempotent:\n%s\n!=\n%s", second, got)
			}
		})
	}
}

func TestFormatPreservesStringsCommentsAndExpressionText(t *testing.T) {
	input := "// comment: keep\nservice.call:desc=\"Maks: ingest, Julia: verify\" ( text: \"x:y -> z\" ) # tail\n"
	want := "// comment: keep\nservice.call :desc=\"Maks: ingest, Julia: verify\" ( text: \"x:y -> z\" ) # tail\n"
	got, err := testFormatter().Format(t.Context(), input, "strings.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Format() = %q, want %q", got, want)
	}
}

func TestFormatPreservesNumericSeparators(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"1_123_123\n", "-1_234.5_6\n"} {
		got, err := testFormatter().Format(t.Context(), input, "numbers.nflow")
		if err != nil {
			t.Fatalf("Format() error = %v", err)
		}
		if got != input {
			t.Fatalf("Format() = %q, want numeric separators preserved in %q", got, input)
		}
		second, err := testFormatter().Format(t.Context(), got, "numbers.nflow")
		if err != nil {
			t.Fatalf("Format() rejected its own output: %v", err)
		}
		if second != got {
			t.Fatalf("format is not idempotent: %q != %q", second, got)
		}
	}

	for _, source := range []string{"1__2\n", "1_\n", "1._2\n"} {
		if _, err := testFormatter().Format(t.Context(), source, "invalid-number.nflow"); err == nil {
			t.Errorf("Format(%q) succeeded, want invalid separator error", source)
		}
	}
}

func TestHashCommentDetectionMatchesCompilerLexer(t *testing.T) {
	for _, tt := range []struct {
		text string
		want bool
	}{
		{text: "foo# bar -> baz", want: true},
		{text: "  #comment", want: true},
		{text: "foo #bar", want: false},
		{text: "foo#", want: false},
	} {
		if got := hasSourceComment(tt.text); got != tt.want {
			t.Errorf("hasSourceComment(%q) = %t, want %t", tt.text, got, tt.want)
		}
	}

	input := "foo# bar -> baz\n"
	got, err := testFormatter().Format(t.Context(), input, "hash-comment.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if got != input {
		t.Fatalf("Format() changed source following a hash comment: %q", got)
	}
}

func TestBraceDeltaHashCommentBoundariesMatchLexer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line string
		want int
	}{
		{line: "@macro rewrite() { value#name }", want: 0},
		{line: "@macro rewrite() { value #name }", want: 0},
		{line: "@macro rewrite() { value# comment }", want: 1},
		{line: "@func math.pick() any { #.items[0] }", want: 0},
	} {
		if got := braceDelta(tc.line); got != tc.want {
			t.Errorf("braceDelta(%q) = %d, want %d", tc.line, got, tc.want)
		}
	}
}

func TestBraceDeltaPreservesBracesAfterMultilineHashIterator(t *testing.T) {
	state := braceScanState{}
	for _, tc := range []struct {
		line string
		want int
	}{
		{line: "@macro rewrite() {", want: 1},
		{line: "  { values: items | filter(", want: 1},
		{line: "    # > 0) }", want: -1},
		{line: "}", want: -1},
	} {
		if got := braceDeltaWithCommentState(tc.line, &state); got != tc.want {
			t.Errorf("braceDeltaWithCommentState(%q) = %d, want %d", tc.line, got, tc.want)
		}
	}
}

func TestFormatOpaqueBlockHashDoesNotHideClosingBrace(t *testing.T) {
	input := "@macro rewrite() { value#name }\nservice.call:timeout=1s\n"
	want := "@macro rewrite() { value#name }\nservice.call :timeout=1s\n"
	got, err := testFormatter().Format(t.Context(), input, "macro-hash-boundary.nflow")
	if err != nil {
		t.Fatalf("Format() error = %v", err)
	}
	if got != want {
		t.Fatalf("Format() = %q, want %q", got, want)
	}
}

func TestFormatOpaqueBlockKeepsMultilineHashIteratorClosingBrace(t *testing.T) {
	input := "@macro rewrite() {\n  { values: items | filter(\n    # > 0) }\n}\nservice.call:timeout=1s\n"
	want := "@macro rewrite() {\n  { values: items | filter(\n    # > 0) }\n}\nservice.call :timeout=1s\n"
	got, err := testFormatter().Format(t.Context(), input, "macro-multiline-hash-iterator.nflow")
	if err != nil {
		t.Fatalf("Format() error = %v", err)
	}
	if got != want {
		t.Fatalf("Format() = %q, want %q", got, want)
	}
}

func TestFormatPreservesTernarySeparator(t *testing.T) {
	input := "wrap(value: (condition ? yes : no)) -> pick(field: \"value\")\n"
	got, err := testFormatter().Format(t.Context(), input, "ternary.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "yes : no") {
		t.Fatalf("ternary separator changed: %q", got)
	}
}

func TestFormatObjectFieldColonUsesSpaceAfter(t *testing.T) {
	got, err := testFormatter().Format(t.Context(), "{field:.input}\n", "object.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if got != "{field: .input}\n" {
		t.Fatalf("object field was formatted like a modifier: %q", got)
	}
}

func TestFormatReportsExpressionParseLocation(t *testing.T) {
	_, err := testFormatter().Format(t.Context(), "first\n\n(\n", "broken.nflow")
	if err == nil || !strings.Contains(err.Error(), "broken.nflow:3") {
		t.Fatalf("expected file and line parse error, got %v", err)
	}
}

func TestFormatPreservesTypedPipelineSignature(t *testing.T) {
	tests := []struct {
		name       string
		source     string
		wantHeader string
	}{
		{
			name:       "request",
			source:     "@pipeline create_task(request: TaskRequest) {\n  runtime.noop\n}\n",
			wantHeader: "@pipeline create_task(request: TaskRequest)",
		},
		{
			name:       "request and response",
			source:     "@pipeline create_task(request: !TaskRequest): TaskResponse {\n  runtime.noop\n}\n",
			wantHeader: "@pipeline create_task(request: !TaskRequest): TaskResponse",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := testFormatter().Format(t.Context(), tt.source, "typed-signature.nflow")
			if err != nil {
				t.Fatalf("Format() rejected typed @pipeline signature: %v", err)
			}
			if !strings.Contains(got, tt.wantHeader) {
				t.Fatalf("Format() = %q, want preserved signature %q", got, tt.wantHeader)
			}
			second, err := testFormatter().Format(t.Context(), got, "shared-schema.nflow")
			if err != nil {
				t.Fatalf("Format() rejected its own output: %v", err)
			}
			if second != got {
				t.Fatalf("format is not idempotent: %q != %q", second, got)
			}
		})
	}
}

func TestFormatPastedTaskAPIExampleKeepsSharedSchemaAfterValidRequireBlocks(t *testing.T) {
	source, err := os.ReadFile("testdata/taskapi_http_nats.nflow")
	if err != nil {
		t.Fatal(err)
	}
	filename := "taskapi_http_nats.nflow"
	_, _, err = compiler.Preprocess(t.Context(), compiler.NewDirectiveTable(requireext.Directive), string(source), filename)
	if err != nil {
		t.Fatalf("the real @require directive rejected the example options: %v", err)
	}

	formatted, err := testFormatter().Format(t.Context(), string(source), filename)
	if err != nil {
		t.Fatalf("Format() rejected the shared-schema example after valid @require blocks: %v", err)
	}
	if !strings.Contains(formatted, "@pipeline create_task(request: CreateTask)") {
		t.Fatal("formatter removed the pipeline's typed request signature")
	}
}

func TestFormatUsesRequireDirectiveParserForInlineAndMultilineOptions(t *testing.T) {
	tests := []struct {
		name   string
		source string
	}{{
		name:   "inline",
		source: "@require example.com/http as http { addr: \"127.0.0.1:8080\" }\ntrue\n",
	}, {
		name:   "multiline",
		source: "@require example.com/http as http\n{\n  addr: \"127.0.0.1:8080\",\n  timeout: \"5s\"\n}\ntrue\n",
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := compiler.Preprocess(t.Context(), compiler.NewDirectiveTable(requireext.Directive), tt.source, "require.nflow"); err != nil {
				t.Fatalf("the real @require directive rejected valid options: %v", err)
			}
			got, err := testFormatter().Format(t.Context(), tt.source, "require.nflow")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got, `addr: "127.0.0.1:8080"`) {
				t.Fatalf("formatter changed or lost the option object: %q", got)
			}
			second, err := testFormatter().Format(t.Context(), got, "require.nflow")
			if err != nil {
				t.Fatal(err)
			}
			if second != got {
				t.Fatalf("format is not idempotent: %q != %q", second, got)
			}
		})
	}

	invalid := "@require example.com/http as http { addr \"127.0.0.1:8080\" }\n"
	if _, err := testFormatter().Format(t.Context(), invalid, "bad-require.nflow"); err == nil || !strings.Contains(err.Error(), "@require options") {
		t.Fatalf("formatter did not report malformed @require option syntax: %v", err)
	}
}

func TestFormatCanonicalizesRequireSelectorsAndOptions(t *testing.T) {
	tests := []struct {
		name, source, want string
	}{
		{
			name:   "legacy selector with trailing comment",
			source: "@require example.com/foo v1.2.3 # keep this comment\n",
			want:   "@require example.com/foo@v1.2.3 # keep this comment\n",
		},
		{
			name:   "legacy alias after selector",
			source: "@require example.com/foo v1.2.3 as foo # keep alias\n",
			want:   "@require example.com/foo@v1.2.3 as foo # keep alias\n",
		},
		{
			name:   "legacy alias before selector",
			source: "@require example.com/foo as foo v1.2.3 // keep order comment\n",
			want:   "@require example.com/foo@v1.2.3 as foo // keep order comment\n",
		},
		{
			name:   "already canonical attached selector",
			source: "@require example.com/foo@release/v2 as foo # keep attached form\n",
			want:   "@require example.com/foo@release/v2 as foo # keep attached form\n",
		},
		{
			name:   "multiline options with trailing comment",
			source: "@require resilience\n{\n\tdefault_max: \"2\"\n\tbackoff: \"constant\"\n} # configure resilience defaults\n",
			want:   "@require resilience {\n  default_max: \"2\"\n  backoff: \"constant\"\n} # configure resilience defaults\n",
		},
		{
			name:   "inline options become canonical block",
			source: "@require example.com/foo v1.2.3 as foo { id: \"x\", retries: \"3\" } # inline comment\n",
			want:   "@require example.com/foo@v1.2.3 as foo {\n  id: \"x\"\n  retries: \"3\"\n} # inline comment\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := compiler.Preprocess(t.Context(), compiler.NewDirectiveTable(requireext.Directive), tc.source, "require.nflow"); err != nil {
				t.Fatalf("parser rejected @require source: %v", err)
			}
			got, err := testFormatter().Format(t.Context(), tc.source, "require.nflow")
			if err != nil {
				t.Fatalf("Format() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("Format() =\n%s\nwant\n%s", got, tc.want)
			}
			second, err := testFormatter().Format(t.Context(), got, "require.nflow")
			if err != nil {
				t.Fatalf("Format() rejected its output: %v", err)
			}
			if second != got {
				t.Fatalf("format is not idempotent:\n%s\n!=\n%s", second, got)
			}
		})
	}
}

func TestFormatRequirePreservesClosingBraceInsideQuotedValue(t *testing.T) {
	t.Parallel()

	input := "@require example.com/foo as foo { message: \"left } right\" }\n"
	want := "@require example.com/foo as foo {\n  message: \"left } right\"\n}\n"
	got, err := testFormatter().Format(t.Context(), input, "require-quoted-brace.nflow")
	if err != nil {
		t.Fatalf("Format() error = %v", err)
	}
	if got != want {
		t.Fatalf("Format() =\n%s\nwant\n%s", got, want)
	}
	second, err := testFormatter().Format(t.Context(), got, "require-quoted-brace.nflow")
	if err != nil {
		t.Fatalf("Format() rejected its output: %v", err)
	}
	if second != got {
		t.Fatalf("format is not idempotent:\n%s\n!=\n%s", second, got)
	}
}

func TestFormatPastedTaskAPIExampleIsIdempotent(t *testing.T) {
	source, err := os.ReadFile("testdata/taskapi_http_nats.nflow")
	if err != nil {
		t.Fatal(err)
	}
	got, err := testFormatter().Format(t.Context(), string(source), "taskapi_http_nats.nflow")
	if err != nil {
		t.Fatalf("Format() rejected the typed-signature example: %v", err)
	}
	second, err := testFormatter().Format(t.Context(), got, "taskapi_http_nats.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if second != got {
		t.Fatalf("format is not idempotent:\n%s\n!=\n%s", second, got)
	}
}

func TestFormatDoesNotTreatSchemaTextInHeaderValuesOrCommentsAsModifier(t *testing.T) {
	input := "@pipeline create_task:note=\"text :timeout=legacy\" { # :timeout=comment\n  runtime.noop\n}\n"
	if _, err := testFormatter().Format(t.Context(), input, "header.nflow"); err != nil {
		t.Fatalf("Format() rejected schema-like text in value/comment: %v", err)
	}
}

func TestFormatRejectsMissingPipelineBrace(t *testing.T) {
	_, err := testFormatter().Format(t.Context(), "@pipeline work\n  first\n", "pipeline.nflow")
	if err == nil || !strings.Contains(err.Error(), "pipeline.nflow:1") || !strings.Contains(err.Error(), "missing '{'") {
		t.Fatalf("expected source-positioned missing '{' error, got %v", err)
	}
}

func TestFormatPreservesOpaqueDirectiveBody(t *testing.T) {
	input := "@macro rewrite() {\n  runtime.call->macro:opaque\n  # keep   \n}\n"
	got, err := testFormatter().Format(t.Context(), input, "macro.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if got != input {
		t.Fatalf("opaque directive body changed:\n got %q\nwant %q", got, input)
	}
}

func TestFormatPreservesEndDelimitedGoActionVerbatim(t *testing.T) {
	input := "@go\taction greet # preserve this comment\n" +
		"import \"context\"\n" +
		"func Greet(ctx context.Context, input User) (User, error) {\n" +
		"    input.Name = `hello\n" +
		"@end\n" +
		"world`\n" +
		"    return input, nil\n" +
		"}\n" +
		"@end\n"
	got, err := testFormatter().Format(t.Context(), input, "go-action.nflow")
	if err != nil {
		t.Fatalf("Format() rejected Go action block: %v", err)
	}
	if got != input {
		t.Fatalf("Go action block changed:\n got %q\nwant %q", got, input)
	}
}

func TestFormatReportsMissingGoActionEnd(t *testing.T) {
	input := "@go action greet\nimport \"context\"\nfunc Greet() {}\n"
	_, err := testFormatter().Format(t.Context(), input, "go-action.nflow")
	if err == nil || !strings.Contains(err.Error(), "go-action.nflow:1") || !strings.Contains(err.Error(), "missing @end") {
		t.Fatalf("expected source-positioned missing @end error, got %v", err)
	}
}

func TestFormatBracedFuncIgnoresBlockCommentBraces(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		source string
	}{
		{
			name: "single-line comment",
			source: "@func math.answer() int {\n" +
				"  40 /* } is not the closing brace */ + 2\n" +
				"}\nservice.call:timeout=1s\n",
		},
		{
			name: "multiline comment",
			source: "@func math.answer() int {\n" +
				"  40 /* comment starts\n" +
				"  } is inside the comment\n" +
				"  comment ends */ + 2\n" +
				"}\nservice.call:timeout=1s\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := strings.Replace(tc.source, "service.call:timeout=1s", "service.call :timeout=1s", 1)
			got, err := testFormatter().Format(t.Context(), tc.source, "func-comment-braces.nflow")
			if err != nil {
				t.Fatalf("Format() error = %v", err)
			}
			if got != want {
				t.Fatalf("Format() =\n%s\nwant\n%s", got, want)
			}
			second, err := testFormatter().Format(t.Context(), got, "func-comment-braces.nflow")
			if err != nil {
				t.Fatalf("Format() rejected its output: %v", err)
			}
			if second != got {
				t.Fatalf("format is not idempotent:\n%s\n!=\n%s", second, got)
			}
		})
	}
}

func TestFormatBracedFuncHashIteratorDoesNotHideClosingBrace(t *testing.T) {
	input := "@func math.pick() any { #.items[0] }\nservice.call:timeout=1s\n"
	want := "@func math.pick() any { #.items[0] }\nservice.call :timeout=1s\n"
	got, err := testFormatter().Format(t.Context(), input, "func-hash-iterator.nflow")
	if err != nil {
		t.Fatalf("Format() error = %v", err)
	}
	if got != want {
		t.Fatalf("Format() =\n%s\nwant\n%s", got, want)
	}
	second, err := testFormatter().Format(t.Context(), got, "func-hash-iterator.nflow")
	if err != nil {
		t.Fatalf("Format() rejected its output: %v", err)
	}
	if second != got {
		t.Fatalf("format is not idempotent:\n%s\n!=\n%s", second, got)
	}
}

func TestFormatPreservesOnErrorDirectiveBlock(t *testing.T) {
	input := "@on_error {\n" +
		"  when error.kind == \"Unavailable\" -> error.info\n" +
		"  when error.kind == \"BadRequest\" -> error.info\n" +
		"  else -> error.info\n" +
		"}\n\n" +
		"runtime.noop\n"
	got, err := testFormatter().Format(t.Context(), input, "on-error.nflow")
	if err != nil {
		t.Fatalf("Format() rejected a valid @on_error block: %v", err)
	}
	if !strings.Contains(got, "when error.kind") {
		t.Fatalf("Format() dropped extension-owned clauses: %q", got)
	}
	second, err := testFormatter().Format(t.Context(), got, "on-error.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if second != got {
		t.Fatalf("format is not idempotent:\n%s\n!=\n%s", second, got)
	}
}

func TestFormatValidatesScopeExpressionInsidePipeline(t *testing.T) {
	input := "@pipeline scoped_example {\n" +
		"  @scope :retry=3 :timeout=1s {\n" +
		"    \"scoped\"\n" +
		"  }\n" +
		"  -> { scoped: .value }\n" +
		"}\n"
	got, err := testFormatter().Format(t.Context(), input, "scope-expression.nflow")
	if err != nil {
		t.Fatalf("Format() rejected a valid scoped pipeline expression: %v", err)
	}
	second, err := testFormatter().Format(t.Context(), got, "scope-expression.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if second != got {
		t.Fatalf("format is not idempotent:\n%s\n!=\n%s", second, got)
	}
}

func TestFormatTemplateRenderArgumentBlockWithBlankLines(t *testing.T) {
	template := `Hi {{.customer}},\n\nYour order {{.order_id}} is confirmed. Estimated delivery: {{.delivery_date}}.\n\nItems:\n{{range .items}}- {{.}}\n{{end}}\nThanks,\n{{.store}}`
	input := "@description \"Draft an order confirmation\"\n" +
		"@require template\n\n" +
		"template.render(\n" +
		"  template: \"" + template + "\",\n" +
		"  variables: {\n" +
		"    customer: \"Ada Lovelace\",\n\n\n" +
		"    order_id: \"SO-1042\",\n" +
		"    delivery_date: \"Tuesday, Oct 28\",\n" +
		"    items: [\"Notebook\", \"Pen\"],\n" +
		"    store: \"Northstar\"\n" +
		"  }\n)\n"
	want := "@description \"Draft an order confirmation\"\n" +
		"@require template\n\n" +
		"template.render(\n" +
		"  template: \"" + template + "\",\n" +
		"  variables: {\n" +
		"    customer: \"Ada Lovelace\",\n\n" +
		"    order_id: \"SO-1042\",\n" +
		"    delivery_date: \"Tuesday, Oct 28\",\n" +
		"    items: [\"Notebook\", \"Pen\"],\n" +
		"    store: \"Northstar\"\n" +
		"  }\n)\n"

	got, err := testFormatter().Format(t.Context(), input, "test-template.nflow")
	if err != nil {
		t.Fatalf("Format() rejected a valid multiline argument block: %v", err)
	}
	if got != want {
		t.Fatalf("Format() =\n%s\nwant\n%s", got, want)
	}
	if !strings.Contains(got, `template: "`+template+`"`) {
		t.Fatal("formatter changed the quoted template text")
	}
	second, err := testFormatter().Format(t.Context(), got, "test-template.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if second != got {
		t.Fatalf("format is not idempotent:\n%s\n!=\n%s", second, got)
	}
}

func TestFormatReindentsNestedArgumentBraces(t *testing.T) {
	input := "{\nnested: {\nanswer: 42\n}\n}\n"
	want := "{\n  nested: {\n    answer: 42\n  }\n}\n"
	got, err := testFormatter().Format(t.Context(), input, "argument-block.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Format() = %q, want %q", got, want)
	}
}

func TestFormatPreservesMultilineProjectionText(t *testing.T) {
	input := "`first\n  second->third:keep\nlast`\n"
	got, err := testFormatter().Format(t.Context(), input, "multiline.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if got != input {
		t.Fatalf("multiline raw expression changed:\n got %q\nwant %q", got, input)
	}
}

func TestBraceDeltaTreatsBacktickExpressionStringsAsRaw(t *testing.T) {
	t.Parallel()

	line := "value == `raw\\` + `}`"
	if got := braceDelta(line); got != 0 {
		t.Fatalf("braceDelta(%q) = %d, want 0", line, got)
	}
}

func TestFormatPipelineHeaderEscapedQuoteBeforeBrace(t *testing.T) {
	// An escaped quote inside a header value must not end quote state:
	// the '{' after the value is the block opener, not string content.
	input := "@pipeline work :desc=\"say \\\"hi\\\" {\" {\n  runtime.noop\n}\n"
	got, err := testFormatter().Format(t.Context(), input, "escaped.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, ":desc=\"say \\\"hi\\\" {\"") {
		t.Fatalf("Format() = %q, want escaped-quote value preserved", got)
	}
	second, err := testFormatter().Format(t.Context(), got, "escaped.nflow")
	if err != nil || second != got {
		t.Fatalf("format is not idempotent: second=%q err=%v", second, err)
	}
}

func TestFormatPipelineHeaderQuotedSlashesAndHash(t *testing.T) {
	// '//' and '#' inside quoted header values are not comments: the
	// opening brace belongs after the closing quote.
	input := "@pipeline work :route=\"https://api.example/x\" :tag=\"a#b\" {\n  runtime.noop\n}\n"
	got, err := testFormatter().Format(t.Context(), input, "quoted.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, ":route=\"https://api.example/x\"") || !strings.Contains(got, ":tag=\"a#b\"") {
		t.Fatalf("Format() = %q, want quoted values intact", got)
	}
	if strings.Contains(got, "https: {") || strings.Contains(got, ":tag=\"a {") {
		t.Fatalf("Format() split a quoted value at a comment marker: %q", got)
	}
	second, err := testFormatter().Format(t.Context(), got, "quoted.nflow")
	if err != nil || second != got {
		t.Fatalf("format is not idempotent: second=%q err=%v", second, err)
	}
}

func TestFormatSelectionBindingRoundTrip(t *testing.T) {
	t.Parallel()
	input := "@pipeline charge {\n\tpayments.charge(amount: 1) as payment {payment_id:id,status}\n}\n"
	got, err := testFormatter().Format(t.Context(), input, "selection.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "{payment_id: id, status}") {
		t.Fatalf("Format() = %q, want selection block normalized to {payment_id: id, status}", got)
	}
	second, err := testFormatter().Format(t.Context(), got, "selection.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if second != got {
		t.Fatalf("format is not idempotent:\nfirst:  %q\nsecond: %q", got, second)
	}
}

func TestFormatTrailingCommasStayTight(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		"@pipeline p {\n\t{a,}\n}\n",
		"@pipeline p {\n\t[a,]\n}\n",
		"@pipeline p {\n\tf(a,)\n}\n",
	} {
		got, err := testFormatter().Format(t.Context(), input, "trailing.nflow")
		if err != nil {
			t.Fatalf("Format(%q): %v", input, err)
		}
		if strings.Contains(got, ", }") || strings.Contains(got, ", ]") || strings.Contains(got, ", )") {
			t.Fatalf("Format(%q) = %q, want no space inserted before closers", input, got)
		}
		second, err := testFormatter().Format(t.Context(), got, "trailing.nflow")
		if err != nil {
			t.Fatalf("second Format(%q): %v", got, err)
		}
		if second != got {
			t.Fatalf("format is not idempotent: %q != %q", got, second)
		}
	}
}
