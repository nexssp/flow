package builder

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	goactions "github.com/nexssp/flow/extensions/goactions"
	goactionscodegen "github.com/nexssp/flow/extensions/goactions/codegen"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestGoActionGraphGeneratesIncludedSchemasAndHandlers(t *testing.T) {
	for _, test := range []struct {
		fixture string
		files   []string
		checks  []string
	}{
		{
			fixture: "included_schema_root_handler.nflow",
			files: []string{
				"internal/goactions/modules/root/action_001.go",
				"internal/goactions/modules/include_memory/schemas_gen.go",
			},
			checks: []string{
				"memory.ChatTurn",
				"kernelaction.New(\"go.inspectMemory\"",
			},
		},
		{
			fixture: "included_nested_schema_root_handler.nflow",
			files: []string{
				"internal/goactions/modules/root/action_001.go",
				"internal/goactions/modules/include_memory/schemas_gen.go",
			},
			checks: []string{
				"memory.Profile",
				"type Address struct",
				`json:\"address\"`,
				"kernelaction.New(\"go.inspectProfile\"",
			},
		},
		{
			fixture: "included_action.nflow",
			files: []string{
				"internal/goactions/modules/include_memory/action_001.go",
				"internal/goactions/modules/include_memory/schemas_gen.go",
			},
			checks: []string{
				"ScoreInput",
				"ScoreOutput",
				"kernelaction.New(\"memory.go.score\"",
			},
		},
		{
			fixture: "included_hyphenated_source_alias.nflow",
			files: []string{
				"internal/goactions/modules/include_my_utils/action_001.go",
				"internal/goactions/modules/include_my_utils/schemas_gen.go",
			},
			checks: []string{
				"kernelaction.New(\"my_utils.go.score\"",
			},
		},
		{
			fixture: "included_shadowed_namespace.nflow",
			files: []string{
				"internal/goactions/modules/root/action_001.go",
				"internal/goactions/modules/include_memory/action_001.go",
			},
			checks: []string{
				"kernelaction.New(\"go.echo\"",
			},
		},
	} {
		t.Run(test.fixture, func(t *testing.T) {
			flowPath := filepath.Join("..", "extensions", "goactions", "nflows", test.fixture)
			source, err := os.ReadFile(flowPath)
			if err != nil {
				t.Fatalf("read Go-action fixture: %v", err)
			}
			sources, err := buildSourcesFrom(t.Context(), flowPath, string(source))
			if err != nil {
				t.Fatalf("preprocess Go-action fixture: %v", err)
			}
			generated, err := goActionsForRoot(sources, flowPath)
			if err != nil {
				t.Fatalf("generate Go-action source graph: %v", err)
			}
			files := make(map[string]string, len(generated.Files))
			for _, file := range generated.Files {
				files[file.Path] = file.Content
			}
			for _, expected := range test.files {
				if _, exists := files[expected]; !exists {
					t.Errorf("generated source graph is missing file %q", expected)
				}
			}
			if _, exists := files["internal/goactions/bundle_graph_gen.go"]; !exists {
				t.Fatal("generated Go-action graph is missing its root bundle")
			}
			var content strings.Builder
			for _, file := range generated.Files {
				content.WriteString(file.Content)
				content.WriteByte('\n')
			}
			contents := content.String()
			for _, expected := range test.checks {
				if !strings.Contains(contents, expected) {
					t.Errorf("generated source graph is missing %q", expected)
				}
			}
		})
	}
}

func TestIncludedGoActionMaterializesNamespacedPlaceholder(t *testing.T) {
	flowPath := filepath.Join("..", "extensions", "goactions", "nflows", "included_action.nflow")
	source, err := os.ReadFile(flowPath)
	if err != nil {
		t.Fatalf("read included-action fixture: %v", err)
	}
	sources, err := buildSourcesFrom(t.Context(), flowPath, string(source))
	if err != nil {
		t.Fatalf("preprocess included-action fixture: %v", err)
	}
	absFlowPath, err := filepath.Abs(flowPath)
	if err != nil {
		t.Fatalf("resolve included-action fixture: %v", err)
	}
	var rootMeta map[string]any
	for _, source := range sources {
		if filepath.Clean(source.File) == filepath.Clean(absFlowPath) {
			rootMeta = source.Metadata
			break
		}
	}
	if rootMeta == nil {
		t.Fatalf("root metadata for %q was not observed", absFlowPath)
	}
	resolver, err := compiler.NewDynamicResolver()
	if err != nil {
		t.Fatalf("create dynamic resolver: %v", err)
	}
	if err := goactions.Bundle(nil).Materialize(compiler.MaterializeReq{Ctx: t.Context(), Meta: rootMeta, Resolver: resolver}); err != nil {
		t.Fatalf("materialize included Go action: %v", err)
	}
	if _, exists := resolver.Action("memory.go.score"); !exists {
		t.Fatal("included Go-action placeholder memory.go.score was not materialized")
	}
}

