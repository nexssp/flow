package codegen_test

import (
	"context"
	"go/parser"
	"go/token"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/goactions"
	"github.com/nexssp/flow/extensions/goactions/codegen"
	"github.com/nexssp/flow/extensions/schema"
)

func captureGoAction(meta map[string]any, lines ...string) error {
	_, err := goactions.Directive.Handler(context.Background(), compiler.DirectiveReq{
		Lines: lines,
		Out:   meta,
		File:  "actions.nflow",
	})
	return err
}

func addUserSchema(t *testing.T, meta map[string]any) {
	t.Helper()
	_, err := schema.Directive.Handler(context.Background(), compiler.DirectiveReq{
		Lines: []string{
			"@schema User {",
			"Name string `json:\"name\" validate:\"required\"`",
			"Age int `json:\"age\" default:\"21\"`",
			"email string",
			"}",
		},
		Out:  meta,
		File: "actions.nflow",
	})
	if err != nil {
		t.Fatal(err)
	}
}

func generatedContents(files []codegen.File) string {
	var contents strings.Builder
	for _, file := range files {
		contents.WriteString(file.Content)
		contents.WriteByte('\n')
	}
	return contents.String()
}

func TestDirectiveCapturesGoActionBlock(t *testing.T) {
	meta := make(map[string]any)
	result, err := goactions.Directive.Handler(context.Background(), compiler.DirectiveReq{
		Lines: []string{
			"@go  action normalizeUser # trim names",
			"import (\"context\"; \"strings\")",
			"func NormalizeUser(ctx context.Context, input User) (User, error) { input.Name = strings.TrimSpace(input.Name); return input, nil }",
			"@end",
		},
		Out:  meta,
		File: "actions.nflow",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Next != 4 || len(result.BlankLines) != 4 {
		t.Fatalf("directive result = %#v; want block consumed and blanked", result)
	}
	actions := goactions.ActionsFromMeta(meta)
	if len(actions) != 1 || actions[0].Name != "normalizeUser" || actions[0].Function != "NormalizeUser" {
		t.Fatalf("captured actions = %#v", actions)
	}
}

func TestDirectiveRejectsMalformedMissingAndDuplicateDeclarations(t *testing.T) {
	for _, test := range []struct {
		name  string
		lines []string
		want  string
	}{
		{name: "invalid name", lines: []string{"@go action _", "@end"}, want: "invalid action name"},
		{name: "missing end", lines: []string{"@go action normalizeUser", `import "context"`}, want: "missing @end"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := goactions.Directive.Handler(context.Background(), compiler.DirectiveReq{
				Lines: test.lines, Out: make(map[string]any), File: "actions.nflow",
			})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("directive error = %v, want %q", err, test.want)
			}
			if _, ok := compiler.PositionOf(err); !ok {
				t.Fatalf("directive error has no source position: %v", err)
			}
		})
	}

	meta := make(map[string]any)
	for index := range 2 {
		err := captureGoAction(meta,
			"@go action normalizeUser",
			"import \"context\"",
			"func NormalizeUser(ctx context.Context, input User) (User, error) { return input, nil }",
			"@end",
		)
		if index == 0 && err != nil {
			t.Fatal(err)
		}
		if index == 1 && (err == nil || !strings.Contains(err.Error(), "duplicate declaration")) {
			t.Fatalf("duplicate declaration error = %v", err)
		}
	}
}

func TestParseAndValidateReportsLaterActionSourcePosition(t *testing.T) {
	meta := make(map[string]any)
	addUserSchema(t, meta)
	lines := []string{
		"@go action first",
		`import "context"`,
		"func First(ctx context.Context, input User) (User, error) { return input, nil }",
		"@end",
		"",
		"@go action second",
		`import "context"`,
		"func Second(ctx context.Context, input Missing) (User, error) { return User{}, nil }",
		"@end",
	}
	for _, index := range []int{0, 5} {
		if _, err := goactions.Directive.Handler(context.Background(), compiler.DirectiveReq{
			Lines: lines, I: index, Out: meta, File: "actions.nflow",
		}); err != nil {
			t.Fatal(err)
		}
	}
	_, err := codegen.ParseAndValidate(meta)
	if err == nil || !strings.Contains(err.Error(), `input type "Missing"`) {
		t.Fatalf("ParseAndValidate error = %v, want missing input schema diagnostic", err)
	}
	position, ok := compiler.PositionOf(err)
	if !ok || position.File != "actions.nflow" || position.Line != 8 {
		t.Fatalf("later action position = %#v (found %t), want actions.nflow:8; error: %v", position, ok, err)
	}
}

