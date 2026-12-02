package lexical

import (
	"strings"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func TestIsHeaderComment(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		text string
		want bool
	}{
		{name: "hash comment", text: "# heading", want: true},
		{name: "slash comment", text: "// heading", want: true},
		{name: "empty"},
		{name: "leading space", text: " # heading"},
		{name: "single slash", text: "/ heading"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ktest.RequireEqual(t, IsHeaderComment(tc.text), tc.want)
		})
	}
}

func TestHashStartsCommentMatchesLexerBoundaries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		source string
		want   bool
	}{
		{name: "hash followed by whitespace", source: "foo# bar", want: true},
		{name: "line-leading hash", source: "  #comment", want: true},
		{name: "hash followed by identifier", source: "foo#bar"},
		{name: "spaced hash followed by identifier", source: "foo #bar"},
		{name: "line-leading hash on later line", source: "foo\n  #comment", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			index := strings.LastIndexByte(tc.source, '#')
			if got := HashStartsComment(tc.source, index); got != tc.want {
				t.Errorf("HashStartsComment(%q, %d) = %t, want %t", tc.source, index, got, tc.want)
			}
		})
	}
}

func TestIsHashLineCommentRecognizesEndsWithIterator(t *testing.T) {
	t.Parallel()
	if IsHashLineComment(`# endsWith "x"`, 0) {
		t.Fatal(`# endsWith "x" was classified as a line comment`)
	}
}