func TestValidateGoActionImportsUsesGeneratedModuleGraph(t *testing.T) {
	goMod := "module nflow-harness\n\ngo 1.27.5\n\nrequire (\n\tgithub.com/nexssp/flow v0.0.0\n\texample.com/known v1.2.3\n)\n"
	allowed := goactionscodegen.Generated{Imports: []goactionscodegen.GoImport{
		{Action: "normalize", Path: "context"},
		{Action: "normalize", Path: "example.com/known/subpkg"},
		{Action: "normalize", Path: "github.com/nexssp/flow/compiler"},
	}}
	if err := validateGoActionImports(allowed, goMod); err != nil {
		t.Fatalf("validateGoActionImports rejected available imports: %v", err)
	}

	missing := goactionscodegen.Generated{Imports: []goactionscodegen.GoImport{{
		Action: "normalize", Path: "example.com/missing/pkg",
		Position: compiler.Position{File: "flow.nflow", Line: 17, Col: 2},
	}}}
	err := validateGoActionImports(missing, goMod)
	position, ok := compiler.PositionOf(err)
	if !ok || position.File != "flow.nflow" || position.Line != 17 || position.Col != 2 {
		t.Fatalf("import error position = %#v (found %t), want flow.nflow:17:2; error: %v", position, ok, err)
	}
	for _, expected := range []string{"example.com/missing/pkg", "not in the generated build module", "@require"} {
		if !strings.Contains(err.Error(), expected) {
			t.Errorf("import error %q does not contain %q", err, expected)
		}
	}
}

func TestGoActionStandaloneBuildModes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping standalone Go-action build integration test in short mode")
	}
	source, err := os.ReadFile(filepath.Join("..", "extensions", "goactions", "nflows", "basic.nflow"))
	if err != nil {
		t.Fatalf("read runnable Go-action fixture: %v", err)
	}
	for _, mode := range []string{"normal", "precompiled"} {
		t.Run(mode, func(t *testing.T) {
			workDir := t.TempDir()
			flowPath := writeGoActionTestSource(t, workDir, source)
			binaryPath := ensureExeSuffix(filepath.Join(workDir, "go-action"))
			buildGoActionTestBinary(t, flowPath, binaryPath, mode == "precompiled")
			cmd := exec.CommandContext(t.Context(), binaryPath, "--json", `{"name":"  Ada   Lovelace ","email":" ADA@Example.COM "}`)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("built executable failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
			}
			var result map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatalf("decode executable output %q: %v", stdout.String(), err)
			}
			if result["name"] != "Ada Lovelace" || result["email"] != "ada@example.com" || result["age"] != float64(21) {
				t.Fatalf("Go action output = %#v", result)
			}

			invalid := exec.CommandContext(t.Context(), binaryPath, "--json", `{"email":"ada@example.com"}`)
			var invalidStderr bytes.Buffer
			invalid.Stderr = &invalidStderr
			if err := invalid.Run(); err == nil {
				t.Fatal("built executable accepted an input missing the required name field")
			}
			if !strings.Contains(invalidStderr.String(), "name") {
				t.Fatalf("required-field error = %q, want a name validation diagnostic", invalidStderr.String())
			}
		})
	}
}

