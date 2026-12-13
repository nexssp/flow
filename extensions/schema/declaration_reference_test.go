package schema_test

import (
	"os"
	"path/filepath"
	"testing"

	schemaext "github.com/nexssp/flow/extensions/schema"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestSchemaDeclarationResolverSeesLocalAndAliasedIncludedSchemas(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	moduleFile := filepath.Join(dir, "included.nflow")
	rootFile := filepath.Join(dir, "root.nflow")
	if err := os.WriteFile(moduleFile, []byte("@schema Included {\n  Value string\n}\n"), 0o600); err != nil {
		t.Fatalf("write included schema source: %v", err)
	}
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("build native config: %v", err)
	}
	source := `@schema Local {
  Value string
}
@include "./included.nflow" AS library
runtime.noop
`
	compiled, err := runner.Compile(t.Context(), config, source, rootFile)
	if err != nil {
		t.Fatalf("compile local and included schemas: %v", err)
	}
	resolver := schemaext.Bundle(nil).DeclarationResolvers[schemaext.DeclarationKind]
	for _, name := range []string{"Local", "library.Included"} {
		if !resolver(compiled.Meta, name) {
			t.Errorf("schema resolver rejected visible schema %q", name)
		}
	}
	for _, name := range []string{"Included", "library.Missing"} {
		if resolver(compiled.Meta, name) {
			t.Errorf("schema resolver accepted unavailable schema %q", name)
		}
	}
}

func TestChildPipelineInheritsIncludedSchemasAndShadowsParentSchema(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	moduleFile := filepath.Join(dir, "included.nflow")
	rootFile := filepath.Join(dir, "root.nflow")
	if err := os.WriteFile(moduleFile, []byte("@schema Included {\n  value! string\n}\n"), 0o600); err != nil {
		t.Fatalf("write included schema source: %v", err)
	}
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("build native config: %v", err)
	}
	source := `@schema Shared {
  parent! string
}
@include "./included.nflow" AS library
@pipeline child
  @schema Shared {
    child! int
  }
  schema.validate(name: "Shared", payload: { child: 7 }) -> schema.validate(name: "library.Included", payload: { value: "visible through include alias" })
@end
pipeline.child
`
	if _, err := runner.Execute(t.Context(), config, source, rootFile, map[string]any{}); err != nil {
		t.Fatalf("execute child pipeline with inherited and shadowing schemas: %v", err)
	}
}
