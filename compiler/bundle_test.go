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
	if _, ok := compiler.Lookup(id); !ok {
		t.Fatal("exact ID lookup failed")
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