func TestGoActionIncludedSourceGraphExecutesInNormalAndPrecompiledBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping included Go-action graph build integration test in short mode")
	}
	for _, mode := range []struct {
		name        string
		precompiled bool
	}{{name: "normal"}, {name: "precompiled", precompiled: true}} {
		t.Run(mode.name, func(t *testing.T) {
			for _, test := range []struct {
				fixture string
				payload string
				want    []string
			}{
				{fixture: "included_action.nflow", payload: `{"text":"hello"}`, want: []string{`"length"`, `5`}},
				{fixture: "included_schema_root_handler.nflow", payload: `{"text":"hello"}`, want: []string{`"text"`, `"hello"`}},
				{fixture: "included_hyphenated_source_alias.nflow", payload: `{"text":"hello"}`, want: []string{`"length"`, `5`}},
				{fixture: "included_shadowed_namespace.nflow", payload: `{"value":"hello"}`, want: []string{`"value"`, `"hello"`}},
			} {
				t.Run(test.fixture, func(t *testing.T) {
					flowPath := filepath.Join("..", "extensions", "goactions", "nflows", test.fixture)
					binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "included-go-action"))
					buildGoActionTestBinary(t, flowPath, binaryPath, mode.precompiled)
					cmd := exec.CommandContext(t.Context(), binaryPath, "--json", test.payload)
					var stdout, stderr bytes.Buffer
					cmd.Stdout, cmd.Stderr = &stdout, &stderr
					if err := cmd.Run(); err != nil {
						t.Fatalf("included-source executable failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
					}
					for _, expected := range test.want {
						if !strings.Contains(stdout.String(), expected) {
							t.Errorf("included-source output %q does not contain %q", stdout.String(), expected)
						}
					}
				})
			}
		})
	}
}

func TestGoActionInvoiceBuildModesMatchForNestedSliceDefaultsAndValidation(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping invoice Go-action build integration test in short mode")
	}
	source, err := os.ReadFile(filepath.Join("..", "extensions", "goactions", "nflows", "invoice.nflow"))
	if err != nil {
		t.Fatalf("read invoice Go-action fixture: %v", err)
	}
	validPayload := `{"invoice_id":" INV-42 ","lines":[{"sku":"S-1","quantity":2,"unit_price_cents":125,"product":{"name":"premium"}},{"sku":"S-2","product":{}}]}`
	invalidPayload := `{"invoice_id":"INV-42","lines":[{"product":{}}]}`
	for _, mode := range []struct {
		name        string
		precompiled bool
	}{{name: "normal"}, {name: "precompiled", precompiled: true}} {
		t.Run(mode.name, func(t *testing.T) {
			workDir := t.TempDir()
			flowPath := writeGoActionTestSource(t, workDir, source)
			binaryPath := ensureExeSuffix(filepath.Join(workDir, "go-action-invoice"))
			buildGoActionTestBinary(t, flowPath, binaryPath, mode.precompiled)

			run := func(payload string) (map[string]any, string, error) {
				cmd := exec.CommandContext(t.Context(), binaryPath, "--json", payload)
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				runErr := cmd.Run()
				output := stdout.String() + stderr.String()
				if runErr != nil {
					return nil, output, runErr
				}
				var result map[string]any
				if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
					return nil, output, err
				}
				return result, output, nil
			}

			result, output, err := run(validPayload)
			if err != nil {
				t.Fatalf("built invoice executable failed: %v\noutput:\n%s", err, output)
			}
			want := map[string]any{
				"invoice_id": "INV-42",
				"lines": []any{
					map[string]any{"sku": "S-1", "quantity": float64(2), "unit_price_cents": float64(125), "product": map[string]any{"name": "premium"}},
					map[string]any{"sku": "S-2", "quantity": float64(1), "unit_price_cents": float64(100), "product": map[string]any{"name": "standard"}},
				},
				"total_cents": float64(350),
			}
			if !reflect.DeepEqual(result, want) {
				t.Fatalf("invoice executable output = %#v, want %#v", result, want)
			}

			_, output, err = run(invalidPayload)
			if err == nil || !strings.Contains(output, "sku") {
				t.Fatalf("invalid invoice executable error = %v, output=%q; want actionable sku diagnostic", err, output)
			}
		})
	}
}

