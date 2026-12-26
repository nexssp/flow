package builder

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/extensions/goactions/codegen"
	"github.com/nexssp/flow/extensions/require"
)

func TestHarnessKeyWithGoActionsTracksGeneratedSourcesAndBaseInputs(t *testing.T) {
	requirement := require.Requirement{
		Import: "example.com/actions", Version: "v1.0.0", PackagePath: "example.com/actions",
		ModulePath: "example.com/actions", ResolvedVersion: "v1.0.0",
	}
	baseKey := func(req require.Requirement, buildConfig string) string {
		return harnessKeyForDriverWithBuildConfig([]require.Requirement{req}, "", "", "", buildConfig, "")
	}
	files := []codegen.File{
		{Path: "internal/goactions/schemas_gen.go", Content: "package goactions\ntype Input struct { Name string }\n"},
		{Path: "internal/goactions/action_0.go", Content: "package goactions\nfunc Run() int { return 1 }\n"},
		{Path: "internal/goactions/bundle_gen.go", Content: "package goactions\n"},
	}
	base := baseKey(requirement, "toolchain-a")
	key := harnessKeyWithGoActions(base, files)
	if key == base {
		t.Fatal("generated action source did not affect the harness key")
	}
	if got := harnessKeyWithGoActions(base, []codegen.File{files[2], files[0], files[1]}); got != key {
		t.Fatalf("generated file order changed harness key: got %q, want %q", got, key)
	}
	if got := harnessKeyWithGoActions(base, nil); got != base {
		t.Fatalf("empty generated action set changed harness key: got %q, want %q", got, base)
	}

	changedSource := append([]codegen.File(nil), files...)
	changedSource[1].Content = strings.Replace(changedSource[1].Content, "return 1", "return 2", 1)
	if got := harnessKeyWithGoActions(base, changedSource); got == key {
		t.Fatal("handler source edit reused the prior harness key")
	}
	changedSchema := append([]codegen.File(nil), files...)
	changedSchema[0].Content = strings.Replace(changedSchema[0].Content, "Name string", "Name string; Age int", 1)
	if got := harnessKeyWithGoActions(base, changedSchema); got == key {
		t.Fatal("generated schema edit reused the prior harness key")
	}

	changedRequirement := requirement
	changedRequirement.Version = "v1.0.1"
	changedRequirement.ResolvedVersion = "v1.0.1"
	if got := harnessKeyWithGoActions(baseKey(changedRequirement, "toolchain-a"), files); got == key {
		t.Fatal("dependency version change was lost when adding Go-action identity")
	}
	if got := harnessKeyWithGoActions(baseKey(requirement, "toolchain-b"), files); got == key {
		t.Fatal("Go toolchain change was lost when adding Go-action identity")
	}
}

func TestHarnessWritersStageAndAdoptGoActionsInBothModes(t *testing.T) {
	generated := codegen.Generated{Files: []codegen.File{{
		Path:    "internal/goactions/bundle_gen.go",
		Content: "package goactions\n",
	}}}
	for _, mode := range []harnessMode{harnessModeCLI, harnessModeThin} {
		t.Run(string(mode), func(t *testing.T) {
			directory := t.TempDir()
			if err := writeHarnessWithGeneratedGoActions(directory, "", "", "", nil, nil, mode, generated); err != nil {
				t.Fatalf("write %s harness: %v", mode, err)
			}

			mainSource, err := os.ReadFile(filepath.Join(directory, "main.go"))
			if err != nil {
				t.Fatalf("read generated main: %v", err)
			}
			for _, expected := range []string{codegen.GeneratedImportPath, "goactionsgen.Bundle()"} {
				if !strings.Contains(string(mainSource), expected) {
					t.Errorf("%s harness main is missing %q:\n%s", mode, expected, mainSource)
				}
			}
			if mode == harnessModeThin && strings.Contains(string(mainSource), "github.com/nexssp/flow/cli") {
				t.Fatal("thin harness unexpectedly imports the full CLI")
			}
			if mode == harnessModeCLI && !strings.Contains(string(mainSource), "github.com/nexssp/flow/cli") {
				t.Fatal("CLI harness does not import the full CLI")
			}

			staged, err := os.ReadFile(filepath.Join(directory, filepath.FromSlash(generated.Files[0].Path)))
			if err != nil {
				t.Fatalf("read staged action source: %v", err)
			}
			if string(staged) != generated.Files[0].Content {
				t.Fatalf("staged action source = %q, want %q", staged, generated.Files[0].Content)
			}
		})
	}
}
