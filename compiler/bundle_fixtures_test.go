package compiler

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

type walkErrorFS struct {
	err error
}

func (f walkErrorFS) Open(string) (fs.File, error) {
	return nil, f.err
}

func TestDiscoverFixturesReportsWalkErrors(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("injected traversal failure")
	features := discoverFixtures("sample", walkErrorFS{err: wantErr})
	if len(features) != 1 {
		t.Fatalf("discovered %d features, want one error diagnostic", len(features))
	}
	feature := features[0]
	if feature.Name != "fixture discovery failed" {
		t.Errorf("diagnostic name = %q, want %q", feature.Name, "fixture discovery failed")
	}
	if feature.Source != "sample" {
		t.Errorf("diagnostic source = %q, want %q", feature.Source, "sample")
	}
	if !strings.Contains(feature.DiscoveryError, wantErr.Error()) {
		t.Errorf("discovery error = %q, want it to include %q", feature.DiscoveryError, wantErr)
	}
}

func TestDiscoverFixtures_LoadsCompanionFilesFromPerFixtureDirectory(t *testing.T) {
	t.Parallel()

	fixtures := fstest.MapFS{
		"nflows/happy/read.nflow":       &fstest.MapFile{Data: []byte("@description \"Happy: read a local fixture\"\nnoop")},
		"nflows/happy/read/input.txt":   &fstest.MapFile{Data: []byte("example input\n")},
		"nflows/happy/read/child.nflow": &fstest.MapFile{Data: []byte("@pipeline child\n  noop\n@end\n")},
		"nflows/edge/no_data.nflow":     &fstest.MapFile{Data: []byte("@description \"Edge: no sidecar directory\"\nnoop")},
	}

	features := discoverFixtures("sample", fixtures)
	if len(features) != 2 {
		t.Fatalf("discovered %d fixtures, want 2", len(features))
	}
	var read *SelfTestFeature
	for i := range features {
		if features[i].Name == "Happy: read a local fixture" {
			read = &features[i]
		}
	}
	if read == nil {
		t.Fatal("fixture with companion files was not discovered")
	}
	if got := read.Files["input.txt"]; got != "example input\n" {
		t.Fatalf("companion data = %q, want %q", got, "example input\n")
	}
	if got := read.Files["child.nflow"]; got == "" {
		t.Fatal("nested .nflow companion was not included as parent fixture data")
	}
	for i := range features {
		if features[i].Name == "Edge: no sidecar directory" && len(features[i].Files) != 0 {
			t.Fatalf("fixture without companion directory has data: %#v", features[i].Files)
		}
	}
}

func TestDiscoverFixtures_LoadsFlatCompanionFiles(t *testing.T) {
	t.Parallel()

	fixtures := fstest.MapFS{
		"nflows/read.nflow":                  &fstest.MapFile{Data: []byte("@description \"Read flat inputs\"\nnoop")},
		"nflows/read--input.txt":             &fstest.MapFile{Data: []byte("example input\n")},
		"nflows/read--schemas--settings.yml": &fstest.MapFile{Data: []byte("host: example.test\n")},
		"nflows/read--child.nflow":           &fstest.MapFile{Data: []byte("@pipeline child\n  noop\n@end\n")},
		"nflows/no_data.nflow":               &fstest.MapFile{Data: []byte("@description \"No sidecars\"\nnoop")},
	}

	features := discoverFixtures("sample", fixtures)
	if len(features) != 2 {
		t.Fatalf("discovered %d fixtures, want 2", len(features))
	}
	var read *SelfTestFeature
	for i := range features {
		if features[i].Name == "Read flat inputs" {
			read = &features[i]
		}
	}
	if read == nil {
		t.Fatal("fixture with flat companion files was not discovered")
	}
	if got := read.Files["input.txt"]; got != "example input\n" {
		t.Fatalf("flat companion data = %q, want %q", got, "example input\n")
	}
	if got := read.Files["schemas/settings.yml"]; got != "host: example.test\n" {
		t.Fatalf("nested flat companion data = %q, want %q", got, "host: example.test\n")
	}
	if got := read.Files["child.nflow"]; got == "" {
		t.Fatal("flat child flow was not included as parent fixture data")
	}
	for _, feature := range features {
		if feature.Name == "No sidecars" && len(feature.Files) != 0 {
			t.Fatalf("fixture without sidecars has data: %#v", feature.Files)
		}
	}
}

func TestDiscoverFixtures_LoadsRecursiveDiamondIncludeTree(t *testing.T) {
	t.Parallel()

	root := "@description \"Diamond include fixture\"\n" +
		"@include \"./includes/left.nflow\" AS left\n" +
		"@include \"./includes/right.nflow\" AS right\n" +
		"left.run\nright.run\n"
	left := "@include \"./shared.nflow\" AS common\n@pipeline run\n  noop\n@end\n"
	right := "@include \"./shared.nflow\" AS common\n@pipeline run\n  noop\n@end\n"
	shared := "@symbols common {\n  label: \"shared\"\n}\n"
	fixtures := fstest.MapFS{
		"nflows/root.nflow":            &fstest.MapFile{Data: []byte(root)},
		"nflows/independent.nflow":     &fstest.MapFile{Data: []byte("@description \"Independent fixture\"\nnoop")},
		"nflows/includes/left.nflow":   &fstest.MapFile{Data: []byte(left)},
		"nflows/includes/right.nflow":  &fstest.MapFile{Data: []byte(right)},
		"nflows/includes/shared.nflow": &fstest.MapFile{Data: []byte(shared)},
	}

	features := discoverFixtures("sample", fixtures)
	if len(features) != 2 {
		t.Fatalf("discovered %d fixtures, want only the root and independent fixtures", len(features))
	}
	var rootFeature *SelfTestFeature
	for i := range features {
		if features[i].Name == "Diamond include fixture" {
			rootFeature = &features[i]
		}
		if strings.Contains(features[i].Source, "/includes/") {
			t.Errorf("included helper %q was also discovered as a standalone fixture", features[i].Source)
		}
	}
	if rootFeature == nil {
		t.Fatal("diamond root fixture was not discovered")
	}
	if got := rootFeature.Files[rootFeature.Source]; got != root {
		t.Fatalf("staged root content = %q, want source fixture", got)
	}
	for sourcePath, want := range map[string]string{
		"sample/nflows/includes/left.nflow":   left,
		"sample/nflows/includes/right.nflow":  right,
		"sample/nflows/includes/shared.nflow": shared,
	} {
		if got := rootFeature.Files[sourcePath]; got != want {
			t.Errorf("staged include %q = %q, want %q", sourcePath, got, want)
		}
	}
}