func TestGoActionIncludedNestedSchemaExecutesInNormalAndPrecompiledBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping included nested-schema Go-action build integration test in short mode")
	}
	flowPath := filepath.Join("..", "extensions", "goactions", "nflows", "included_nested_schema_root_handler.nflow")
	for _, mode := range []struct {
		name        string
		precompiled bool
	}{{name: "normal"}, {name: "precompiled", precompiled: true}} {
		t.Run(mode.name, func(t *testing.T) {
			binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "included-nested-schema-go-action"))
			buildGoActionTestBinary(t, flowPath, binaryPath, mode.precompiled)

			cmd := exec.CommandContext(t.Context(), binaryPath, "--json", `{"name":"Ada","address":{"city":"Gdansk"}}`)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("included nested-schema executable failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
			}
			var result struct {
				Name    string `json:"name"`
				Address struct {
					City string `json:"city"`
				} `json:"address"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatalf("decode included nested-schema output %q: %v", stdout.String(), err)
			}
			if result.Name != "Ada" || result.Address.City != "Gdansk" {
				t.Fatalf("included nested-schema output = %#v, want Ada at Gdansk", result)
			}
		})
	}
}

func TestGoActionRootSchemaFieldCanReferenceDirectIncludeInNormalBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping direct-include Go-action build integration test in short mode")
	}
	flowPath := filepath.Join("..", "extensions", "goactions", "nflows", "included_schema_field_reference.nflow")
	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "direct-include-schema-go-action"))
	buildGoActionTestBinary(t, flowPath, binaryPath, false)

	cmd := exec.CommandContext(t.Context(), binaryPath, "--json", `{"profile":{"name":"Ada","address":{"city":"Gdansk"}}}`)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("direct-include schema executable failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	var result struct {
		City string `json:"city"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode direct-include schema output %q: %v", stdout.String(), err)
	}
	if result.City != "Gdansk" {
		t.Fatalf("direct-include schema output = %#v, want Gdansk", result)
	}
}

func TestGoActionRejectsMultiHopSchemaTypeAtSourcePosition(t *testing.T) {
	flowPath := filepath.Join("..", "extensions", "goactions", "nflows", "multihop_schema_type_rejects.nflow")
	source, err := os.ReadFile(flowPath)
	if err != nil {
		t.Fatalf("read multi-hop schema fixture: %v", err)
	}
	sources, err := buildSourcesFrom(t.Context(), flowPath, string(source))
	if err != nil {
		t.Fatalf("preprocess multi-hop schema fixture: %v", err)
	}
	if _, err := goActionsForRoot(sources, flowPath); err == nil || !strings.Contains(err.Error(), `multi-hop qualified @schema type "relay.memory.Profile"`) || !strings.Contains(err.Error(), "include the schema's module directly") {
		t.Fatalf("Go-action graph error = %v, want actionable multi-hop schema diagnostic", err)
	} else {
		position, ok := compiler.PositionOf(err)
		functionLine := "func InspectProfile(ctx context.Context, input relay.memory.Profile) (relay.memory.Profile, error) {"
		want := bytes.Index(source, []byte(functionLine))
		if want < 0 {
			t.Fatal("multi-hop fixture handler signature was not found")
		}
		wantColumn := strings.Index(functionLine, "relay.memory.Profile") + 1
		wantLine := strings.Count(string(source)[:want], "\n") + 1
		if !ok || filepath.Base(position.File) != filepath.Base(flowPath) || position.Line != wantLine || position.Col != wantColumn {
			t.Fatalf("multi-hop schema position = %#v (found %t), want %s:%d:%d; error: %v", position, ok, filepath.Base(flowPath), wantLine, wantColumn, err)
		}
	}
}

func TestGoActionIncludeSchemaAliasCollisionIsDisambiguated(t *testing.T) {
	flowPath := filepath.Join("..", "extensions", "goactions", "nflows", "included_schema_alias_collision.nflow")
	source, err := os.ReadFile(flowPath)
	if err != nil {
		t.Fatalf("read include/schema collision fixture: %v", err)
	}
	sources, err := buildSourcesFrom(t.Context(), flowPath, string(source))
	if err != nil {
		t.Fatalf("preprocess include/schema collision fixture: %v", err)
	}
	generated, err := goActionsForRoot(sources, flowPath)
	if err != nil {
		t.Fatalf("Go-action graph error = %v, want disambiguated include/schema generation", err)
	}
	var contents strings.Builder
	for _, file := range generated.Files {
		contents.WriteString(file.Content)
		contents.WriteByte('\n')
	}
	for _, want := range []string{
		"type memory__flow struct",
		"Local  memory__flow",
		"Remote memory.ScoreInput",
	} {
		if !strings.Contains(contents.String(), want) {
			t.Fatalf("generated Go-action source lacks %q:\n%s", want, contents.String())
		}
	}
}

