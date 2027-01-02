package compiler

import (
	"strings"
	"testing"
)

func TestParseBlockOptions_SingleLine(t *testing.T) {
	t.Parallel()
	lines := []string{`@pool x [a,b] { strategy: "round_robin", key: ".tid" }`}
	options, next, err := ParseBlockOptions(lines, 0)
	if err != nil {
		t.Fatal(err)
	}
	if next != 1 {
		t.Fatalf("next = %d, want 1", next)
	}
	if options["strategy"] != "round_robin" {
		t.Errorf("strategy = %q, want round_robin", options["strategy"])
	}
	if options["key"] != ".tid" {
		t.Errorf("key = %q, want .tid", options["key"])
	}
}

func TestParseBlockOptions_MultiLine(t *testing.T) {
	t.Parallel()
	lines := []string{
		`@pool x [a,b] {`,
		`    strategy: "hash"`,
		`    key: ".tenant.id"`,
		`}`,
		`next`,
	}
	options, next, err := ParseBlockOptions(lines, 0)
	if err != nil {
		t.Fatal(err)
	}
	if next != 4 {
		t.Fatalf("next = %d, want 4", next)
	}
	if options["strategy"] != "hash" || options["key"] != ".tenant.id" {
		t.Fatalf("options = %#v", options)
	}
}

func TestParseBlockOptions_EmptyBlockReturnsNil(t *testing.T) {
	t.Parallel()
	lines := []string{`@pool x [a,b] { }`}
	options, _, err := ParseBlockOptions(lines, 0)
	if err != nil {
		t.Fatal(err)
	}
	if options != nil {
		t.Fatalf("options = %#v, want nil", options)
	}
}

func TestReadBlockWithSpansBalancesNestedBracesAndIgnoresCommentsAndStrings(t *testing.T) {
	lines := []string{
		`@schema Request {`,
		`  ID string`,
		`  Nested struct {`,
		`    Text string`,
		`  }`,
		`  Note string # }`,
		`  Literal string = "}"`,
		`}`,
		`next`,
	}
	block, err := ReadBlockWithSpans(lines, 0)
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Join(lines, "\n")
	open := strings.IndexByte(source, '{')
	closingBraceAt := strings.LastIndex(source, "\n}") + 1
	if block.Next != 8 {
		t.Fatalf("next = %d, want 8", block.Next)
	}
	if block.Span != (SourceSpan{Start: open, End: closingBraceAt + 1}) {
		t.Fatalf("block span = %#v, want [%d,%d)", block.Span, open, closingBraceAt+1)
	}
	if block.BodySpan != (SourceSpan{Start: open + 1, End: closingBraceAt}) {
		t.Fatalf("body span = %#v, want [%d,%d)", block.BodySpan, open+1, closingBraceAt)
	}
	if len(block.Body) != 6 {
		t.Fatalf("body entries = %#v, want six lines before the outer closing brace", block.Body)
	}
}

func TestReadBlockWithSpansTreatsBackticksAsRawInExpressionClauses(t *testing.T) {
	t.Parallel()

	lines := []string{
		`@on_error {`,
		"  when value == `raw\\` + `}` -> error.info",
		`}`,
		`runtime.noop`,
	}
	block, err := ReadBlockWithSpans(lines, 0)
	if err != nil {
		t.Fatal(err)
	}
	if block.Next != 3 {
		t.Fatalf("next = %d, want 3", block.Next)
	}
	if len(block.Body) != 1 || block.Body[0] != strings.TrimSpace(lines[1]) {
		t.Fatalf("body = %#v, want the complete expression clause", block.Body)
	}
}

