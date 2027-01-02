package compiler

import "testing"

func TestPreparedSourceMetadataClonesSourceLineOrigins(t *testing.T) {
	prepared := &PreparedSource{meta: map[string]any{
		sourceLinesKey: []SourceLine{{Origins: []Position{{File: "source.nflow", Line: 1}}}},
	}}

	first := prepared.Metadata()
	lines, ok := first[sourceLinesKey].([]SourceLine)
	if !ok {
		t.Fatalf("source-line metadata type = %T, want []SourceLine", first[sourceLinesKey])
	}
	lines[0].Origins[0].File = "changed.nflow"

	second := prepared.Metadata()
	secondLines, ok := second[sourceLinesKey].([]SourceLine)
	if !ok {
		t.Fatalf("source-line metadata type on second call = %T, want []SourceLine", second[sourceLinesKey])
	}
	if got := secondLines[0].Origins[0].File; got != "source.nflow" {
		t.Fatalf("source-line origin after snapshot mutation = %q, want source.nflow", got)
	}
}

func TestPreparedSourceMetadataClonesSourceScopeContainers(t *testing.T) {
	original := &sourceScope{
		declarations: map[string]Position{"schema\x00original": {File: "source.nflow", Line: 1}},
		imports:      []SourceImport{{Namespace: "original"}},
		pipelineSignatures: []PipelineSignature{{
			Name: "pipeline.original", Input: PipelineSchemaSelection{Name: "Request"},
		}},
		index: SourceIndex{
			Declarations: []SourceDeclaration{{Kind: "schema", Name: "original"}},
			References:   []SourceReference{{Kind: "identifier", Name: "original"}},
			Blocks:       []SourceBlock{{Kind: "schema"}},
			Imports:      []SourceImport{{Namespace: "original-index"}},
			Tokens:       []SourceToken{{Text: "original-token"}},
		},
	}
	prepared := &PreparedSource{meta: map[string]any{sourceScopeKey: original}}

	first := prepared.Metadata()
	copied, ok := first[sourceScopeKey].(*sourceScope)
	if !ok {
		t.Fatalf("source-scope metadata type = %T, want *sourceScope", first[sourceScopeKey])
	}
	if copied == original {
		t.Fatal("source-scope pointer was shared with the prepared source")
	}
	copied.declarations["schema\x00original"] = Position{File: "changed.nflow", Line: 2}
	copied.imports[0].Namespace = "changed"
	copied.index.Declarations[0].Name = "changed"
	copied.index.References[0].Name = "changed"
	copied.index.Blocks[0].Kind = "changed"
	copied.pipelineSignatures[0].Input.Name = "changed"
	copied.index.Imports[0].Namespace = "changed"
	copied.index.Tokens[0].Text = "changed"

	second := prepared.Metadata()
	secondScope, ok := second[sourceScopeKey].(*sourceScope)
	if !ok {
		t.Fatalf("source-scope metadata type on second call = %T, want *sourceScope", second[sourceScopeKey])
	}
	if got := secondScope.declarations["schema\x00original"].File; got != "source.nflow" {
		t.Fatalf("source-scope declaration after snapshot mutation = %q, want source.nflow", got)
	}
	if got := secondScope.imports[0].Namespace; got != "original" {
		t.Fatalf("source-scope import after snapshot mutation = %q, want original", got)
	}
	if got := secondScope.index.Declarations[0].Name; got != "original" {
		t.Fatalf("source-index declaration after snapshot mutation = %q, want original", got)
	}
	if got := secondScope.index.References[0].Name; got != "original" {
		t.Fatalf("source-index reference after snapshot mutation = %q, want original", got)
	}
	if got := secondScope.index.Blocks[0].Kind; got != "schema" {
		t.Fatalf("source-index block after snapshot mutation = %q, want schema", got)
	}
	if got := secondScope.pipelineSignatures[0].Input.Name; got != "Request" {
		t.Fatalf("pipeline signature after snapshot mutation = %q, want Request", got)
	}
	if got := secondScope.index.Imports[0].Namespace; got != "original-index" {
		t.Fatalf("source-index import after snapshot mutation = %q, want original-index", got)
	}
	if got := secondScope.index.Tokens[0].Text; got != "original-token" {
		t.Fatalf("source-index token after snapshot mutation = %q, want original-token", got)
	}
}