func TestGoActionRejectsNonGoIncludeNamespaceOnlyWhenUsedAsSchemaImport(t *testing.T) {
	for _, test := range []struct {
		fixture   string
		namespace string
	}{
		{fixture: "included_hyphenated_default_rejects.nflow", namespace: "my-utils"},
		{fixture: "included_keyword_alias_rejects.nflow", namespace: "type"},
	} {
		t.Run(test.fixture, func(t *testing.T) {
			flowPath := filepath.Join("..", "extensions", "goactions", "nflows", test.fixture)
			source, err := os.ReadFile(flowPath)
			if err != nil {
				t.Fatalf("read include schema fixture: %v", err)
			}
			sources, err := buildSourcesFrom(t.Context(), flowPath, string(source))
			if err != nil {
				t.Fatalf("preprocess include schema fixture: %v", err)
			}
			_, err = goActionsForRoot(sources, flowPath)
			wantMessage := `references include namespace "` + test.namespace + `", which cannot be used as a Go import alias`
			if err == nil || !strings.Contains(err.Error(), wantMessage) || !strings.Contains(err.Error(), "AS my_utils") {
				t.Fatalf("Go-action graph error = %v, want actionable Go-only namespace diagnostic", err)
			}
			position, ok := compiler.PositionOf(err)
			if !ok || filepath.Base(position.File) != filepath.Base(flowPath) || position.Line != 4 {
				t.Fatalf("include schema error position = %#v (found %t), want %s:4", position, ok, filepath.Base(flowPath))
			}
		})
	}
}

func TestGoActionIncludedPipelineDiamondExecutesInNormalBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping included-pipeline Go-action build integration test in short mode")
	}
	flowPath := filepath.Join("..", "extensions", "goactions", "nflows", "included_pipeline_diamond.nflow")
	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "included-pipeline-go-action"))
	buildGoActionTestBinary(t, flowPath, binaryPath, false)

	cmd := exec.CommandContext(t.Context(), binaryPath, "--json", `{"text":"hello"}`)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("included-pipeline executable failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	var result map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode included-pipeline output %q: %v", stdout.String(), err)
	}
	want := map[string]any{
		"included_left":        map[string]any{"length": float64(5)},
		"included_left_direct": map[string]any{"length": float64(5)},
		"included_right":       map[string]any{"length": float64(5)},
		"root":                 map[string]any{"length": float64(105)},
	}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("included-pipeline output = %#v, want %#v", result, want)
	}
}

func TestGoActionDurationStringInput(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping standalone Go-action duration test in short mode")
	}
	source, err := os.ReadFile(filepath.Join("..", "extensions", "goactions", "nflows", "duration.nflow"))
	if err != nil {
		t.Fatalf("read duration Go-action fixture: %v", err)
	}
	for _, mode := range []string{"normal", "precompiled"} {
		t.Run(mode, func(t *testing.T) {
			workDir := t.TempDir()
			flowPath := writeGoActionTestSource(t, workDir, source)
			binaryPath := ensureExeSuffix(filepath.Join(workDir, "go-action-duration"))
			buildGoActionTestBinary(t, flowPath, binaryPath, mode == "precompiled")

			cmd := exec.CommandContext(t.Context(), binaryPath, "--json", `{"timeout":"5s"}`)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("built duration executable failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
			}
			var result map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatalf("decode duration output %q: %v", stdout.String(), err)
			}
			if result["timeout"] != float64(5_000_000_000) {
				t.Fatalf("Go-action duration output = %#v, want 5s in nanoseconds", result)
			}
		})
	}
}

func TestGoActionStructOutputDynamicIfInNormalAndPrecompiledBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping standalone Go-action struct-if build integration test in short mode")
	}
	flowPath := filepath.Join("..", "extensions", "goactions", "nflows", "precompiled_struct_if.nflow")
	for _, mode := range []struct {
		name        string
		precompiled bool
	}{{name: "normal"}, {name: "precompiled", precompiled: true}} {
		t.Run(mode.name, func(t *testing.T) {
			binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "struct-if"))
			buildGoActionTestBinary(t, flowPath, binaryPath, mode.precompiled)
			for _, test := range []struct {
				payload string
				want    string
			}{
				{payload: `{"value":"yes"}`, want: `accepted`},
				{payload: `{"value":"no"}`, want: `rejected`},
			} {
				cmd := exec.CommandContext(t.Context(), binaryPath, "--json", test.payload)
				var stdout, stderr bytes.Buffer
				cmd.Stdout = &stdout
				cmd.Stderr = &stderr
				if err := cmd.Run(); err != nil {
					t.Fatalf("built executable failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
				}
				if got := strings.TrimSpace(stdout.String()); got != test.want {
					t.Fatalf("built executable output = %q, want %q", got, test.want)
				}
			}
		})
	}
}

