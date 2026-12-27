package compiler_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/runner"
)

var bundleTestSequence atomic.Uint64

func bundleTestID(prefix string) string {
	return fmt.Sprintf("%s_%d", prefix, bundleTestSequence.Add(1))
}

func TestRegister_RejectsNilFactory(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on nil factory")
		}
	}()
	compiler.Register("test_nil_factory_ext", nil)
}

func TestRegister_RejectsEmptyID(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on empty ID")
		}
	}()
	compiler.Register("", func(map[string]string) compiler.Bundle { return compiler.Bundle{} })
}

func TestRegister_RejectsWhitespaceID(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on whitespace-only ID")
		}
	}()
	compiler.Register("   ", func(map[string]string) compiler.Bundle { return compiler.Bundle{} })
}

func TestRegister_DuplicatePanics(t *testing.T) {
	id := bundleTestID("test_dup_external")
	factory := func(map[string]string) compiler.Bundle { return compiler.Bundle{ID: id} }
	compiler.Register(id, factory)

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected panic on duplicate registration")
		}
		msg, _ := r.(string)
		if !strings.Contains(msg, "duplicate") {
			t.Fatalf("panic message = %v, want substring %q", r, "duplicate")
		}
	}()
	compiler.Register(id, factory)
}

func TestLookup_ExactID(t *testing.T) {
	id := bundleTestID("test_exact_external")
	compiler.Register(id, func(map[string]string) compiler.Bundle {
		return compiler.Bundle{ID: id}
	})
	if _, ok := compiler.LookupBundleForModule(id); !ok {
		t.Fatal("exact ID lookup failed")
	}
}

func TestLookup_ModulePathVariants(t *testing.T) {
	id := bundleTestID("test_module_external")
	compiler.Register(id, func(map[string]string) compiler.Bundle {
		return compiler.Bundle{ID: id}
	})

	cases := []struct {
		query string
		want  bool
	}{
		{id, true},
		{"github.com/nexssp/" + id, true},
		{fmt.Sprintf("github.com/nexssp/%s/nexssflow", id), true},
		{fmt.Sprintf("github.com/nexssp/%s/nexssflow/", id), true},
		{"github.com/nexssp/" + id, true},
		{fmt.Sprintf("github.com/nexssp/%s/nexssflow", id), true},
		{"github.com/any/nested/path/" + id, true},
		{fmt.Sprintf("github.com/nexssp/%s2", id), false},
		{id + "2", false},
		{"", false},
		{"/", false},
		{"//", false},
	}

	for _, c := range cases {
		t.Run(c.query, func(t *testing.T) {
			_, ok := compiler.LookupBundleForModule(c.query)
			if ok != c.want {
				t.Fatalf("LookupBundleForModule(%q) = %v, want %v", c.query, ok, c.want)
			}
		})
	}
}

func TestLookup_ForkSafe(t *testing.T) {
	id := bundleTestID("test_macros_external")
	compiler.Register(id, func(map[string]string) compiler.Bundle {
		return compiler.Bundle{ID: id}
	})

	for _, target := range []string{
		"github.com/nexssp/flow/extensions/" + id,
		"github.com/nexssp/flow/extensions/" + id,
		fmt.Sprintf("github.com/nexssp/flow/extensions/%s/nexssflow", id),
	} {
		if _, ok := compiler.LookupBundleForModule(target); !ok {
			t.Errorf("target %q did not resolve", target)
		}
	}
}

func TestLookup_Unknown(t *testing.T) {
	if _, ok := compiler.LookupBundleForModule("github.com/nonexistent/package"); ok {
		t.Error("unknown module path should not resolve")
	}
}

func TestLookup_NormalizationEdges(t *testing.T) {
	id := bundleTestID("test_edge_external")
	compiler.Register(id, func(map[string]string) compiler.Bundle {
		return compiler.Bundle{ID: id}
	})

	cases := []struct {
		name  string
		query string
		want  bool
	}{
		{"bare ID", id, true},
		{"module path", "github.com/x/" + id, true},
		{"nexssflow marker", fmt.Sprintf("github.com/x/%s/nexssflow", id), true},
		{"trailing slash", fmt.Sprintf("github.com/x/%s/nexssflow/", id), true},
		{"windows backslash", fmt.Sprintf(`github.com\x\%s\nexssflow`, id), true},
		{"windows local path", `.\custom\` + id, true},
		{"empty", "", false},
		{"slash only", "/", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, ok := compiler.LookupBundleForModule(c.query)
			if ok != c.want {
				t.Fatalf("LookupBundleForModule(%q) = %v, want %v", c.query, ok, c.want)
			}
		})
	}
}

func TestRuntimeBundleFromBundlePreservesRuntimeSurfaceOnly(t *testing.T) {
	id := bundleTestID("runtime_extract")
	library := action.Library{
		Name: id + ".ops",
		Actions: []action.AnyAction{
			action.New(id+".noop", func(_ context.Context, input any) (any, error) { return input, nil }).Build(),
		},
	}
	full := compiler.Bundle{
		ID:         id,
		Alias:      "ext",
		Libraries:  []action.Library{library},
		Directives: []compiler.Directive{{Name: "compile_only"}},
		Modifiers:  []compiler.Modifier{{Name: "compile_only"}},
		ArgSchemas: map[string][]compiler.ArgFieldSpec{
			id + ".noop": {{Name: "value", Kind: compiler.ArgString}},
		},
		Events: []compiler.EventSpec{{Name: id + ".ready", Subject: id + ".subject"}},
		WrapPipeline: func(_ map[string]any, inner action.AnyAction) (action.AnyAction, error) {
			return inner, nil
		},
		SelfTest: func() []compiler.SelfTestSection { return nil },
	}
	extracted := compiler.RuntimeBundleFromBundle(full)
	if extracted.ID != id || extracted.Alias != "ext" {
		t.Fatalf("identity = (%q, %q), want (%q, ext)", extracted.ID, extracted.Alias, id)
	}
	if len(extracted.Libraries) != 1 || extracted.Libraries[0].Name != library.Name {
		t.Fatalf("libraries = %#v, want %q", extracted.Libraries, library.Name)
	}
	if _, ok := extracted.ArgSchemas["ext.noop"]; !ok {
		t.Fatalf("mounted arg schemas = %#v, want ext.noop", extracted.ArgSchemas)
	}
	if len(extracted.EventSpecs) != 1 || extracted.EventSpecs[0].Name != "ext.ready" || extracted.EventSpecs[0].BundleID != id {
		t.Fatalf("mounted event specs = %#v", extracted.EventSpecs)
	}
	if len(extracted.PipelineWrappers) != 1 {
		t.Fatalf("pipeline wrappers = %d, want 1", len(extracted.PipelineWrappers))
	}

	cfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{extracted})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	if _, ok := cfg.ArgSchemas["ext.noop"]; !ok {
		t.Fatalf("generated config arg schemas = %#v, want mounted schema", cfg.ArgSchemas)
	}
	if len(cfg.EventSpecs) != 1 || len(cfg.PipelineWrappers) != 1 {
		t.Fatalf("generated config events/wrappers = %d/%d, want 1/1", len(cfg.EventSpecs), len(cfg.PipelineWrappers))
	}
}
