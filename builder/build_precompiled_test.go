package builder

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/extensions/require"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestRunBuildPrecompiledStandalone(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled standalone build integration test in short mode")
	}
	const source = "@require runtime\n@require console\n@require fs\n@require external\n@require io\n@require stream_ops\n@require schema\n@description \"precompiled test\"\n" +
		"@schema Generated {\n  Name string `json:\"name\" default:\"guest\" validate:\"min=2\"`\n  Value any `json:\"value\" validate:\"required\"`\n}\n" +
		"[\"seed\", 2.5] -> runtime.noop(value: {nested: [true, null], count: 3.5}) -> runtime.noop -> Generated.validate"
	workDir := t.TempDir()
	flowPath := filepath.Join(workDir, "generated.nflow")
	if err := os.WriteFile(flowPath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	binaryPath := ensureExeSuffix(filepath.Join(workDir, "generated-flow"))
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

	if code := RunBuildWithCompiler(t.Context(), []string{flowPath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled nflow build returned %d", code)
	}
	binary, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatalf("read generated executable: %v", err)
	}
	if bytes.Contains(binary, []byte(source)) {
		t.Fatal("generated executable contains the original .nflow source")
	}
	symbols, err := exec.CommandContext(t.Context(), "go", "tool", "nm", binaryPath).CombinedOutput()
	if err != nil {
		t.Fatalf("inspect generated executable symbols: %v\n%s", err, symbols)
	}
	for _, symbol := range []string{
		"github.com/nexssp/flow/extensions/events.Bundle",
		"github.com/nexssp/flow/extensions/approval.Bundle",
		"github.com/nexssp/flow/extensions/console.Bundle",
		"github.com/nexssp/flow/extensions/progress.Bundle",
		"github.com/nexssp/flow/extensions/fs.Bundle",
		"github.com/nexssp/flow/extensions/external.Bundle",
		"github.com/nexssp/flow/extensions/io.Bundle",
		"github.com/nexssp/flow/extensions/stream_ops.Bundle",
		"github.com/nexssp/flow/extensions/schema.Bundle",
		"github.com/nexssp/flow/extensions/on_error.Bundle",
		"github.com/nexssp/flow/extensions/symbols.Bundle",
		"github.com/nexssp/flow/extensions/runtime.Bundle",
		"github.com/nexssp/flow/extensions/events.fixtures",
		"github.com/nexssp/flow/extensions/approval.fixturesFS",
		"github.com/nexssp/flow/extensions/console.fixtures",
		"github.com/nexssp/flow/extensions/progress.fixturesFS",
		"github.com/nexssp/flow/extensions/fs.fixturesFS",
		"github.com/nexssp/flow/extensions/external.fixturesFS",
		"github.com/nexssp/flow/extensions/io.fixturesFS",
		"github.com/nexssp/flow/extensions/stream_ops.fixturesFS",
		"github.com/nexssp/flow/extensions/on_error.fixturesFS",
		"github.com/nexssp/flow/extensions/symbols.fixturesFS",
		"github.com/nexssp/flow/extensions/runtime.fixturesFS",
	} {
		if bytes.Contains(symbols, []byte(symbol)) {
			t.Errorf("generated executable retains compile-time bundle symbol %q", symbol)
		}
	}

	run := func(args ...string) (string, string, error) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), binaryPath, args...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		return stdout.String(), stderr.String(), err
	}
	stdout, stderr, err := run("--verbose")
	if err != nil {
		t.Fatalf("generated executable failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	verboseOutput := stdout + stderr
	if strings.Count(verboseOutput, "runtime.noop") != 2 || !strings.Contains(verboseOutput, "compile: < 1µs") || !strings.Contains(verboseOutput, "program: < 1µs") {
		t.Fatalf("generated executable did not run its static Kernel pipeline without runtime compilation:\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
	if !strings.Contains(verboseOutput, "Generated.validate") {
		t.Fatalf("generated execution trace omitted the statically bound schema validation action:\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
	programTiming := strings.Index(verboseOutput, "program:")
	traceTable := strings.Index(verboseOutput, "EXECUTION TRACE")
	if programTiming < 0 || traceTable < 0 || programTiming > traceTable {
		t.Fatalf("program timing must appear before the trace table:\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
	stdout, stderr, err = run("--json")
	if err != nil {
		t.Fatalf("generated executable literal run failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	var output map[string]any
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("decode generated executable output: %v\nstdout:\n%s", err, stdout)
	}
	root, ok := output["__root__"].([]any)
	if !ok || len(root) != 2 || root[0] != "seed" || root[1] != float64(2.5) {
		t.Fatalf("generated direct pipeline input = %#v, want [seed, 2.5] under __root__", output["__root__"])
	}
	value, ok := output["value"].(map[string]any)
	if !ok || value["count"] != float64(3.5) {
		t.Fatalf("generated literal argument value = %#v, want count 3.5", output["value"])
	}
	nested, ok := value["nested"].([]any)
	if !ok || len(nested) != 2 || nested[0] != true || nested[1] != nil {
		t.Fatalf("generated nested literal argument = %#v, want [true, null]", value["nested"])
	}
	if output["name"] != "guest" {
		t.Fatalf("generated schema default = %#v, want guest", output["name"])
	}
	stdout, stderr, err = run("--info")
	if err != nil || !strings.Contains(stdout, "literal") || !strings.Contains(stdout, "runtime.noop") || !strings.Contains(stdout, "precompiled test") {
		t.Fatalf("generated executable info failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	stdout, stderr, err = run("--dynamic=value")
	if err == nil || !strings.Contains(stderr, "Flow @flag declarations are not included") {
		t.Fatalf("generated executable did not clearly reject unsupported runtime flags: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	stdout, stderr, err = run("--assert=true")
	if err == nil || !strings.Contains(stderr, "do not include Flow assertion evaluators") {
		t.Fatalf("generated executable did not clearly reject runtime assertions: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	stdout, stderr, err = run("--approval=review")
	if err == nil || !strings.Contains(stderr, "--approval is unavailable in precompiled executables") {
		t.Fatalf("generated executable did not clearly reject --approval: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	stdout, stderr, err = run("--help")
	if err != nil || !strings.Contains(stdout, "Workflow-specific flags, positional values, and stdin transport are not included") {
		t.Fatalf("generated executable help did not describe the supported boundary: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	stdout, stderr, err = run("workflow-value")
	if err == nil || !strings.Contains(stderr, `positional argument "workflow-value" is unsupported`) {
		t.Fatalf("generated executable did not clearly reject unsupported positional arguments: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
}

func TestRunBuildPrecompiledRejectsExternalRequirementBeforeCompile(t *testing.T) {
	flowPath := filepath.Join(t.TempDir(), "external-require.nflow")
	if err := os.WriteFile(flowPath, []byte("runtime.noop"), 0o600); err != nil {
		t.Fatal(err)
	}
	compileCalls := 0
	sourceRequires := func(context.Context, string) ([]require.Requirement, error) {
		return []require.Requirement{{Import: "github.com/example/flow-precompiled-external-test", Version: "v1.0.0"}}, nil
	}
	compile := func(context.Context, string, string) (runner.Compilation, error) {
		compileCalls++
		return runner.Compilation{}, nil
	}
	code := RunBuildWithCompiler(t.Context(), []string{flowPath, "--precompiled", "-o", filepath.Join(t.TempDir(), "external-require")}, sourceRequires, compile)
	if code == 0 {
		t.Fatal("precompiled build with an external @require succeeded; want an early unsupported-requirement error")
	}
	if compileCalls != 0 {
		t.Fatalf("compiler callback calls = %d, want 0 before external-require rejection", compileCalls)
	}
}

func TestRunBuildPrecompiledControlFlowMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled control-flow parity build in short mode")
	}
	const source = `@require runtime
	parallel {
	  first: if (false) { runtime.fail ( message: "unselected then" ) } else if (true) { "chosen" } else { runtime.fail ( message: "unselected else" ) },
	  second: if (false) { runtime.fail ( message: "unselected false" ) } else { "fallback" },
	  pass: if (false) { runtime.fail ( message: "unselected omitted else" ) },
	  flat: (["flat-one"] & ["flat-two"]),
	  nested: parallel { nested_one: "nested-one", nested_two: "nested-two" },
	  ternary_three: (true ? "ternary-then" : "ternary-else"),
	  ternary_two_true: (true ? "two-arm-then"),
	  ternary_two_false: (false ? "two-arm-skipped"),
	  bound: "seed" as bound_value -> runtime.noop,
	  nested_pipe: if (true) { "nested-pipe" -> runtime.noop },
	} -> runtime.noop`
	ctx := t.Context()
	workDir := t.TempDir()
	flowPath := filepath.Join(workDir, "control-flow.nflow")
	if err := os.WriteFile(flowPath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	sourceExecution, err := runner.Execute(ctx, config, source, flowPath, map[string]any{})
	if err != nil {
		t.Fatalf("source execution: %v", err)
	}
	expectedJSON, err := json.Marshal(sourceExecution.Output)
	if err != nil {
		t.Fatalf("marshal source output: %v", err)
	}
	var expected any
	if err := json.Unmarshal(expectedJSON, &expected); err != nil {
		t.Fatalf("normalize source output: %v", err)
	}

	binaryPath := ensureExeSuffix(filepath.Join(workDir, "generated-control-flow"))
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
	if code := RunBuildWithCompiler(ctx, []string{flowPath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled control-flow build returned %d", code)
	}
	command := exec.CommandContext(ctx, binaryPath, "--json")
	stdout, err := command.Output()
	if err != nil {
		t.Fatalf("run generated control-flow binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated control-flow output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated control-flow outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}

func TestRunBuildPrecompiledDynamicIfFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled dynamic-if parity build in short mode")
	}
	fixturePath := filepath.Join("..", "extensions", "syntax", "nflows", "if_dynamic_precompiled.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read dynamic-if fixture %q: %v", fixturePath, err)
	}
	source := string(fixture)
	ctx := t.Context()
	workDir := t.TempDir()
	flowPath := fixturePath
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	sourceExecution, err := runner.Execute(ctx, config, source, flowPath, map[string]any{})
	if err != nil {
		t.Fatalf("source execution: %v", err)
	}
	expectedJSON, err := json.Marshal(sourceExecution.Output)
	if err != nil {
		t.Fatalf("marshal source output: %v", err)
	}
	var expected any
	if err := json.Unmarshal(expectedJSON, &expected); err != nil {
		t.Fatalf("normalize source output: %v", err)
	}

	binaryPath := ensureExeSuffix(filepath.Join(workDir, "generated-dynamic-if"))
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
	if code := RunBuildWithCompiler(ctx, []string{flowPath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled dynamic-if build returned %d", code)
	}
	command := exec.CommandContext(ctx, binaryPath, "--json")
	stdout, err := command.Output()
	if err != nil {
		t.Fatalf("run generated dynamic-if binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated dynamic-if output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated dynamic-if outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}

func TestRunBuildPrecompiledDynamicProjectionFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled dynamic-projection parity build in short mode")
	}
	fixturePath := filepath.Join("..", "extensions", "projection", "nflows", "precompiled_dynamic.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read dynamic-projection fixture %q: %v", fixturePath, err)
	}
	source := string(fixture)
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	sourceExecution, err := runner.Execute(ctx, config, source, fixturePath, map[string]any{})
	if err != nil {
		t.Fatalf("source execution: %v", err)
	}
	expectedJSON, err := json.Marshal(sourceExecution.Output)
	if err != nil {
		t.Fatalf("marshal source output: %v", err)
	}
	var expected any
	if err := json.Unmarshal(expectedJSON, &expected); err != nil {
		t.Fatalf("normalize source output: %v", err)
	}

	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "generated-dynamic-projection"))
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
	if code := RunBuildWithCompiler(ctx, []string{fixturePath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled dynamic-projection build returned %d", code)
	}
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json").Output()
	if err != nil {
		t.Fatalf("run generated dynamic-projection binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated dynamic-projection output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated dynamic-projection outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}

func TestRunBuildPrecompiledSliceAndCallsFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled slice-and-calls parity build in short mode")
	}
	fixturePath := filepath.Join("..", "extensions", "projection", "nflows", "precompiled_slice_calls.nflow")
	sourceBytes, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read slice-and-calls fixture %q: %v", fixturePath, err)
	}
	source := string(sourceBytes)
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	sourceExecution, err := runner.Execute(ctx, config, source, fixturePath, map[string]any{})
	if err != nil {
		t.Fatalf("source execution: %v", err)
	}
	expectedJSON, err := json.Marshal(sourceExecution.Output)
	if err != nil {
		t.Fatalf("marshal source output: %v", err)
	}
	var expected any
	if err := json.Unmarshal(expectedJSON, &expected); err != nil {
		t.Fatalf("normalize source output: %v", err)
	}

	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "generated-slice-calls"))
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
	if code := RunBuildWithCompiler(ctx, []string{fixturePath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled slice-and-calls build returned %d", code)
	}
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json").Output()
	if err != nil {
		t.Fatalf("run generated slice-and-calls binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated slice-and-calls output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated slice-and-calls outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}

func TestRunBuildPrecompiledInvoiceProjectionFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled invoice projection parity build in short mode")
	}
	flowPath := filepath.Join("..", "extensions", "goactions", "nflows", "precompiled_invoice_projection.nflow")
	sourceBytes, err := os.ReadFile(flowPath)
	if err != nil {
		t.Fatalf("read invoice projection fixture %q: %v", flowPath, err)
	}
	ctx := t.Context()
	if len(sourceBytes) == 0 {
		t.Fatal("invoice projection fixture is empty")
	}
	workDir := t.TempDir()
	sourceBinary := ensureExeSuffix(filepath.Join(workDir, "source-invoice-projection"))
	if code := RunBuild(ctx, []string{flowPath, "--debug", "-o", sourceBinary}, SourceRequires); code != 0 {
		t.Fatalf("source invoice build returned %d", code)
	}
	expectedJSON, err := exec.CommandContext(ctx, sourceBinary, "--json").Output()
	if err != nil {
		t.Fatalf("run source invoice executable: %v\nstdout:\n%s", err, expectedJSON)
	}
	var expected any
	if err := json.Unmarshal(expectedJSON, &expected); err != nil {
		t.Fatalf("decode source invoice output: %v\nstdout:\n%s", err, expectedJSON)
	}

	binaryPath := ensureExeSuffix(filepath.Join(workDir, "generated-invoice-projection"))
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
	if code := RunBuildWithCompiler(ctx, []string{flowPath, "--precompiled", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled invoice projection build returned %d", code)
	}
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json").Output()
	if err != nil {
		t.Fatalf("run generated invoice projection binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated invoice projection output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated invoice outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}

func TestRunBuildPrecompiledOptionalChainFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled optional-chain parity build in short mode")
	}
	fixturePath := filepath.Join("..", "extensions", "projection", "nflows", "precompiled_optional_chain.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read optional-chain fixture %q: %v", fixturePath, err)
	}
	source := string(fixture)
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	const payload = `{"present":{"child":{"name":"Ada"}}}`
	var payloadMap map[string]any
	if err := json.Unmarshal([]byte(payload), &payloadMap); err != nil {
		t.Fatalf("decode optional-chain payload: %v", err)
	}
	sourceExecution, err := runner.Execute(ctx, config, source, fixturePath, payloadMap)
	if err != nil {
		t.Fatalf("source execution: %v", err)
	}
	expectedJSON, err := json.Marshal(sourceExecution.Output)
	if err != nil {
		t.Fatalf("marshal source output: %v", err)
	}
	var expected map[string]any
	if err := json.Unmarshal(expectedJSON, &expected); err != nil {
		t.Fatalf("normalize source output: %v", err)
	}
	if expected["present"] != "Ada" || expected["nested_present"] != "Ada" {
		t.Fatalf("source optional-chain output = %#v, want present and nested_present Ada", expected)
	}
	for _, key := range []string{"absent", "nested_absent"} {
		if value, exists := expected[key]; !exists || value != nil {
			t.Fatalf("source optional-chain output[%q] = %#v (present %t), want nil", key, value, exists)
		}
	}

	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "generated-optional-chain"))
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
	if code := RunBuildWithCompiler(ctx, []string{fixturePath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled optional-chain build returned %d", code)
	}
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json", payload).Output()
	if err != nil {
		t.Fatalf("run generated optional-chain binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual map[string]any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated optional-chain output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated optional-chain outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}

func TestRunBuildPrecompiledCoalesceTreatsTypedNilAsAbsent(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled typed-nil coalesce parity build in short mode")
	}
	fixturePath := filepath.Join("..", "extensions", "projection", "nflows", "precompiled_coalesce_typed_nil.nflow")
	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "generated-coalesce-typed-nil"))
	ctx := t.Context()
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
	if code := RunBuildWithCompiler(ctx, []string{fixturePath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled typed-nil coalesce build returned %d", code)
	}
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json").Output()
	if err != nil {
		t.Fatalf("run generated typed-nil coalesce binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual map[string]any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated typed-nil coalesce output: %v\nstdout:\n%s", err, stdout)
	}
	want := map[string]any{
		"pointer": "pointer-fallback",
		"slice":   "slice-fallback",
		"map":     "map-fallback",
	}
	if !reflect.DeepEqual(actual, want) {
		t.Fatalf("generated typed-nil coalesce output = %#v, want %#v", actual, want)
	}
}

func TestRunBuildPrecompiledBindingConflictMatchesSource(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled binding-conflict parity build in short mode")
	}
	fixturePath := filepath.Join("..", "extensions", "projection", "nflows", "precompiled_binding_conflict.nflow")
	sourceBytes, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read binding-conflict fixture %q: %v", fixturePath, err)
	}
	source := string(sourceBytes)
	payload := map[string]any{"tool": map[string]any{"name": "payload"}}
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	if _, err := runner.Execute(ctx, config, source, fixturePath, payload); xerr.KindFrom(err) != xerr.KindConflict {
		t.Fatalf("source execution error = %v (kind %q), want Conflict", err, xerr.KindFrom(err))
	}
	safeExecution, err := runner.Execute(ctx, config, source, fixturePath, map[string]any{})
	if err != nil {
		t.Fatalf("source execution without colliding input failed: %v", err)
	}
	safeOutput, err := json.Marshal(safeExecution.Output)
	if err != nil {
		t.Fatalf("marshal source output: %v", err)
	}

	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "generated-binding-conflict"))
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
	if code := RunBuildWithCompiler(ctx, []string{fixturePath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled binding-conflict build returned %d", code)
	}
	conflictOutput, err := exec.CommandContext(ctx, binaryPath, "--json", `{"tool":{"name":"payload"}}`).CombinedOutput()
	if err == nil {
		t.Fatalf("generated binding-conflict executable succeeded; output:\n%s", conflictOutput)
	}
	for _, want := range []string{"Conflict:", `ambiguous bare identifier "tool"`, "runtime input has a field", "was not evaluated"} {
		if !strings.Contains(string(conflictOutput), want) {
			t.Errorf("generated binding-conflict output %q does not contain %q", conflictOutput, want)
		}
	}
	safeStdout, err := exec.CommandContext(ctx, binaryPath, "--json", `{}`).Output()
	if err != nil {
		t.Fatalf("generated executable without colliding input failed: %v\nstdout:\n%s", err, safeStdout)
	}
	var actualSafe any
	if err := json.Unmarshal(safeStdout, &actualSafe); err != nil {
		t.Fatalf("decode generated safe output: %v\nstdout:\n%s", err, safeStdout)
	}
	var expectedSafe any
	if err := json.Unmarshal(safeOutput, &expectedSafe); err != nil {
		t.Fatalf("decode source safe output: %v\nstdout:\n%s", err, safeOutput)
	}
	if !reflect.DeepEqual(actualSafe, expectedSafe) {
		t.Fatalf("source and generated safe outputs differ\nsource:    %#v\ngenerated: %#v", expectedSafe, actualSafe)
	}
}
