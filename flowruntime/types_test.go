package flowruntime

import "testing"

func TestPositionString(t *testing.T) {
	for _, tc := range []struct {
		position Position
		want     string
	}{
		{Position{}, "<input>"},
		{Position{File: "flow.nflow"}, "flow.nflow"},
		{Position{File: "flow.nflow", Line: 2}, "flow.nflow:2"},
		{Position{File: "flow.nflow", Line: 2, Col: 3}, "flow.nflow:2:3"},
	} {
		if got := tc.position.String(); got != tc.want {
			t.Fatalf("Position%+v.String() = %q, want %q", tc.position, got, tc.want)
		}
	}
}

func TestSetSourceLinesCopiesOrigins(t *testing.T) {
	lines := []SourceLine{{Origins: []Position{{File: "flow.nflow", Line: 1}}}}
	meta := map[string]any{}
	SetSourceLines(meta, lines)
	lines[0].Origins[0].Line = 99
	got := SourceLinesFromMeta(meta)
	if got[0].Origins[0].Line != 1 {
		t.Fatalf("source provenance mutated through caller slice: %#v", got)
	}
}