func TestGenerateDerivesSchemaTypesAndEmitsBothBuildBundles(t *testing.T) {
	meta := make(map[string]any)
	addUserSchema(t, meta)
	if err := captureGoAction(meta,
		"@go action normalizeUser",
		"import (\"context\"; \"strings\")",
		"func NormalizeUser(ctx context.Context, input User) (User, error) { input.Name = strings.TrimSpace(input.Name); return input, nil }",
		"@end",
	); err != nil {
		t.Fatal(err)
	}
	generated, err := codegen.Generate(meta, "actions.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if len(generated.Files) != 3 {
		t.Fatalf("generated files = %d; want schema, action, and bundle glue", len(generated.Files))
	}
	for _, file := range generated.Files {
		if !strings.HasPrefix(file.Path, "internal/goactions/") {
			t.Errorf("generated path %q is outside internal/goactions", file.Path)
		}
		if _, err := parser.ParseFile(token.NewFileSet(), file.Path, file.Content, parser.AllErrors); err != nil {
			t.Fatalf("generated source %s is not valid Go: %v\n%s", file.Path, err, file.Content)
		}
	}
	contents := generatedContents(generated.Files)
	for _, expected := range []string{
		"type User struct",
		"Age   int",
		"Email string",
		`json:\"email\"`,
		`json:\"name\"`,
		"func NormalizeUser(ctx context.Context, input User) (User, error)",
		"func Bundle() flowcompiler.Bundle",
		"func RuntimeBundle() flowcompiler.RuntimeBundle",
		"kernelaction.New(\"go.normalizeUser\"",
		"type _flowActionBoundary struct",
		"ReqPayload() any",
		"NormalizeInputObject(boundary.input, request)",
		"ApplyDefaultsAndValidate(ctx, boundary.input, values)",
		"ApplyJSONDefaults",
	} {
		if !strings.Contains(contents, expected) {
			t.Errorf("generated source missing %q:\n%s", expected, contents)
		}
	}
}

func TestGenerateRejectsHandlersWithoutSchemaTypes(t *testing.T) {
	meta := make(map[string]any)
	if err := captureGoAction(meta,
		"@go action invalid",
		"import \"context\"",
		"func Invalid(ctx context.Context, input map[string]any) (map[string]any, error) { return input, nil }",
		"@end",
	); err != nil {
		t.Fatal(err)
	}
	if _, err := codegen.Generate(meta, "actions.nflow"); err == nil || !strings.Contains(err.Error(), "named @schema type") {
		t.Fatalf("Generate error = %v; want a typed @schema handler error", err)
	}
}

