package builder

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestGeneratedMainImportsCLIBinderOnlyWhenDeclared(t *testing.T) {
	const minimalSource = "@require runtime\nruntime.noop"
	minimal := compileCodegenSource(t, minimalSource)
	minimalProgram, err := generateKernelProgram(minimalSource, minimal, "minimal.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram minimal: %v", err)
	}
	minimalMain, err := buildGeneratedMain(nil, nil, "minimal.nflow", false, minimalProgram.cli)
	if err != nil {
		t.Fatalf("buildGeneratedMain minimal: %v", err)
	}
	if strings.Contains(minimalMain, "runner/generatedcli") || strings.Contains(minimalMain, "generatedcli.") {
		t.Fatalf("minimal generated main imports or uses the CLI binder:\n%s", minimalMain)
	}

	const cliSource = `@require runtime
@config {
  greeting: "hello" :cli="g,greeting" :desc="Greeting text"
}
runtime.noop ( value: @config.greeting, name: @flag.name )
`
	compiled := compileCodegenSource(t, cliSource)
	program, err := generateKernelProgram(cliSource, compiled, "cli.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram cli: %v", err)
	}
	if len(program.cli.Flags) != 2 {
		t.Fatalf("generated CLI flags = %#v, want greeting and name", program.cli.Flags)
	}
	mainSource, err := buildGeneratedMain(nil, nil, "cli.nflow", false, program.cli)
	if err != nil {
		t.Fatalf("buildGeneratedMain cli: %v", err)
	}
	for _, want := range []string{
		`generatedcli "github.com/nexssp/flow/runner/generatedcli"`,
		`var generatedCLI = generatedcli.Definition{`,
		`{Name: "greeting", Aliases: []string{"greeting", "g"}, Type: "string", Usage: "Greeting text", Default: "hello", Required: false, Config: true}`,
		`{Name: "name", Aliases: []string{"name"}, Type: "string", Usage: "", Default: "", Required: true, Config: false}`,
		`--preserve-stdin`,
	} {
		if !strings.Contains(mainSource, want) {
			t.Errorf("generated main missing %q:\n%s", want, mainSource)
		}
	}
}

func TestGeneratedCLICommandsAreStaticDefinitions(t *testing.T) {
	program := generatedCLIProgram{}
	program.collectCommands(map[string]generatedPipelineDefinition{
		"pipeline.hello": {Modifiers: []string{`cli=hello|hi:Greet someone`}},
		"pipeline.root":  {Modifiers: []string{`cli-root=Default command`}},
	})
	if len(program.Commands) != 2 {
		t.Fatalf("collected commands = %#v, want hello and root", program.Commands)
	}
	mainSource, err := buildGeneratedMain(nil, nil, "commands.nflow", false, program)
	if err != nil {
		t.Fatalf("buildGeneratedMain commands: %v", err)
	}
	for _, want := range []string{
		`generatedcli "github.com/nexssp/flow/runner/generatedcli"`,
		`{Name: "hello", Aliases: []string{"hi"}, Description: "Greet someone", Default: false}`,
		`{Name: "", Aliases: []string{}, Description: "Default command", Default: true}`,
		`hello, hi`,
		`--flow-help`,
	} {
		if !strings.Contains(mainSource, want) {
			t.Errorf("generated command main missing %q:\n%s", want, mainSource)
		}
	}
}

func TestGeneratedCLIValidationRejectsConflicts(t *testing.T) {
	for _, test := range []struct {
		name   string
		source string
		want   string
	}{
		{
			name: "duplicate flag alias",
			source: `@require runtime
@config {
  first: "a" :cli="x"
  second: "b" :cli="x"
}
runtime.noop(value: @config.first)
`,
			want: "CLI flag aliases conflict",
		},
		{
			name: "built-in flag alias",
			source: `@require runtime
@config {
  json: "a" :cli="j"
}
runtime.noop(value: @config.json)
`,
			want: `alias "json" conflicts with a built-in nflow option`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			compiled := compileCodegenSource(t, test.source)
			if _, err := generateKernelProgram(test.source, compiled, "cli.nflow"); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("generateKernelProgram error = %v, want substring %q", err, test.want)
			}
		})
	}
	program := generatedCLIProgram{}
	program.collectCommands(map[string]generatedPipelineDefinition{
		"pipeline.a": {Modifiers: []string{`cli=a|x:First`}},
		"pipeline.b": {Modifiers: []string{`cli=b|x:Second`}},
	})
	if err := program.validate(); err == nil || !strings.Contains(err.Error(), "CLI command aliases conflict") {
		t.Fatalf("command alias conflict error = %v", err)
	}
}