func TestDiscoverFixtures_StagesFlatCompanionIncludeAtSourcePath(t *testing.T) {
	t.Parallel()

	root := "@include \"./child.nflow\" AS child\nchild.run\n"
	child := "@pipeline run\n  noop\n@end\n"
	fixtures := fstest.MapFS{
		"nflows/root.nflow":        &fstest.MapFile{Data: []byte(root)},
		"nflows/root--child.nflow": &fstest.MapFile{Data: []byte(child)},
	}

	features := discoverFixtures("sample", fixtures)
	if len(features) != 1 {
		t.Fatalf("discovered %d fixtures, want one root fixture", len(features))
	}
	feature := features[0]
	if got := feature.Files[feature.Source]; got != root {
		t.Fatalf("staged root content = %q, want source fixture", got)
	}
	if got := feature.Files["sample/nflows/child.nflow"]; got != child {
		t.Fatalf("staged flat companion include = %q, want %q", got, child)
	}
}

func TestLocalFixtureIncludeTargetSkipsBundleAndAbsolutePaths(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		line string
		want string
		ok   bool
	}{
		{line: `@include ".\includes\actions.nflow" AS actions`, want: "./includes/actions.nflow", ok: true},
		{line: `@include selftestkit:nflows/shared.nflow AS shared`},
		{line: `@include "C:\flows\shared.nflow" AS shared`},
		{line: `@include "//server/flows/shared.nflow" AS shared`},
	} {
		got, ok := localFixtureIncludeTarget(tc.line)
		if got != tc.want || ok != tc.ok {
			t.Errorf("localFixtureIncludeTarget(%q) = (%q, %v), want (%q, %v)", tc.line, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDiscoverFixturesRecognizesSyntaxOnlyMarker(t *testing.T) {
	t.Parallel()

	fixtures := fstest.MapFS{
		"nflows/syntax.nflow":  &fstest.MapFile{Data: []byte("@description \"Syntax fixture\"\n# @syntax-only\nnoop")},
		"nflows/runtime.nflow": &fstest.MapFile{Data: []byte("@description \"Runtime fixture\"\nnoop")},
	}

	features := discoverFixtures("sample", fixtures)
	if len(features) != 2 {
		t.Fatalf("discovered %d fixtures, want 2", len(features))
	}
	for _, feature := range features {
		switch feature.Name {
		case "Syntax fixture":
			if !feature.SyntaxOnly {
				t.Errorf("syntax fixture SyntaxOnly = false, want true")
			}
		case "Runtime fixture":
			if feature.SyntaxOnly {
				t.Errorf("ordinary fixture SyntaxOnly = true, want false")
			}
		default:
			t.Errorf("unexpected fixture %q", feature.Name)
		}
	}
}

func TestDiscoverFixturesRecognizesExpectedCompileErrorMarker(t *testing.T) {
	t.Parallel()

	fixtures := fstest.MapFS{
		"nflows/expected.nflow": &fstest.MapFile{Data: []byte("@description \"Expected compile error\"\n# @expect-compile-error  unknown schema  \nnoop")},
		"nflows/syntax.nflow":   &fstest.MapFile{Data: []byte("@description \"Syntax fixture\"\n# @syntax-only\nnoop")},
		"nflows/normal.nflow":   &fstest.MapFile{Data: []byte("@description \"Normal fixture\"\nnoop")},
	}

	features := discoverFixtures("sample", fixtures)
	if len(features) != 3 {
		t.Fatalf("discovered %d fixtures, want 3", len(features))
	}
	for _, feature := range features {
		switch feature.Name {
		case "Expected compile error":
			if feature.ExpectCompileError != "unknown schema" {
				t.Errorf("expected compile error = %q, want %q", feature.ExpectCompileError, "unknown schema")
			}
			if feature.SyntaxOnly {
				t.Error("expected-error fixture is unexpectedly syntax-only")
			}
		case "Syntax fixture":
			if !feature.SyntaxOnly {
				t.Error("syntax fixture is not marked syntax-only")
			}
			if feature.ExpectCompileError != "" {
				t.Errorf("syntax fixture expected compile error = %q, want empty", feature.ExpectCompileError)
			}
		case "Normal fixture":
			if feature.SyntaxOnly {
				t.Error("normal fixture is unexpectedly syntax-only")
			}
			if feature.ExpectCompileError != "" {
				t.Errorf("normal fixture expected compile error = %q, want empty", feature.ExpectCompileError)
			}
		default:
			t.Errorf("unexpected fixture %q", feature.Name)
		}
	}
}