func TestGenerateRejectsDuplicateHandlerNames(t *testing.T) {
	meta := make(map[string]any)
	addUserSchema(t, meta)
	for _, name := range []string{"normalize", "Normalize"} {
		if err := captureGoAction(meta,
			"@go action "+name,
			"import \"context\"",
			"func Normalize(ctx context.Context, input User) (User, error) { return input, nil }",
			"@end",
		); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := codegen.Generate(meta, "actions.nflow"); err == nil || !strings.Contains(err.Error(), "conflicts with another generated declaration") {
		t.Fatalf("Generate error = %v; want duplicate handler-name error", err)
	}
}

func TestGenerateRejectsConflictingImportAliases(t *testing.T) {
	meta := make(map[string]any)
	addUserSchema(t, meta)
	if err := captureGoAction(meta,
		"@go action example",
		"import (ctx \"context\"; shared \"strings\"; shared \"strconv\")",
		"func Example(ctx ctx.Context, input User) (User, error) { return input, nil }",
		"@end",
	); err != nil {
		t.Fatal(err)
	}
	if _, err := codegen.Generate(meta, "actions.nflow"); err == nil || !strings.Contains(err.Error(), "same alias") {
		t.Fatalf("Generate error = %v; want conflicting import alias error", err)
	}
}

func TestGenerateKeepsActionImportsIsolated(t *testing.T) {
	meta := make(map[string]any)
	addUserSchema(t, meta)
	for _, action := range []struct {
		name string
		body string
	}{
		{name: "normalize", body: "import (\"context\"; \"strings\")\nfunc Normalize(ctx context.Context, input User) (User, error) { input.Name = strings.TrimSpace(input.Name); return input, nil }"},
		{name: "formatAge", body: "import (\"context\"; \"strconv\")\nfunc FormatAge(ctx context.Context, input User) (User, error) { input.Name = strconv.Itoa(input.Age); return input, nil }"},
	} {
		if err := captureGoAction(meta, append([]string{"@go action " + action.name}, append(strings.Split(action.body, "\n"), "@end")...)...); err != nil {
			t.Fatal(err)
		}
	}
	generated, err := codegen.Generate(meta, "actions.nflow")
	if err != nil {
		t.Fatal(err)
	}
	var actionFiles []codegen.File
	for _, file := range generated.Files {
		if strings.HasPrefix(file.Path, "internal/goactions/action_") {
			actionFiles = append(actionFiles, file)
		}
	}
	if len(actionFiles) != 2 {
		t.Fatalf("action files = %d; want one per action", len(actionFiles))
	}
	if !strings.Contains(actionFiles[0].Content, `"strings"`) || strings.Contains(actionFiles[0].Content, `"strconv"`) {
		t.Errorf("first action imports leaked: %s", actionFiles[0].Content)
	}
	if !strings.Contains(actionFiles[1].Content, `"strconv"`) || strings.Contains(actionFiles[1].Content, `"strings"`) {
		t.Errorf("second action imports leaked: %s", actionFiles[1].Content)
	}
}

func TestMaskSourcePreservesOffsetsAndIgnoresEndInsideRawStrings(t *testing.T) {
	source := "before\n@go  action x # note\nfunc X() {\n\tvalue := `text\n@end\nmore`\n\t_ = value\n}\n@end\nafter\n"
	masked := goactions.MaskSource(source)
	if len(masked) != len(source) || strings.Count(masked, "\n") != strings.Count(source, "\n") {
		t.Fatal("MaskSource changed source offsets or line count")
	}
	if strings.Contains(masked, "func X") || !strings.Contains(masked, "before") || !strings.Contains(masked, "after") {
		t.Fatalf("unexpected masked source: %q", masked)
	}
}

func TestParseHeaderWhitespaceCommentsAndInvalidActionNames(t *testing.T) {
	if _, err := modelParseHeaderForTest("@go\taction\tnormalizeUser # comment"); err != nil {
		t.Fatalf("ParseHeader rejected valid header: %v", err)
	}
	for _, header := range []string{"@go action _", "@go action _private", "@go action 2bad"} {
		if _, err := modelParseHeaderForTest(header); err == nil {
			t.Errorf("ParseHeader accepted invalid name in %q", header)
		}
	}
}

func modelParseHeaderForTest(header string) (string, error) {
	meta := make(map[string]any)
	result, err := goactions.Directive.Handler(context.Background(), compiler.DirectiveReq{
		Lines: []string{header, "@end"}, Out: meta, File: "actions.nflow",
	})
	if err != nil {
		return "", err
	}
	if result.Next != 2 {
		return "", compiler.SourceError(compiler.Position{File: "actions.nflow", Line: 1}, "test directive did not consume block")
	}
	actions := goactions.ActionsFromMeta(meta)
	if len(actions) == 0 {
		return "", nil
	}
	return actions[0].Name, nil
}

func TestContractsResolveNestedSchemaTypesWithinIncludedNamespace(t *testing.T) {
	meta := map[string]any{"schemas": []schema.Schema{
		{
			Name: "memory.Address",
			Fields: []schema.Field{{
				Name: "City", JSONName: "city", Type: "string", Kind: schema.KindString, Required: true,
			}},
		},
		{
			Name: "memory.Profile",
			Fields: []schema.Field{{
				Name: "Address", JSONName: "address", Type: "Address", Kind: schema.KindStruct, Required: true,
			}},
		},
	}}
	if err := captureGoAction(meta,
		"@go action inspectProfile",
		"import \"context\"",
		"func InspectProfile(ctx context.Context, input memory.Profile) (memory.Profile, error) { return input, nil }",
		"@end",
	); err != nil {
		t.Fatal(err)
	}
	plan, err := codegen.ParseAndValidateModule(meta, "")
	if err != nil {
		t.Fatal(err)
	}
	contract, exists := plan.Contracts()["inspectProfile"]
	if !exists {
		t.Fatal("Go-action contract was not generated")
	}
	for _, endpoint := range []struct {
		name       string
		descriptor compiler.TypeDescriptor
	}{
		{name: "input", descriptor: contract.Input},
		{name: "output", descriptor: contract.Output},
	} {
		if endpoint.descriptor.Type == nil || endpoint.descriptor.Type.Kind() != reflect.Struct {
			t.Fatalf("%s type = %v, want a typed struct", endpoint.name, endpoint.descriptor.Type)
		}
		addressField := structFieldByJSONName(t, endpoint.name, endpoint.descriptor.Type, "address")
		if addressField.Type.Kind() != reflect.Struct {
			t.Fatalf("%s address type = %v, want nested struct rather than any", endpoint.name, addressField.Type)
		}
		cityField := structFieldByJSONName(t, endpoint.name+" address", addressField.Type, "city")
		if cityField.Type.Kind() != reflect.String {
			t.Fatalf("%s address.city type = %v, want string", endpoint.name, cityField.Type)
		}
		if endpoint.descriptor.Object == nil {
			t.Fatalf("%s object contract is nil", endpoint.name)
		}
		address, exists := endpoint.descriptor.Object.Fields["address"]
		if !exists || address.Nested == nil {
			t.Fatalf("%s address contract = %#v, want nested object contract", endpoint.name, address)
		}
		if address.Nested.SchemaName != "memory.Address" {
			t.Errorf("%s nested schema name = %q, want memory.Address", endpoint.name, address.Nested.SchemaName)
		}
		city, exists := address.Nested.Fields["city"]
		if !exists || city.Type == nil || city.Type.Kind() != reflect.String {
			t.Errorf("%s nested city contract = %#v, want string field", endpoint.name, city)
		}
	}
}

func structFieldByJSONName(t *testing.T, endpoint string, object reflect.Type, name string) reflect.StructField {
	t.Helper()
	if object.Kind() != reflect.Struct {
		t.Fatalf("%s type = %v, want struct containing JSON field %q", endpoint, object, name)
	}
	for field := range object.Fields() {
		jsonName, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if jsonName == name {
			return field
		}
	}
	t.Fatalf("%s has no JSON field %q", endpoint, name)
	return reflect.StructField{}
}

func TestParseAndValidateRejectsMultiHopSchemaTypesAtTypePosition(t *testing.T) {
	for _, test := range []struct {
		name     string
		function string
		typeName string
	}{
		{
			name:     "input",
			function: "func Inspect(ctx context.Context, input relay.memory.Profile) (User, error) { return User{}, nil }",
			typeName: "relay.memory.Profile",
		},
		{
			name:     "output",
			function: "func Inspect(ctx context.Context, input User) (relay.memory.Profile, error) { return relay.memory.Profile{}, nil }",
			typeName: "relay.memory.Profile",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			meta := map[string]any{"schemas": []schema.Schema{{Name: "User"}, {Name: test.typeName}}}
			if err := captureGoAction(meta,
				"@go action inspect",
				`import "context"`,
				test.function,
				"@end",
			); err != nil {
				t.Fatal(err)
			}
			_, err := codegen.ParseAndValidateModule(meta, "")
			if err == nil || !strings.Contains(err.Error(), "multi-hop qualified @schema type") || !strings.Contains(err.Error(), "include the schema's module directly") {
				t.Fatalf("ParseAndValidateModule error = %v, want actionable multi-hop schema diagnostic", err)
			}
			position, ok := compiler.PositionOf(err)
			want := compiler.Position{File: "actions.nflow", Line: 3, Col: strings.Index(test.function, test.typeName) + 1}
			if !ok || position != want {
				t.Fatalf("multi-hop %s position = %#v (found %t), want %#v; error: %v", test.name, position, ok, want, err)
			}
		})
	}
}

