package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/require"
)

func TestFmtWriteAcceptsTypedPipelineSignature(t *testing.T) {
	original := []byte("@schema TaskRequest {\n  Name string `json:\"name\"`\n}\n\n@pipeline create_task(request: TaskRequest) {\n  runtime.noop\n}\n")
	path := filepath.Join(t.TempDir(), "shared-schema.nflow")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
	}

	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatalf("newNativeInvocation: %v", err)
	}
	code := runInvocation(context.Background(), inv, func(ctx context.Context) int {
		return runFmt(ctx, inv, []string{"--write", path})
	})
	if code != 0 {
		t.Fatal("fmt --write rejected a valid typed @pipeline signature")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile after fmt --write: %v", err)
	}
	if !bytes.Contains(after, []byte("@pipeline create_task(request: TaskRequest) {")) {
		t.Fatalf("fmt --write removed the typed pipeline signature: %q", after)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o640 {
			t.Fatalf("fmt --write permission bits = %04o, want 0640", got)
		}
	}
}

func TestFmtWriteRejectsSymlinkedSource(t *testing.T) {
	original := []byte("runtime.noop")
	root := t.TempDir()
	target := filepath.Join(root, "target.nflow")
	link := filepath.Join(root, "linked.nflow")
	if err := os.WriteFile(target, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatalf("newNativeInvocation: %v", err)
	}
	ctx := context.Background()
	formatter, err := formatterFor(ctx, inv, string(original), link)
	if err != nil {
		t.Fatalf("formatterFor: %v", err)
	}
	formatted, err := formatter.Format(ctx, string(original), link)
	if err != nil {
		t.Fatalf("Format: %v", err)
	}
	if formatted == string(original) {
		t.Fatal("test source is already formatted; expected --write to reach the atomic write")
	}

	if err := formatFile(ctx, inv, link, fmtWrite); err == nil {
		t.Fatal("fmt --write accepted a symlinked source")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("symlink target changed to %q, want original %q", got, original)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("fmt --write replaced the symlink entry")
	}
}