func TestPreparedSourceMetadataClonesDirectiveContainers(t *testing.T) {
	prepared := &PreparedSource{meta: map[string]any{
		"constants":                      map[string]string{"a": "1"},
		"hooks":                          []string{"h1"},
		"pipeline_modifiers":             map[string][]string{"p": {"m1"}},
		"pipeline_modifier_quoted":       map[string][]bool{"p": {true}},
		"pipeline_declaration_positions": map[string]Position{"p": {File: "source.nflow", Line: 3}},
		"pipeline_modifier_sources":      []ModifierSource{{Kind: "m1"}},
	}}
	first := prepared.Metadata()
	constants, ok := first["constants"].(map[string]string)
	if !ok {
		t.Fatalf("constants type = %T, want map[string]string", first["constants"])
	}
	constants["a"] = "changed"
	hooks, ok := first["hooks"].([]string)
	if !ok {
		t.Fatalf("hooks type = %T, want []string", first["hooks"])
	}
	hooks[0] = "changed"
	pipelineMods, ok := first["pipeline_modifiers"].(map[string][]string)
	if !ok {
		t.Fatalf("pipeline_modifiers type = %T, want map[string][]string", first["pipeline_modifiers"])
	}
	pipelineMods["p"][0] = "changed"
	quoted, ok := first["pipeline_modifier_quoted"].(map[string][]bool)
	if !ok {
		t.Fatalf("pipeline_modifier_quoted type = %T, want map[string][]bool", first["pipeline_modifier_quoted"])
	}
	quoted["p"][0] = false
	positions, ok := first["pipeline_declaration_positions"].(map[string]Position)
	if !ok {
		t.Fatalf("pipeline_declaration_positions type = %T, want map[string]Position", first["pipeline_declaration_positions"])
	}
	positions["p"] = Position{File: "changed.nflow"}
	sources, ok := first["pipeline_modifier_sources"].([]ModifierSource)
	if !ok {
		t.Fatalf("pipeline_modifier_sources type = %T, want []ModifierSource", first["pipeline_modifier_sources"])
	}
	sources[0].Kind = "changed"

	second := prepared.Metadata()
	secondConstants, ok := second["constants"].(map[string]string)
	if !ok {
		t.Fatalf("second constants type = %T, want map[string]string", second["constants"])
	}
	if got := secondConstants["a"]; got != "1" {
		t.Fatalf("constants after snapshot mutation = %q, want 1", got)
	}
	secondHooks, ok := second["hooks"].([]string)
	if !ok {
		t.Fatalf("second hooks type = %T, want []string", second["hooks"])
	}
	if got := secondHooks[0]; got != "h1" {
		t.Fatalf("hooks after snapshot mutation = %q, want h1", got)
	}
	secondMods, ok := second["pipeline_modifiers"].(map[string][]string)
	if !ok {
		t.Fatalf("second pipeline_modifiers type = %T, want map[string][]string", second["pipeline_modifiers"])
	}
	if got := secondMods["p"][0]; got != "m1" {
		t.Fatalf("pipeline_modifiers after snapshot mutation = %q, want m1", got)
	}
	secondQuoted, ok := second["pipeline_modifier_quoted"].(map[string][]bool)
	if !ok {
		t.Fatalf("second pipeline_modifier_quoted type = %T, want map[string][]bool", second["pipeline_modifier_quoted"])
	}
	if got := secondQuoted["p"][0]; !got {
		t.Fatalf("pipeline_modifier_quoted after snapshot mutation = %v, want true", got)
	}
	secondPositions, ok := second["pipeline_declaration_positions"].(map[string]Position)
	if !ok {
		t.Fatalf("second pipeline_declaration_positions type = %T, want map[string]Position", second["pipeline_declaration_positions"])
	}
	if got := secondPositions["p"]; got.File != "source.nflow" {
		t.Fatalf("pipeline_declaration_positions after snapshot mutation = %v, want source.nflow", got)
	}
	secondSources, ok := second["pipeline_modifier_sources"].([]ModifierSource)
	if !ok {
		t.Fatalf("second pipeline_modifier_sources type = %T, want []ModifierSource", second["pipeline_modifier_sources"])
	}
	if got := secondSources[0].Kind; got != "m1" {
		t.Fatalf("pipeline_modifier_sources after snapshot mutation = %q, want m1", got)
	}
}
