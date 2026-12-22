package fs

import "testing"

func TestFilterIncludeUsesGlobOrPathPrefix(t *testing.T) {
	items := []FileMeta{
		{RelPath: "src/app.go"},
		{RelPath: "src/other.txt"},
		{RelPath: "docs/guide.md"},
	}
	up := func(yield func(FileMeta, error) bool) {
		for _, item := range items {
			if !yield(item, nil) {
				return
			}
		}
	}
	op := Filter(FilterConfig{Include: "*.go,docs/"})
	var got []string
	for item, err := range op(up) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, item.RelPath)
	}
	if len(got) != 2 || got[0] != "src/app.go" || got[1] != "docs/guide.md" {
		t.Fatalf("filtered paths = %#v", got)
	}
}