func buildDefaultForCLITest(t *testing.T, source string) string {
	t.Helper()
	workDir := t.TempDir()
	flowPath := filepath.Join(workDir, "cli.nflow")
	if err := os.WriteFile(flowPath, []byte(source), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	binaryPath := ensureExeSuffix(filepath.Join(workDir, "cli-flow"))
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
	if code := RunBuildWithCompiler(t.Context(), []string{flowPath, "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("default nflow build returned %d", code)
	}
	return binaryPath
}

func runCLITestBinary(t *testing.T, binaryPath, stdin string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	command := exec.CommandContext(t.Context(), binaryPath, args...)
	if stdin != "" {
		command.Stdin = strings.NewReader(stdin)
	}
	var out, errOut bytes.Buffer
	command.Stdout, command.Stderr = &out, &errOut
	err := command.Run()
	code = 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run generated CLI binary: %v", err)
		}
		code = exitErr.ExitCode()
	}
	return out.String(), errOut.String(), code
}

func TestRunBuildPrecompiledCLIBindsStaticFlagsAndArguments(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled CLI build integration test in short mode")
	}
	const source = `@require runtime
@config {
  greeting: "hello" :cli="g,greeting" :desc="Greeting text"
  retries: 3 :cli="r,retries" :desc="Max attempts"
}
runtime.noop ( value: @config.greeting, flag: @flag.name, arg: @arg.1 )
`
	binaryPath := buildDefaultForCLITest(t, source)

	stdout, stderr, code := runCLITestBinary(t, binaryPath, "", "--json", "--name=Ada", "--greeting=hi", "--retries=5", "Alice")
	if code != 0 || strings.TrimSpace(stdout) != `{"arg":"Alice","flag":"Ada","value":"hi"}` {
		t.Fatalf("flag run code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runCLITestBinary(t, binaryPath, "", "--json", "--name", "Ada", "-g", "hi", "Alice")
	if code != 0 || strings.TrimSpace(stdout) != `{"arg":"Alice","flag":"Ada","value":"hi"}` {
		t.Fatalf("short/separated flag run code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runCLITestBinary(t, binaryPath, "", "--json", "--name=Ada", "Alice")
	if code != 0 || strings.TrimSpace(stdout) != `{"arg":"Alice","flag":"Ada","value":"hello"}` {
		t.Fatalf("default config run code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runCLITestBinary(t, binaryPath, "piped input is preserved", "--json", "--preserve-stdin", "--name=Ada", "Alice")
	if code != 0 || strings.TrimSpace(stdout) != `{"arg":"Alice","flag":"Ada","value":"hello"}` {
		t.Fatalf("--preserve-stdin run code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	_, stderr, code = runCLITestBinary(t, binaryPath, "", "--json", "Alice")
	if code != 2 || !strings.Contains(stderr, "missing required @flag.name") || !strings.Contains(stderr, "provided: none") {
		t.Fatalf("missing required flag code=%d stderr=%q", code, stderr)
	}
	_, stderr, code = runCLITestBinary(t, binaryPath, "", "--json", "--name=Ada")
	if code != 2 || !strings.Contains(stderr, "missing required positional argument 1") {
		t.Fatalf("missing positional code=%d stderr=%q", code, stderr)
	}
	_, stderr, code = runCLITestBinary(t, binaryPath, "", "--json", "--unknown=x", "--name=Ada", "Alice")
	if code != 2 || !strings.Contains(stderr, "unknown flag: -unknown") {
		t.Fatalf("unknown flag code=%d stderr=%q", code, stderr)
	}
	stdout, stderr, code = runCLITestBinary(t, binaryPath, "", "--help")
	if code != 0 {
		t.Fatalf("help code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"--greeting, -g", "--name <string> (required)", "arg1 (required)", "--preserve-stdin"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("help output missing %q:\n%s", want, stdout)
		}
	}
}

func TestRunBuildPrecompiledConfigOverrideInProjection(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled config CLI projection build in short mode")
	}
	const source = `@require runtime
@config {
  greeting: "hello" :cli="g,greeting"
}
{ message: @config.greeting } -> runtime.noop
`
	binaryPath := buildDefaultForCLITest(t, source)
	stdout, stderr, code := runCLITestBinary(t, binaryPath, "", "--json", "--greeting=hi")
	if code != 0 || strings.TrimSpace(stdout) != `{"message":"hi"}` {
		t.Fatalf("override projection code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runCLITestBinary(t, binaryPath, "", "--json")
	if code != 0 || strings.TrimSpace(stdout) != `{"message":"hello"}` {
		t.Fatalf("default projection code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestRunBuildPrecompiledConfigOverrideInIfAndAssert(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled config CLI expression build in short mode")
	}
	const source = `@require runtime
@config {
  mode: "slow" :cli="mode"
}
assert(@config.mode == "fast", "expected fast mode") -> runtime.noop -> if (@config.mode == "fast") {
  { branch: "fast" }
} else {
  { branch: "slow" }
}
`
	binaryPath := buildDefaultForCLITest(t, source)
	stdout, stderr, code := runCLITestBinary(t, binaryPath, "", "--json", "--mode=fast")
	if code != 0 || strings.TrimSpace(stdout) != `{"branch":"fast"}` {
		t.Fatalf("override if/assert code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	_, stderr, code = runCLITestBinary(t, binaryPath, "", "--json")
	if code == 0 || !strings.Contains(stderr, "expected fast mode") {
		t.Fatalf("default config if/assert code=%d stderr=%q", code, stderr)
	}
}

func TestRunBuildPrecompiledFlagValuesAndQuotedFallback(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled flag fallback build in short mode")
	}
	directBinary := buildDefaultForCLITest(t, "@require runtime\n@flag.key\n")
	stdout, stderr, code := runCLITestBinary(t, directBinary, "", "--json", "--key=direct")
	if code != 0 || strings.TrimSpace(stdout) != `direct` {
		t.Fatalf("direct flag code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	_, stderr, code = runCLITestBinary(t, directBinary, "", "--json")
	if code != 2 || !strings.Contains(stderr, "missing required @flag.key") {
		t.Fatalf("direct missing flag code=%d stderr=%q", code, stderr)
	}

	fallbackBinary := buildDefaultForCLITest(t, "@require runtime\nruntime.noop(value: \"@flag.key ?? \\\"fallback\\\"\")\n")
	stdout, stderr, code = runCLITestBinary(t, fallbackBinary, "", "--json")
	if code != 0 || strings.TrimSpace(stdout) != `{"value":"fallback"}` {
		t.Fatalf("fallback default code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runCLITestBinary(t, fallbackBinary, "", "--json", "--key=provided")
	if code != 0 || strings.TrimSpace(stdout) != `{"value":"provided"}` {
		t.Fatalf("fallback provided code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestGeneratedCLIValidationRejectsUndispatchedCommands(t *testing.T) {
	for _, test := range []struct {
		name, source, want string
	}{
		{
			name: "multiple commands",
			source: `@require runtime
@pipeline hello
  :cli="hello|hi:Greet someone"
  runtime.noop
@end
@pipeline version
  :cli="version|--version:Show application version"
  runtime.noop
@end
pipeline.hello
`,
			want: "does not support multiple :cli commands",
		},
		{
			name: "command on non-root pipeline",
			source: `@require runtime
@pipeline hello
  :cli="hello|hi:Greet someone"
  runtime.noop
@end
runtime.noop
`,
			want: "cannot dispatch :cli command \"hello\"",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			compiled := compileCodegenSource(t, test.source)
			if _, err := generateKernelProgram(test.source, compiled, "commands.nflow"); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("generateKernelProgram error = %v, want substring %q", err, test.want)
			}
		})
	}
}

func TestRunBuildPrecompiledCLICommandMetadata(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled command metadata build in short mode")
	}
	const source = `@require runtime
@pipeline version
  :cli="version|--version:Show application version"
  { command: "version" }
@end
pipeline.version
`
	binaryPath := buildDefaultForCLITest(t, source)
	stdout, stderr, code := runCLITestBinary(t, binaryPath, "", "--help")
	if code != 0 || !strings.Contains(stdout, "version, --version") || !strings.Contains(stdout, "Show application version") {
		t.Fatalf("command help code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	for _, args := range [][]string{
		{"--json", "version"},
		{"--json", "--version"},
	} {
		stdout, stderr, code = runCLITestBinary(t, binaryPath, "", args...)
		if code != 0 || strings.TrimSpace(stdout) != `{"command":"version"}` {
			t.Fatalf("declared command %v code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}
}
