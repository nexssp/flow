package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	hookext "github.com/nexssp/flow/extensions/hook"
	includeext "github.com/nexssp/flow/extensions/include"
	pipelineext "github.com/nexssp/flow/extensions/pipeline"
	runtimeext "github.com/nexssp/flow/extensions/runtime"
	schemaext "github.com/nexssp/flow/extensions/schema"
	"github.com/nexssp/flow/runner"
)

type jsonSchemaProvider interface {
	JSONSchema() map[string]any
}

func TestJSONSchemaBindingSurvivesIncludeWrappersAndHookClones(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	childPath := filepath.Join(dir, "child.nflow")
	rootPath := filepath.Join(dir, "root.nflow")
	childSource := "@hook:hook.verify\n" +
		"@schema Input {\n" +
		"  Token string `json:\"token\" validate:\"required\"`\n" +
		"}\n" +
		"@pipeline expose :request-schema=!Input\n" +
		"  runtime.noop\n" +
		"@end\n"
	if err := os.WriteFile(childPath, []byte(childSource), 0o600); err != nil {
		t.Fatalf("write included module: %v", err)
	}

	cfg, err := runner.BuildConfig([]compiler.Bundle{
		includeext.Bundle(nil),
		pipelineext.Bundle(nil),
		runtimeext.Bundle(nil),
		schemaext.Bundle(nil),
		hookext.Bundle(nil),
	})
	if err != nil {
		t.Fatalf("build Flow config: %v", err)
	}
	compiled, err := runner.Compile(t.Context(), cfg, "@include ./child.nflow AS child\nruntime.noop", rootPath)
	if err != nil {
		t.Fatalf("compile included pipeline: %v", err)
	}
	act, ok := compiled.Resolver.Action("child.pipeline.expose")
	if !ok {
		t.Fatal("included pipeline action was not mounted")
	}

	assertJSONSchema := func(candidate action.AnyAction) map[string]any {
		t.Helper()
		for _, binding := range candidate.GetBindings() {
			provider, ok := binding.(jsonSchemaProvider)
			if !ok {
				continue
			}
			return provider.JSONSchema()
		}
		t.Fatal("action lost its JSON Schema binding")
		return nil
	}

	got := assertJSONSchema(act)
	rootType, _ := got["type"].(string)
	if rootType != "object" || got["additionalProperties"] != false {
		t.Fatalf("JSON Schema root = %#v, want strict object schema", got)
	}
	token := schemaMapForTest(t, schemaMapForTest(t, got["properties"])["token"])
	if token["type"] != "string" {
		t.Fatalf("token property schema = %#v, want string type", token)
	}

	meta := act.Describe()
	foundStrictTag := false
	for _, tag := range meta.Tags {
		if tag == "request-schema:!Input" {
			foundStrictTag = true
		}
	}
	if !foundStrictTag {
		t.Fatalf("action tags = %#v, want request-schema:!Input", meta.Tags)
	}

	cloned := action.ApplyHooks([]action.AnyAction{act}, action.AnyHook{
		Before: func(ctx context.Context, _ any, _ *action.Meta) (context.Context, error) {
			return ctx, nil
		},
	})
	if len(cloned) != 1 || cloned[0] == nil {
		t.Fatalf("hook clone result = %#v, want one action", cloned)
	}
	if cloneSchema := assertJSONSchema(cloned[0]); cloneSchema["type"] != "object" {
		t.Fatalf("hook clone JSON Schema = %#v, want object root", cloneSchema)
	}
}

func schemaMapForTest(t *testing.T, value any) map[string]any {
	t.Helper()
	result, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("schema value = %T, want map[string]any", value)
	}
	return result
}
