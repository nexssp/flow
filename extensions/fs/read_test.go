package fs

import (
	"io"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func TestParseLineRanges(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		spec    string
		want    []lineRange
		wantErr bool
	}{
		{"empty", "", nil, false},
		{"single", "10", []lineRange{{start: 10, end: 10}}, false},
		{"range", "10-20", []lineRange{{start: 10, end: 20}}, false},
		{"open range", "10-", []lineRange{{start: 10, end: -1}}, false},
		{"union", "1,3,5-7", []lineRange{
			{start: 1, end: 1},
			{start: 3, end: 3},
			{start: 5, end: 7},
		}, false},
		{"invalid number", "abc", nil, true},
		{"negative", "-5", nil, true},
		{"bad range", "5-3", nil, true},
		{"zero", "0", nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseLineRanges(c.spec)
			if c.wantErr {
				ktest.RequireCondition(t, err != nil, "expected error for %q", c.spec)
				return
			}
			ktest.RequireNoError(t, err)
			ktest.RequireEqual(t, got, c.want)
		})
	}
}

func TestIsLineIncluded(t *testing.T) {
	t.Parallel()
	ranges := []lineRange{{start: 5, end: 10}, {start: 20, end: -1}}
	cases := map[int]bool{
		4: false, 5: true, 7: true, 10: true, 11: false,
		19: false, 20: true, 100: true,
	}
	for line, want := range cases {
		t.Run("", func(t *testing.T) {
			t.Parallel()
			ktest.RequireEqual(t, isLineIncluded(line, ranges), want)
		})
	}
}

func TestRead_WholeFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "a.txt")
	ktest.RequireNoError(t, os.WriteFile(path, []byte("line1\nline2\nline3\n"), 0o600))

	scratch := make([]byte, readBufferSize)
	got, err := readFileContent(path, nil, scratch)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(got), "line1\nline2\nline3\n")
}

func TestReadSmallFileContinuesAfterShortRead(t *testing.T) {
	reader := &chunkedReader{content: []byte("complete file"), chunkSize: 2}
	got, err := readSmallFile(reader, make([]byte, 32))
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(got), "complete file")
}

func TestReadSmallFileContinuesAfterFillingScratch(t *testing.T) {
	reader := &chunkedReader{content: []byte("complete file with remainder"), chunkSize: 2}
	got, err := readSmallFile(reader, make([]byte, len("complete file")))
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(got), "complete file with remainder")
}

func TestReadBoundedRejectsContentAboveTotalByteLimit(t *testing.T) {
	got, err := readBounded(strings.NewReader("123456"), 5)
	if err == nil {
		t.Fatal("readBounded accepted content larger than the byte limit")
	}
	if got != nil {
		t.Fatalf("readBounded returned partial content on limit error: %q", got)
	}
}

func TestBoundedScannerTracksTotalBytes(t *testing.T) {
	scanner, consumed := newBoundedScanner(strings.NewReader("first\nsecond\n"), 5)
	for scanner.Scan() {
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if consumed.bytes <= 5 || consumed.bytes > 6 {
		t.Fatalf("bounded scanner consumed %d bytes, want at most limit+1 (6) and more than limit (5)", consumed.bytes)
	}
}

func TestReadFileContentAtRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if _, err := readFileContentAt("link.txt", root, nil, make([]byte, readBufferSize)); err == nil {
		t.Fatal("readFileContentAt followed a symlink outside the trusted root")
	}
}

type chunkedReader struct {
	content   []byte
	chunkSize int
}

func (r *chunkedReader) Read(p []byte) (int, error) {
	if len(r.content) == 0 {
		return 0, io.EOF
	}
	n := min(len(p), r.chunkSize, len(r.content))
	copy(p, r.content[:n])
	r.content = r.content[n:]
	return n, nil
}

func TestRead_YieldsOwnedContentAcrossItemsAndInvocations(t *testing.T) {
	dir := t.TempDir()
	paths := []string{
		filepath.Join(dir, "one.txt"),
		filepath.Join(dir, "two.txt"),
		filepath.Join(dir, "three.txt"),
	}
	wants := []string{"first file content", "second file content", "later invocation content"}
	for i, path := range paths {
		ktest.RequireNoError(t, os.WriteFile(path, []byte(wants[i]), 0o600))
	}

	first := collectRead(t, paths[:2]...)
	ktest.RequireEqual(t, len(first), 2)
	ktest.RequireEqual(t, string(first[0].Content), wants[0])
	ktest.RequireEqual(t, string(first[1].Content), wants[1])

	later := collectRead(t, paths[2])
	ktest.RequireEqual(t, len(later), 1)
	ktest.RequireEqual(t, string(later[0].Content), wants[2])
	ktest.RequireEqual(t, string(first[0].Content), wants[0])
	ktest.RequireEqual(t, string(first[1].Content), wants[1])
}

func collectRead(tb testing.TB, paths ...string) []FileContent {
	tb.Helper()
	upstream := iter.Seq2[FileMeta, error](func(yield func(FileMeta, error) bool) {
		for _, path := range paths {
			if !yield(FileMeta{Path: path}, nil) {
				return
			}
		}
	})
	var got []FileContent
	for item, err := range Read(ReadConfig{})(upstream) {
		ktest.RequireNoError(tb, err)
		got = append(got, item)
	}
	return got
}

func TestRead_LineRanges(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "a.txt")
	ktest.RequireNoError(t, os.WriteFile(path, []byte("l1\nl2\nl3\nl4\nl5\n"), 0o600))

	ranges, _ := parseLineRanges("2-4")
	got, err := readFileContent(path, ranges, nil)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(got), "l2\nl3\nl4\n")
}

func TestRead_LineRangesAllowLineLargerThanScannerDefault(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "long.txt")
	line := strings.Repeat("x", 70*1024)
	ktest.RequireNoError(t, os.WriteFile(path, []byte(line+"\n"), 0o600))
	ranges, err := parseLineRanges("1")
	ktest.RequireNoError(t, err)
	got, err := readFileContent(path, ranges, nil)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(got), line+"\n")
}

func TestRead_LineRangesAllowLineAtSupportedLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "limit.txt")
	line := strings.Repeat("x", maxTextLineBytes)
	ktest.RequireNoError(t, os.WriteFile(path, []byte(line+"\r\n"), 0o600))
	ranges, err := parseLineRanges("1")
	ktest.RequireNoError(t, err)
	got, err := readFileContent(path, ranges, nil)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(got), line+"\n")
}

func TestRead_LineRangesRejectLineAboveSupportedLimit(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "too-long.txt")
	ktest.RequireNoError(t, os.WriteFile(path, []byte(strings.Repeat("x", maxTextLineBytes+1)), 0o600))
	ranges, err := parseLineRanges("1")
	ktest.RequireNoError(t, err)
	if _, err := readFileContent(path, ranges, nil); err == nil {
		t.Fatal("readFileContent succeeded for a line above the supported limit")
	}
}

func TestRead_OpenRange(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "a.txt")
	ktest.RequireNoError(t, os.WriteFile(path, []byte("l1\nl2\nl3\n"), 0o600))

	ranges, _ := parseLineRanges("2-")
	got, err := readFileContent(path, ranges, nil)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(got), "l2\nl3\n")
}
