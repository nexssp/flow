//go:build flow_precompiled || flow_external_precompiled

package runner

import (
	"context"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	flowexternal "github.com/nexssp/flow/extensions/external"
	flowfs "github.com/nexssp/flow/extensions/fs"
	flowio "github.com/nexssp/flow/extensions/io"
	"github.com/nexssp/flow/extensions/stream_ops"
	flowsymbols "github.com/nexssp/flow/extensions/symbols"
)

func TestPrecompiledBuildTagRegistersRuntimeOnlyBundles(t *testing.T) {
	ids := []string{
		"events", "approval", "console", "progress",
		flowfs.ID, flowexternal.ID, flowio.ID, stream_ops.ID, flowsymbols.ID,
	}
	for _, id := range ids {
		factory, ok := compiler.Lookup(id)
		if !ok {
			t.Fatalf("runtime bundle %q was not registered", id)
		}
		bundle := factory(nil)
		if bundle.ID != id {
			t.Errorf("registered bundle ID = %q, want %q", bundle.ID, id)
		}
		if bundle.Fixtures != nil || len(bundle.Directives) != 0 || bundle.Materialize != nil || bundle.Build.Always || bundle.PrecompiledBareActionSafe {
			t.Errorf("bundle %q retained source-only fields: fixtures=%v directives=%d materializer=%t buildAlways=%t precompiledSourceFlag=%t",
				id, bundle.Fixtures != nil, len(bundle.Directives), bundle.Materialize != nil, bundle.Build.Always, bundle.PrecompiledBareActionSafe)
		}
		switch id {
		case "console":
			if len(bundle.Libraries) != 1 || bundle.Libraries[0].Name != id {
				t.Errorf("console runtime libraries = %#v, want its runtime action library", bundle.Libraries)
			}
		case "progress":
			if len(bundle.Libraries) == 0 || bundle.WrapPipeline == nil {
				t.Errorf("progress runtime bundle lost its action library or pipeline wrapper")
			}
		case "events", "approval":
			if len(bundle.Libraries) != 0 {
				t.Errorf("runner-only %s runtime stub unexpectedly exposes action libraries", id)
			}
		case flowfs.ID:
			if len(bundle.Libraries) != 1 || len(bundle.Libraries[0].Actions) != 3 || len(bundle.Libraries[0].Sources) != 1 || len(bundle.Libraries[0].Operators) != 9 {
				t.Errorf("fs runtime bundle lost actions, source, or operators: %#v", bundle.Libraries)
			}
		case flowexternal.ID:
			if len(bundle.Libraries) != 1 || len(bundle.Libraries[0].Actions) != 2 {
				t.Errorf("external runtime bundle lost actions: %#v", bundle.Libraries)
			}
			fields := bundle.ArgSchemas["http.request"]
			if len(fields) != 2 || fields[0] != (compiler.ArgFieldSpec{Name: "bearer", Kind: compiler.ArgSecret}) || fields[1] != (compiler.ArgFieldSpec{Name: "authorization", Kind: compiler.ArgSecret}) {
				t.Errorf("external runtime bundle lost HTTP secret argument schemas: %#v", fields)
			}
		case flowio.ID:
			if len(bundle.Libraries) != 1 || len(bundle.Libraries[0].Actions) != 3 || len(bundle.Libraries[0].Sources) != 1 || len(bundle.Libraries[0].Operators) != 2 {
				t.Errorf("io runtime bundle lost actions, stdin source, or operators: %#v", bundle.Libraries)
			}
		case stream_ops.ID:
			if len(bundle.Libraries) != 1 || len(bundle.Libraries[0].Operators) != 9 {
				t.Errorf("stream_ops runtime bundle lost its full operator set: %#v", bundle.Libraries)
			}
		case flowsymbols.ID:
			if len(bundle.Libraries) != 0 || bundle.WrapPipeline == nil {
				t.Errorf("symbols runtime bundle must expose only its local-scope wrapper: %#v", bundle)
			}
		}
	}
}

