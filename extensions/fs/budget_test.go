package fs

import (
	"strings"
	"testing"
)

func TestBudgetAllowsWithinLimits(t *testing.T) {
	items := []FileMeta{{RelPath: "a.go", Size: 10}, {RelPath: "b.go", Size: 20}}
	up := func(yield func(FileMeta, error) bool) {
		for _, item := range items {
			if !yield(item, nil) {
				return
			}
		}
	}
	var got []FileMeta
	for item, err := range Budget(BudgetConfig{MaxFiles: 2, MaxBytes: 30})(up) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, item)
	}
	if len(got) != 2 {
		t.Fatalf("got %d files, want 2", len(got))
	}
}

func TestBudgetStopsBeforeOversizedInput(t *testing.T) {
	up := func(yield func(FileMeta, error) bool) {
		yield(FileMeta{RelPath: "a.go", Size: 10}, nil)
		yield(FileMeta{RelPath: "b.go", Size: 10}, nil)
	}
	for _, tc := range []struct {
		name string
		cfg  BudgetConfig
		want string
	}{
		{"max_files", BudgetConfig{MaxFiles: 1}, "max_files 1"},
		{"max_bytes", BudgetConfig{MaxBytes: 15}, "max_bytes 15"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []FileMeta
			var gotErr error
			for item, err := range Budget(tc.cfg)(up) {
				if err != nil {
					gotErr = err
					break
				}
				got = append(got, item)
			}
			if gotErr == nil || !strings.Contains(gotErr.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", gotErr, tc.want)
			}
			if len(got) == 0 {
				t.Fatal("expected at least one allowed item before the limit error")
			}
		})
	}
}