func TestReadBlockWithSpansPreservesHashIteratorOperator(t *testing.T) {
	t.Parallel()

	lines := []string{
		`@on_error {`,
		`  # endsWith is a comment here`,
		`  when all(["x"], # endsWith "x") -> true`,
		`}`,
	}
	block, err := ReadBlockWithSpans(lines, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := `when all(["x"], # endsWith "x") -> true`
	if len(block.Body) != 1 || block.Body[0] != want {
		t.Fatalf("body = %#v, want complete iterator expression %q", block.Body, want)
	}
}

func TestParseList(t *testing.T) {
	t.Parallel()
	cases := []struct {
		line string
		want []string
	}{
		{`@pool x [a, b, c]`, []string{"a", "b", "c"}},
		{`@pool x [single]`, []string{"single"}},
		{`@pool x []`, nil},
		{`@pool x`, nil},
		{`@pool x [a,b] { strategy: "rr" }`, []string{"a", "b"}},
	}
	for _, c := range cases {
		got := ParseList(c.line)
		if len(got) != len(c.want) {
			t.Errorf("%q: got %v, want %v", c.line, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%q: got %v, want %v", c.line, got, c.want)
				break
			}
		}
	}
}

func TestTopLevelScannersTreatBackticksAsRawStrings(t *testing.T) {
	t.Parallel()

	source := "`raw\\` + first, second"
	got := SplitTopLevel(source, ',')
	want := []string{"`raw\\` + first", " second"}
	if len(got) != len(want) {
		t.Fatalf("SplitTopLevel(%q) = %#v, want %#v", source, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("SplitTopLevel(%q)[%d] = %q, want %q", source, i, got[i], want[i])
		}
	}

	wantIndex := strings.IndexByte(source, ',')
	if gotIndex := IndexTopLevel(source, ','); gotIndex != wantIndex {
		t.Fatalf("IndexTopLevel(%q, ',') = %d, want %d", source, gotIndex, wantIndex)
	}
}

func TestReadRawBlockKeepsVerbatimBodyLines(t *testing.T) {
	t.Parallel()
	lines := []string{
		"@pipeline work {",
		"  # comment stays",
		"",
		"  runtime.noop",
		"}",
		"runtime.next",
	}
	read, err := ReadRawBlock(lines, 0, strings.IndexByte(lines[0], '{'), 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"  # comment stays", "", "  runtime.noop"}
	if len(read.BodyLines) != len(want) {
		t.Fatalf("BodyLines = %#v, want %#v", read.BodyLines, want)
	}
	for i := range want {
		if read.BodyLines[i] != want[i] {
			t.Fatalf("BodyLines[%d] = %q, want %q", i, read.BodyLines[i], want[i])
		}
	}
	if read.Next != 5 {
		t.Fatalf("Next = %d, want 5", read.Next)
	}
}

func TestReadRawBlockSkipsHeaderContinuationsBeforeBodyStart(t *testing.T) {
	t.Parallel()
	lines := []string{
		"@pipeline work {",
		"  :retry=2",
		"  runtime.noop",
		"}",
	}
	read, err := ReadRawBlock(lines, 0, strings.IndexByte(lines[0], '{'), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.BodyLines) != 1 || read.BodyLines[0] != "  runtime.noop" {
		t.Fatalf("BodyLines = %#v, want only the body line", read.BodyLines)
	}
	if read.Next != 4 {
		t.Fatalf("Next = %d, want 4", read.Next)
	}
}

func TestReadRawBlockKeepsSameLineFragmentsAndRejectsTrailingContent(t *testing.T) {
	t.Parallel()
	lines := []string{"@pipeline work { runtime.noop }"}
	read, err := ReadRawBlock(lines, 0, strings.IndexByte(lines[0], '{'), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.BodyLines) != 1 || strings.TrimSpace(read.BodyLines[0]) != "runtime.noop" {
		t.Fatalf("BodyLines = %#v, want the same-line fragment", read.BodyLines)
	}
	_, err = ReadRawBlock([]string{"@pipeline work {", "} trailing"}, 0, 15, 1)
	if err == nil || !strings.Contains(err.Error(), "unexpected content after '}'") {
		t.Fatalf("trailing content error = %v", err)
	}
}

func TestReadRawBlockUnclosedAndBracesInStrings(t *testing.T) {
	t.Parallel()
	lines := []string{
		"@pipeline work {",
		`  step :desc="}"`,
		"  runtime.noop",
		"}",
	}
	read, err := ReadRawBlock(lines, 0, strings.IndexByte(lines[0], '{'), 1)
	if err != nil {
		t.Fatal(err)
	}
	if read.Next != 4 {
		t.Fatalf("Next = %d, want 4 (quoted brace must not close the block)", read.Next)
	}
	_, err = ReadRawBlock([]string{"@pipeline work {", "  runtime.noop"}, 0, 15, 1)
	if err == nil || err.Error() != "unclosed '{'" {
		t.Fatalf("unclosed error = %v", err)
	}
}