func TestFmtUsesRequiredPrimaryExtensionsForFilesAndStdin(t *testing.T) {
	const bundleID = "cli-fmt-custom-primary"
	bundle := compiler.Bundle{
		ID:        bundleID,
		Primaries: []compiler.PrimaryExtension{lspTestPrimary{}},
	}
	source := "@require " + bundleID + "\nlsp_test true\n"

	t.Run("file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "custom-primary.nflow")
		if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		inv, err := newNativeInvocation([]compiler.Bundle{bundle}, []string{bundleID})
		if err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code := captureLintOutput(t, func() int {
			return runInvocation(context.Background(), inv, func(ctx context.Context) int {
				return runFmt(ctx, inv, []string{path})
			})
		})
		if code != 0 || stderr != "" || !strings.Contains(stdout, "lsp_test true") {
			t.Fatalf("fmt file with required primary: code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("stdin", func(t *testing.T) {
		input, err := os.CreateTemp(t.TempDir(), "stdin-*.nflow")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := input.WriteString(source); err != nil {
			t.Fatal(err)
		}
		if _, err := input.Seek(0, 0); err != nil {
			t.Fatal(err)
		}
		previousStdin := os.Stdin
		os.Stdin = input
		defer func() { os.Stdin = previousStdin; _ = input.Close() }()

		inv, err := newNativeInvocation([]compiler.Bundle{bundle}, []string{bundleID})
		if err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code := captureLintOutput(t, func() int {
			return runInvocation(context.Background(), inv, func(ctx context.Context) int {
				return runFmt(ctx, inv, []string{"--stdin"})
			})
		})
		if code != 0 || stderr != "" || !strings.Contains(stdout, "lsp_test true") {
			t.Fatalf("fmt stdin with required primary: code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}

func TestFmtUsesSharedHarnessForNamedExternalRequirements(t *testing.T) {
	path := filepath.Join(t.TempDir(), "external.nflow")
	if err := os.WriteFile(path, []byte("@require example.com/acme/format v1.2.3\ntrue\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	sourceRoot := t.TempDir()
	options := fmtOptions{writeMode: true, sourceRoot: sourceRoot, files: []string{path}}
	var (
		ensuredRequirements  []require.Requirement
		ensuredFiles         []string
		executedRequirements []require.Requirement
		executedArgs         []string
		code                 int
		handled              bool
	)
	ensure := func(_ context.Context, requirements []require.Requirement, files ...string) (string, []require.Requirement, error) {
		ensuredRequirements = append([]require.Requirement(nil), requirements...)
		ensuredFiles = append([]string(nil), files...)
		return "cached-test-harness", requirements, nil
	}
	execute := func(_ context.Context, binary string, args []string, requirements []require.Requirement) int {
		if binary != "cached-test-harness" {
			t.Errorf("harness binary = %q, want cached-test-harness", binary)
		}
		executedRequirements = append([]require.Requirement(nil), requirements...)
		executedArgs = append([]string(nil), args...)
		return 17
	}
	err = inv.host.Run(t.Context(), func(ctx context.Context) error {
		code, handled = formatWithExternalHarnessUsing(ctx, inv, []string{"--write", "--source-root", sourceRoot, path}, options, ensure, execute)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !handled || code != 17 {
		t.Fatalf("external fmt handoff: handled=%t code=%d, want true and 17", handled, code)
	}
	if len(ensuredRequirements) != 1 || ensuredRequirements[0].Import != "example.com/acme/format" || ensuredRequirements[0].Version != "v1.2.3" {
		t.Fatalf("harness requirements = %#v, want example.com/acme/format@v1.2.3", ensuredRequirements)
	}
	if len(executedRequirements) != 1 || executedRequirements[0].Import != "example.com/acme/format" || executedRequirements[0].Version != "v1.2.3" {
		t.Fatalf("executed runtime requirements = %#v, want example.com/acme/format@v1.2.3", executedRequirements)
	}
	if len(ensuredFiles) != 1 || ensuredFiles[0] != path {
		t.Fatalf("harness source files = %#v, want [%q]", ensuredFiles, path)
	}
	if len(executedArgs) != 5 || executedArgs[0] != "fmt" || executedArgs[1] != "--write" || executedArgs[2] != "--source-root" || executedArgs[3] != sourceRoot || executedArgs[4] != path {
		t.Fatalf("harness fmt arguments = %#v, want [fmt --write --source-root %s %s]", executedArgs, sourceRoot, path)
	}
}

func TestFmtStdinResolvesRelativeRequireFromWorkingDirectory(t *testing.T) {
	const bundleID = "cli-fmt-relative-require-primary"
	moduleRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(moduleRoot, "go.mod"), []byte("module example.com/fmtstdin\n\ngo 1.26.9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(moduleRoot, "relative", bundleID), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(moduleRoot)

	bundle := compiler.Bundle{
		ID:        bundleID,
		Primaries: []compiler.PrimaryExtension{lspTestPrimary{}},
	}
	inv, err := newNativeInvocation([]compiler.Bundle{bundle}, nil)
	if err != nil {
		t.Fatal(err)
	}
	input, err := os.CreateTemp(t.TempDir(), "stdin-*.nflow")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := input.WriteString("@require ./relative/" + bundleID + "\nlsp_test true\n"); err != nil {
		_ = input.Close()
		t.Fatal(err)
	}
	if _, err := input.Seek(0, 0); err != nil {
		_ = input.Close()
		t.Fatal(err)
	}
	previousStdin := os.Stdin
	os.Stdin = input
	t.Cleanup(func() {
		os.Stdin = previousStdin
		_ = input.Close()
	})

	stdout, stderr, code := captureLintOutput(t, func() int {
		return runInvocation(context.Background(), inv, func(ctx context.Context) int {
			return runFmt(ctx, inv, []string{"--stdin"})
		})
	})
	if code != 0 || stderr != "" || !strings.Contains(stdout, "lsp_test true") {
		t.Fatalf("fmt stdin with relative @require: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestFmtSourceRootAllowsRepositoryLevelIncludesAndToolchainPreflight(t *testing.T) {
	root := t.TempDir()
	mainDir := filepath.Join(root, "tests", "fixtures", "nflows")
	if err := os.MkdirAll(mainDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "nflows"), 0o700); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(mainDir, "runtime.nflow")
	if err := os.WriteFile(main, []byte("@include ../../../nflows/render.nflow\nruntime.noop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "nflows", "render.nflow"), []byte("runtime.noop\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if code, handled := maybeLaunchToolchainWithIO(t.Context(), inv, []string{"fmt", "--check", "--source-root", root, main}, io.Discard); code != 0 || handled {
		t.Fatalf("toolchain preflight with --source-root: code=%d handled=%t", code, handled)
	}
	stdout, stderr, code := captureLintOutput(t, func() int {
		return runInvocation(t.Context(), inv, func(ctx context.Context) int {
			return runFmt(ctx, inv, []string{"--check", "--source-root", root, main})
		})
	})
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("fmt with explicit source root: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	defaultInv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, stderr, code = captureLintOutput(t, func() int {
		return runInvocation(t.Context(), defaultInv, func(ctx context.Context) int {
			return runFmt(ctx, defaultInv, []string{"--check", main})
		})
	})
	if code == 0 || !strings.Contains(stderr, "escapes source root") {
		t.Fatalf("fmt without explicit source root: code=%d stderr=%q, want the existing containment error", code, stderr)
	}
}

func TestFmtSourceRootRejectsEntryOutsideRoot(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "outside.nflow")
	if err := os.WriteFile(outside, []byte("runtime.noop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := captureLintOutput(t, func() int {
		return runInvocation(t.Context(), inv, func(ctx context.Context) int {
			return runFmt(ctx, inv, []string{"--check", "--source-root", root, outside})
		})
	})
	if code != 2 || stdout != "" || !strings.Contains(stderr, "outside source root") {
		t.Fatalf("fmt with out-of-root entry: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestFmtSourceRootPreflightErrorMatchesCommandError(t *testing.T) {
	notDirectory := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(notDirectory, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--source-root", notDirectory, filepath.Join(t.TempDir(), "entry.nflow")}
	_, directError, directCode := captureLintOutput(t, func() int {
		return runFmt(t.Context(), nil, args)
	})
	_, preflightError, preflightCode := captureLintOutput(t, func() int {
		code, handled := maybeLaunchToolchainWithIO(t.Context(), nil, append([]string{"fmt"}, args...), io.Discard)
		if !handled {
			t.Fatal("toolchain preflight did not handle the invalid source root")
		}
		return code
	})
	if directCode != 2 || preflightCode != directCode || preflightError != directError {
		t.Fatalf("fmt root errors differ: direct=(%d,%q) preflight=(%d,%q)", directCode, directError, preflightCode, preflightError)
	}
}

func TestFmtUsesSharedHelpArgumentConvention(t *testing.T) {
	stdout, stderr, code := captureLintOutput(t, func() int {
		return runFmt(context.Background(), nil, []string{flagHelpWord})
	})
	if code != 0 || stderr != "" || !strings.Contains(stdout, "nflow fmt") {
		t.Fatalf("fmt help result: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	stdout, stderr, code = captureLintOutput(t, func() int {
		return runFmt(context.Background(), nil, []string{"source.nflow", flagHelp})
	})
	if code != 2 || stdout != "" || !strings.Contains(stderr, "unknown flag") {
		t.Fatalf("help after a positional argument: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestFmtMigrateRewritesLegacyBlocks(t *testing.T) {
	legacy := "@pipeline work\n  runtime.noop\n@end\n\n@go action greet\nfunc Greet() {}\n@end\n"
	want := "@pipeline work {\n  runtime.noop\n}\n\n@go action greet\nfunc Greet() {}\n@end\n"
	path := filepath.Join(t.TempDir(), "legacy.nflow")
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateFile(path, fmtCheck); err == nil || !strings.Contains(err.Error(), "legacy @end blocks remain") {
		t.Fatalf("migrate --check error = %v, want legacy-blocks-remain failure", err)
	}
	if err := migrateFile(path, fmtWrite); err != nil {
		t.Fatalf("migrate --write: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != want {
		t.Fatalf("migrated file =\n%s\nwant\n%s", after, want)
	}
	if err := migrateFile(path, fmtCheck); err != nil {
		t.Fatalf("migrate --check after write: %v", err)
	}
	options, err := parseFmtOptions([]string{"--migrate", "--write", path})
	if err != nil || !options.migrate || !options.writeMode {
		t.Fatalf("parseFmtOptions(--migrate) = %+v, %v", options, err)
	}
}