func TestParseAndValidateRejectsMultiHopNestedSchemaFieldAtSourcePosition(t *testing.T) {
	want := compiler.Position{File: "actions.nflow", Line: 2, Col: 3}
	meta := map[string]any{"schemas": []schema.Schema{
		{
			Name: "Request",
			Fields: []schema.Field{{
				Name: "Profile", Type: "relay.memory.Profile", ElemType: "relay.memory.Profile", Kind: schema.KindStruct, Position: want,
			}},
		},
		{Name: "relay.memory.Profile"},
	}}
	if err := captureGoAction(meta,
		"@go action inspect",
		`import "context"`,
		"func Inspect(ctx context.Context, input Request) (Request, error) { return input, nil }",
		"@end",
	); err != nil {
		t.Fatal(err)
	}
	_, err := codegen.ParseAndValidateModule(meta, "")
	if err == nil || !strings.Contains(err.Error(), `schema "Request" field "Profile" uses multi-hop qualified @schema type`) || !strings.Contains(err.Error(), "include the schema's module directly") {
		t.Fatalf("ParseAndValidateModule error = %v, want actionable nested-field diagnostic", err)
	}
	position, ok := compiler.PositionOf(err)
	if !ok || position != want {
		t.Fatalf("nested field position = %#v (found %t), want %#v; error: %v", position, ok, want, err)
	}
}