func TestPrecompiledSymbolsWrapperInstallsLocalTypedValues(t *testing.T) {
	const namespaceName = "precompiled_symbols_scope_test"
	generatedConfig, err := BuildGeneratedConfig([]compiler.RuntimeBundle{flowsymbols.RuntimeBundle(nil)})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	localSymbols := map[string]compiler.SymbolNamespace{
		namespaceName: {
			Name: namespaceName,
			Symbols: map[string]any{
				"attempts": compiler.TypedSymbolValue{Type: "int", Value: int(4)},
				"timeout":  compiler.TypedSymbolValue{Type: "duration", Value: time.Duration(1250 * time.Millisecond)},
			},
		},
	}
	meta := map[string]any{"symbols": localSymbols}
	probe := action.New("test.symbol_scope", func(ctx context.Context, _ any) (any, error) {
		visible := compiler.LocalSymbolsFrom(ctx)
		if len(visible) != 1 {
			return nil, fmt.Errorf("local symbol namespaces = %d, want only generated file-local namespace", len(visible))
		}
		namespace, ok := visible[namespaceName]
		if !ok {
			return nil, fmt.Errorf("generated local namespace %q is missing", namespaceName)
		}
		attempts, ok := namespace.Symbols["attempts"].(compiler.TypedSymbolValue)
		if !ok {
			return nil, fmt.Errorf("attempts symbol has type %T, want TypedSymbolValue", namespace.Symbols["attempts"])
		}
		if _, ok := attempts.Value.(int); !ok {
			return nil, fmt.Errorf("attempts native value has type %T, want int", attempts.Value)
		}
		timeout, ok := namespace.Symbols["timeout"].(compiler.TypedSymbolValue)
		if !ok {
			return nil, fmt.Errorf("timeout symbol has type %T, want TypedSymbolValue", namespace.Symbols["timeout"])
		}
		if _, ok := timeout.Value.(time.Duration); !ok {
			return nil, fmt.Errorf("timeout native value has type %T, want time.Duration", timeout.Value)
		}
		return map[string]any{
			"attempts": compiler.RuntimeSymbolValue(attempts),
			"timeout":  compiler.RuntimeSymbolValue(timeout),
		}, nil
	}).Build()
	program, err := NewGeneratedProgram("symbols.nflow", strings.Repeat("b", 64), meta, probe, generatedConfig.PipelineWrappers...)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	parent := map[string]compiler.SymbolNamespace{
		"parent": {Name: "parent", Symbols: map[string]any{"value": "must-not-inherit"}},
	}
	ctx := compiler.WithLocalSymbols(t.Context(), parent)
	result, err := ExecuteGeneratedProgram(ctx, generatedConfig, program, nil)
	if err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v", err)
	}
	output, ok := result.Output.(map[string]any)
	if !ok || output["attempts"] != int(4) || output["timeout"] != time.Duration(1250*time.Millisecond) {
		t.Fatalf("generated wrapper output = %#v, want native int and time.Duration", result.Output)
	}
	if _, exists := compiler.LookupSymbol(namespaceName, "attempts"); exists {
		t.Fatal("generated file-local symbols leaked into the process-global registry")
	}
}

