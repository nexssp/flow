package fs

import "testing"

func TestExcludeRegexDropsMatchingPaths(t *testing.T) {
	up := func(yield func(FileMeta, error) bool) {
		yield(FileMeta{RelPath: "src/app.go"}, nil)
		yield(FileMeta{RelPath: "config/.env.local"}, nil)
		yield(FileMeta{RelPath: "config/settings.yaml"}, nil)
	}
	var got []string
	for item, err := range ExcludeRegex(ExcludeRegexConfig{Pattern: `(?i)(^|/)\.env`})(up) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, item.RelPath)
	}
	if len(got) != 2 || got[0] != "src/app.go" || got[1] != "config/settings.yaml" {
		t.Fatalf("filtered paths = %#v", got)
	}
}

func TestExcludeRegexRejectsInvalidPattern(t *testing.T) {
	up := func(yield func(FileMeta, error) bool) {
		yield(FileMeta{RelPath: "src/app.go"}, nil)
	}
	for _, err := range ExcludeRegex(ExcludeRegexConfig{Pattern: "("})(up) {
		if err == nil {
			t.Fatal("invalid regex produced no error")
		}
		return
	}
	t.Fatal("invalid regex was accepted")
}