func TestGoActionTypedShapesNormalBuildAndFailures(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping standalone Go-action typed-shape normal-build test in short mode")
	}
	source, err := os.ReadFile(filepath.Join("..", "extensions", "goactions", "nflows", "typed_shapes.nflow"))
	if err != nil {
		t.Fatalf("read typed-shape Go-action fixture: %v", err)
	}
	validPayload := `{"name":"  Ada   Lovelace ","enabled":true,"count":7,"ratio":1.75,"tags":[" Red ","BLUE "],"address":{"city":" Gdansk "},"items":[{"sku":" Widget ","quantity":2,"unit_price_cents":1250},{"sku":" Cable ","quantity":3,"unit_price_cents":400}],"timeout":"3s","status":"ready","optional_count":4,"metadata":{"active":true,"rank":2}}`
	item := `{"sku":"Widget","quantity":1,"unit_price_cents":9007199254740991}`
	accumulatedItems := strings.TrimSuffix(strings.Repeat(item+",", 1025), ",")
	accumulatedOverflowPayload := `{"name":"Ada","address":{"city":"Gdansk"},"items":[` + accumulatedItems + `],"status":"ready"}`
	if runtime.GOOS == "windows" {
		// Windows caps a process command line at 32K characters. Use the same
		// accumulated-overflow path with two safe-integer line items on Windows.
		accumulatedOverflowPayload = `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"sku":"Widget","quantity":65535,"unit_price_cents":140737488355328},{"sku":"Widget","quantity":1,"unit_price_cents":140737488355328}],"status":"ready"}`
	}
	failures := []struct {
		name, payload, wantError string
	}{
		{
			name:      "handler-error",
			payload:   `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"sku":"Widget","quantity":1,"unit_price_cents":100}],"status":"ready","reject":true}`,
			wantError: "normalizeProfile: request rejected by input flag",
		},
		{
			name:      "output-validation",
			payload:   `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"sku":"Widget","quantity":1,"unit_price_cents":100}],"status":"ready","invalid_output":true}`,
			wantError: `field "display_name" is required`,
		},
		{
			name:      "input-status-validation",
			payload:   `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"sku":"Widget","quantity":1,"unit_price_cents":100}],"status":"unknown"}`,
			wantError: "status",
		},
		{name: "missing-items", payload: `{"name":"Ada","address":{"city":"Gdansk"},"status":"ready"}`, wantError: "items"},
		{name: "empty-items", payload: `{"name":"Ada","address":{"city":"Gdansk"},"items":[],"status":"ready"}`, wantError: "items"},
		{name: "missing-sku", payload: `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"quantity":1,"unit_price_cents":100}],"status":"ready"}`, wantError: "sku"},
		{name: "zero-quantity", payload: `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"sku":"Widget","quantity":0,"unit_price_cents":100}],"status":"ready"}`, wantError: "quantity"},
		{name: "negative-price", payload: `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"sku":"Widget","quantity":1,"unit_price_cents":-1}],"status":"ready"}`, wantError: "unit_price_cents"},
		{name: "line-total-overflow", payload: `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"sku":"Widget","quantity":65535,"unit_price_cents":140739635871745}],"status":"ready"}`, wantError: "line total overflows int64"},
		{name: "accumulated-total-overflow", payload: accumulatedOverflowPayload, wantError: "accumulated total overflows int64"},
	}

	t.Run("normal", func(t *testing.T) {
		workDir := t.TempDir()
		flowPath := writeGoActionTestSource(t, workDir, source)
		binaryPath := ensureExeSuffix(filepath.Join(workDir, "go-action-typed-shapes"))
		buildGoActionTestBinary(t, flowPath, binaryPath, false)

		run := func(payload string) (map[string]any, string, error) {
			cmd := exec.CommandContext(t.Context(), binaryPath, "--json", payload)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			runErr := cmd.Run()
			output := stdout.String() + stderr.String()
			if runErr != nil {
				return nil, output, runErr
			}
			var result map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				return nil, output, err
			}
			return result, output, nil
		}

		result, output, err := run(validPayload)
		if err != nil {
			t.Fatalf("built typed-shape executable failed: %v\noutput:\n%s", err, output)
		}
		want := map[string]any{
			"display_name":   "Ada Lovelace",
			"enabled":        true,
			"count":          float64(8),
			"ratio":          float64(3.5),
			"tags":           []any{"red", "blue"},
			"city":           "Gdansk",
			"item_skus":      []any{"widget", "cable"},
			"total_cents":    float64(3700),
			"timeout":        float64(3_000_000_000),
			"status":         "ready",
			"optional_count": float64(4),
			"metadata":       map[string]any{"active": true, "rank": float64(2)},
		}
		if !reflect.DeepEqual(result, want) {
			t.Fatalf("typed Go-action output = %#v", result)
		}

		for _, test := range failures {
			t.Run(test.name, func(t *testing.T) {
				_, output, err := run(test.payload)
				if err == nil {
					t.Fatalf("built executable accepted invalid case %q; output: %s", test.name, output)
				}
				if !strings.Contains(output, test.wantError) {
					t.Fatalf("error output %q does not contain %q", output, test.wantError)
				}
			})
		}
	})
}

func TestGoActionTypedShapesPrecompiledBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping standalone Go-action typed-shape precompiled test in short mode")
	}
	source, err := os.ReadFile(filepath.Join("..", "extensions", "goactions", "nflows", "typed_shapes.nflow"))
	if err != nil {
		t.Fatalf("read typed-shape Go-action fixture: %v", err)
	}
	workDir := t.TempDir()
	flowPath := writeGoActionTestSource(t, workDir, source)
	binaryPath := ensureExeSuffix(filepath.Join(workDir, "go-action-typed-shapes-precompiled"))
	buildGoActionTestBinary(t, flowPath, binaryPath, true)

	payload := `{"name":"  Ada   Lovelace ","enabled":true,"count":7,"ratio":1.75,"tags":[" Red ","BLUE "],"address":{"city":" Gdansk "},"items":[{"sku":" Widget ","quantity":2,"unit_price_cents":1250},{"sku":" Cable ","quantity":3,"unit_price_cents":400}],"timeout":"3s","status":"ready","optional_count":4,"metadata":{"active":true,"rank":2}}`
	cmd := exec.CommandContext(t.Context(), binaryPath, "--json", payload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("built precompiled typed-shape executable failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	var result map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode precompiled typed-shape output %q: %v", stdout.String(), err)
	}
	want := map[string]any{
		"display_name":   "Ada Lovelace",
		"enabled":        true,
		"count":          float64(8),
		"ratio":          float64(3.5),
		"tags":           []any{"red", "blue"},
		"city":           "Gdansk",
		"item_skus":      []any{"widget", "cable"},
		"total_cents":    float64(3700),
		"timeout":        float64(3_000_000_000),
		"status":         "ready",
		"optional_count": float64(4),
		"metadata":       map[string]any{"active": true, "rank": float64(2)},
	}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("precompiled typed Go-action output = %#v, want %#v", result, want)
	}
}

func writeGoActionTestSource(t *testing.T, dir string, source []byte) string {
	t.Helper()
	flowFile, err := os.CreateTemp(dir, "go-action-*.nflow")
	if err != nil {
		t.Fatalf("create temporary Go-action fixture: %v", err)
	}
	if _, err := flowFile.Write(source); err != nil {
		_ = flowFile.Close()
		t.Fatalf("write temporary Go-action fixture: %v", err)
	}
	if err := flowFile.Close(); err != nil {
		t.Fatalf("close temporary Go-action fixture: %v", err)
	}
	return flowFile.Name()
}

func buildGoActionTestBinary(t *testing.T, flowPath, binaryPath string, precompiled bool) {
	t.Helper()
	args := []string{flowPath, "-o", binaryPath}
	if !precompiled {
		args = append(args, "--embedded")
		if code := runBuild(args); code != 0 {
			t.Fatalf("nflow build returned %d", code)
		}
		return
	}
	args = append(args, "--precompiled")
	compile := func(ctx context.Context, source, name string) (runner.Compilation, error) {
		cfg, err := runner.BuildConfig(native.Bundles())
		if err != nil {
			return runner.Compilation{}, err
		}
		prepared, err := runner.Preflight(ctx, cfg, source, name)
		if err != nil {
			return runner.Compilation{}, err
		}
		return runner.CompilePreparedForPrecompiledBuild(ctx, cfg, prepared)
	}
	if code := RunBuildWithCompiler(t.Context(), args, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled nflow build returned %d", code)
	}
}