func TestPrecompiledRuntimeBundlesMountAndExecuteSelectedCapabilities(t *testing.T) {
	generatedConfig, err := BuildGeneratedConfig([]compiler.RuntimeBundle{
		flowfs.RuntimeBundle(nil),
		flowexternal.RuntimeBundle(nil),
		flowio.RuntimeBundle(nil),
		stream_ops.RuntimeBundle(nil),
	})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}

	for _, name := range []string{
		"fs.read_lines", "external.exec", "http.request", "io.read_file", "io.write_file", "io.write_text",
	} {
		if _, ok := generatedConfig.Resolver.Action(name); !ok {
			t.Errorf("generated resolver is missing action %q", name)
		}
	}
	for _, name := range []string{"fs.walk", "io.stdin"} {
		if _, ok := generatedConfig.Resolver.Stream(name); !ok {
			t.Errorf("generated resolver is missing nested stream source %q", name)
		}
	}
	for _, name := range []string{
		"fs.filter", "fs.read", "io.stdout", "io.stderr",
		"stream.map", "stream.fold", "stream.collect",
	} {
		if _, ok := generatedConfig.Resolver.Operator(name); !ok {
			t.Errorf("generated resolver is missing nested stream operator %q", name)
		}
	}
	if fields := generatedConfig.ArgSchemas["http.request"]; len(fields) != 2 || fields[0].Kind != compiler.ArgSecret || fields[1].Kind != compiler.ArgSecret {
		t.Fatalf("generated external HTTP secret schemas = %#v, want bearer and authorization secret fields", fields)
	}

	inputPath := filepath.Join(t.TempDir(), "input.txt")
	if err := os.WriteFile(inputPath, []byte(" first \n\nsecond\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	readProgram := generatedActionProgram(t, "fs.read_lines", map[string]any{"path": inputPath})
	readResult, err := ExecuteGeneratedProgram(t.Context(), generatedConfig, readProgram, nil)
	if err != nil {
		t.Fatalf("generated fs.read_lines execution: %v", err)
	}
	lines, ok := readResult.Output.([]string)
	if !ok || len(lines) != 2 || lines[0] != "first" || lines[1] != "second" {
		t.Fatalf("generated fs.read_lines output = %#v, want [first second]", readResult.Output)
	}

	execProgram := generatedActionProgram(t, "external.exec", map[string]any{"cmd": "echo flow-precompiled-external-ok"})
	execResult, err := ExecuteGeneratedProgram(t.Context(), generatedConfig, execProgram, nil)
	if err != nil {
		t.Fatalf("generated external.exec execution: %v", err)
	}
	execOutput, ok := execResult.Output.(flowexternal.ExecResult)
	if !ok || strings.TrimSpace(execOutput.Stdout) != "flow-precompiled-external-ok" || !execOutput.OK {
		t.Fatalf("generated external.exec output = %#v, want successful echo result", execResult.Output)
	}

	outputPath := filepath.Join(t.TempDir(), "io-output.txt")
	writeProgram := generatedActionProgram(t, "io.write_file", map[string]any{
		"path": outputPath,
		"text": "generated-io-runtime-ok",
	})
	if _, err := ExecuteGeneratedProgram(t.Context(), generatedConfig, writeProgram, nil); err != nil {
		t.Fatalf("generated io.write_file execution: %v", err)
	}
	written, err := os.ReadFile(outputPath)
	if err != nil || string(written) != "generated-io-runtime-ok" {
		t.Fatalf("generated IO file content = %q, error = %v", written, err)
	}

	mapOperator, ok := generatedConfig.Resolver.Operator("stream.map")
	if !ok {
		t.Fatal("generated resolver is missing stream.map")
	}
	builtOperator, err := mapOperator.Build(map[string]any{"expression": "item + 1"})
	if err != nil {
		t.Fatalf("build generated stream.map: %v", err)
	}
	upstream := iter.Seq2[any, error](func(yield func(any, error) bool) {
		if !yield(1, nil) {
			return
		}
		yield(2, nil)
	})
	mapped, err := builtOperator.Apply(action.AnyStream(upstream))
	if err != nil {
		t.Fatalf("apply generated stream.map: %v", err)
	}
	var mappedValues []any
	mapped(func(value any, itemErr error) bool {
		if itemErr != nil {
			t.Errorf("generated stream.map emitted error: %v", itemErr)
			return false
		}
		mappedValues = append(mappedValues, value)
		return true
	})
	if len(mappedValues) != 2 || mappedValues[0] != 2 || mappedValues[1] != 3 {
		t.Fatalf("generated stream.map values = %#v, want [2 3]", mappedValues)
	}
}

func generatedActionProgram(t *testing.T, name string, arguments map[string]any) GeneratedProgram {
	t.Helper()
	position := GeneratedPosition{File: "selected-runtime.nflow", Line: 1, Col: 1}
	program, err := NewGeneratedProgram(
		"selected-runtime.nflow",
		strings.Repeat("a", 64),
		nil,
		NewGeneratedActionWithArguments(name, position, func() map[string]any { return arguments }),
	)
	if err != nil {
		t.Fatalf("NewGeneratedProgram(%q): %v", name, err)
	}
	return program
}
