package selftest

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nexssp/kernel/xctx"

	"github.com/nexssp/flow/compiler"
	flowconsole "github.com/nexssp/flow/extensions/console"
	flowrunner "github.com/nexssp/flow/runner"
)

type Status uint8

const (
	StatusPass Status = iota
	StatusFail
	StatusSkip
)

// Result is one feature's outcome.
//
// Elapsed covers the whole runner.Execute or expected compilation call. CompileAllocs and
// RunAllocs split the allocation count by phase: the compile phase is
// the compiler's cost for parsing and building this DSL fragment, the
// run phase is the actual runtime cost of the pipeline. In a feature
// like `noop` all the work is in CompileAllocs and RunAllocs is zero.
type Result struct {
	compiler.SelfTestFeature
	Section           string
	Status            Status
	Elapsed           time.Duration
	CompileAllocs     uint64
	CompileAllocBytes uint64
	RunAllocs         uint64
	RunAllocBytes     uint64
	Err               error
	AssertErrs        []error
	SkipReason        string
	Captured          []byte
}

// TotalAllocs is the per-feature sum of compile and run allocations.
func (r Result) TotalAllocs() uint64 { return r.CompileAllocs + r.RunAllocs }

// TotalAllocBytes is the per-feature sum of compile and run bytes.
func (r Result) TotalAllocBytes() uint64 { return r.CompileAllocBytes + r.RunAllocBytes }

var outputMutex sync.Mutex

// captureResult carries stdout/stderr and the output of one feature.
type captureResult struct {
	captured []byte
	output   any
	err      error
}

// captureExecution redirects stdout and stderr into a pipe for the
// duration of runFunc. Allocation measurement happens inside
// runner.Execute, not here: the phase boundaries live there.
func captureExecution(runFunc func() (any, error)) (result captureResult) {
	outputMutex.Lock()
	defer outputMutex.Unlock()

	previousStdout := os.Stdout
	previousStderr := os.Stderr
	previousLogger := slog.Default()

	pipeReader, pipeWriter, pipeErr := os.Pipe()
	if pipeErr != nil {
		output, err := runFunc()
		return captureResult{output: output, err: err}
	}

	os.Stdout = pipeWriter
	os.Stderr = pipeWriter
	slog.SetDefault(slog.New(slog.NewTextHandler(pipeWriter, nil)))

	var buffer bytes.Buffer
	doneChannel := make(chan struct{})
	go func() {
		defer close(doneChannel)
		if _, err := buffer.ReadFrom(pipeReader); err != nil {
			slog.Debug("selftest: pipe read ended early", "err", err)
		}
	}()

	defer func() {
		os.Stdout = previousStdout
		os.Stderr = previousStderr
		slog.SetDefault(previousLogger)
		_ = pipeWriter.Close()
		<-doneChannel
		_ = pipeReader.Close()
		result.captured = buffer.Bytes()
	}()

	output, err := runFunc()

	return captureResult{
		output: output,
		err:    err,
	}
}

func runSelectedFeature(ctx context.Context, cfg flowrunner.Config, feature compiler.SelfTestFeature, syntaxOnly bool) Result {
	if syntaxOnly || feature.SyntaxOnly {
		return runSyntaxFeature(ctx, cfg, feature)
	}
	return runFeature(ctx, cfg, feature)
}

// runSyntaxFeature validates preprocessing, parsing, imports, and compilation
// without invoking the compiled Flow program.
func runSyntaxFeature(ctx context.Context, cfg flowrunner.Config, feature compiler.SelfTestFeature) Result {
	started := time.Now()
	name, cleanup, err := prepareSyntaxFeatureDir(feature)
	if err != nil {
		return Result{SelfTestFeature: feature, Status: StatusFail, Err: err, Elapsed: time.Since(started)}
	}
	defer cleanup()

	execCtx := selfTestContext(ctx)
	capture := captureExecution(func() (any, error) {
		compiled, compileErr := flowrunner.Compile(execCtx, cfg, feature.DSL, name)
		return compiled, compileErr
	})
	elapsed := time.Since(started)

	if feature.ExpectCompileError != "" {
		if capture.err == nil {
			return Result{
				SelfTestFeature: feature,
				Status:          StatusFail,
				Err:             fmt.Errorf("selftest: compilation succeeded; expected an error containing %q", feature.ExpectCompileError),
				Elapsed:         elapsed,
				Captured:        capture.captured,
			}
		}
		if !strings.Contains(capture.err.Error(), feature.ExpectCompileError) {
			return Result{
				SelfTestFeature: feature,
				Status:          StatusFail,
				Err:             fmt.Errorf("selftest: compile error %w does not contain expected text %q", capture.err, feature.ExpectCompileError),
				Elapsed:         elapsed,
				Captured:        capture.captured,
			}
		}
		return Result{SelfTestFeature: feature, Status: StatusPass, Elapsed: elapsed, Captured: capture.captured}
	}
	if capture.err != nil {
		return Result{SelfTestFeature: feature, Status: StatusFail, Err: capture.err, Elapsed: elapsed, Captured: capture.captured}
	}
	return Result{SelfTestFeature: feature, Status: StatusPass, Elapsed: elapsed, Captured: capture.captured}
}

func selfTestSourceName(feature compiler.SelfTestFeature) string {
	if len(feature.Files) == 0 {
		return feature.Name
	}
	sourcePath := filepath.FromSlash(feature.Source)
	if filepath.IsLocal(sourcePath) {
		if _, staged := feature.Files[filepath.ToSlash(sourcePath)]; staged {
			return sourcePath
		}
	}
	name := filepath.Base(sourcePath)
	if name == "." || name == string(filepath.Separator) || name == "" {
		return "selftest.nflow"
	}
	return name
}

// runFeature executes one feature through the production runner with
// allocation measurement enabled. The config is built once per Run and
// passed in; the phase boundaries for allocation measurement live
// inside runner.Execute, not here.
func runFeature(ctx context.Context, cfg flowrunner.Config, feature compiler.SelfTestFeature) Result {
	started := time.Now()

	cleanup, err := prepareFeatureDir(feature)
	if err != nil {
		return Result{SelfTestFeature: feature, Status: StatusFail, Err: err, Elapsed: time.Since(started)}
	}
	defer cleanup()
	sourceName := selfTestSourceName(feature)

	execCtx := selfTestContext(ctx)
	if feature.ExpectCompileError != "" {
		capture := captureExecution(func() (any, error) {
			_, compileErr := flowrunner.Compile(execCtx, cfg, feature.DSL, sourceName)
			return nil, compileErr
		})
		elapsed := time.Since(started)
		if capture.err == nil {
			return Result{
				SelfTestFeature: feature,
				Status:          StatusFail,
				Err:             fmt.Errorf("selftest: compilation succeeded; expected an error containing %q", feature.ExpectCompileError),
				Elapsed:         elapsed,
				Captured:        capture.captured,
			}
		}
		if !strings.Contains(capture.err.Error(), feature.ExpectCompileError) {
			return Result{
				SelfTestFeature: feature,
				Status:          StatusFail,
				Err:             fmt.Errorf("selftest: compile error %w does not contain expected text %q", capture.err, feature.ExpectCompileError),
				Elapsed:         elapsed,
				Captured:        capture.captured,
			}
		}
		return Result{
			SelfTestFeature: feature,
			Status:          StatusPass,
			Elapsed:         elapsed,
			Captured:        capture.captured,
		}
	}

	capture := captureExecution(func() (any, error) {
		runCtx := flowconsole.WithStderrWriter(execCtx, os.Stderr)
		ex, err := flowrunner.Execute(runCtx, cfg, feature.DSL, sourceName, map[string]any{})
		if err != nil {
			return nil, err
		}
		return ex, nil
	})

	elapsed := time.Since(started)

	if capture.err != nil {
		if reason := selfTestSkipReason(capture.err); reason != "" {
			return Result{
				SelfTestFeature: feature,
				Status:          StatusSkip,
				SkipReason:      reason,
				Elapsed:         elapsed,
				Captured:        capture.captured,
			}
		}
		return Result{
			SelfTestFeature: feature,
			Status:          StatusFail,
			Err:             capture.err,
			Elapsed:         elapsed,
			Captured:        capture.captured,
		}
	}

	ex, ok := capture.output.(flowrunner.Execution)
	if !ok {
		return Result{
			SelfTestFeature: feature,
			Status:          StatusFail,
			Err:             fmt.Errorf("selftest: Execute returned %T, want Execution", capture.output),
			Elapsed:         elapsed,
		}
	}

	asserts, _ := ex.Meta["asserts"].([]string)
	assertPositions, _ := ex.Meta["asserts.positions"].([]compiler.Position)
	assertErrors := evalAsserts(execCtx, ex.Output, asserts, assertPositions, compiler.SymbolsFromMeta(ex.Meta))
	if len(assertErrors) > 0 {
		return Result{
			SelfTestFeature:   feature,
			Status:            StatusFail,
			Err:               assertErrors[0],
			AssertErrs:        assertErrors,
			Elapsed:           elapsed,
			CompileAllocs:     ex.CompileAllocs,
			CompileAllocBytes: ex.CompileAllocBytes,
			RunAllocs:         ex.RunAllocs,
			RunAllocBytes:     ex.RunAllocBytes,
			Captured:          capture.captured,
		}
	}

	return Result{
		SelfTestFeature:   feature,
		Status:            StatusPass,
		Elapsed:           elapsed,
		CompileAllocs:     ex.CompileAllocs,
		CompileAllocBytes: ex.CompileAllocBytes,
		RunAllocs:         ex.RunAllocs,
		RunAllocBytes:     ex.RunAllocBytes,
	}
}

// selfTestContext adds the identity and authorization context expected by
// self-test features without changing the caller's context.
func selfTestContext(ctx context.Context) context.Context {
	ctx = xctx.WithUserID(ctx, "selftest")
	ctx = xctx.WithTenantID(ctx, "selftest-tenant")
	ctx = xctx.WithRoles(ctx, []string{"admin", "system_admin"})
	ctx = xctx.WithPermissions(ctx, []string{"*"})
	return xctx.WithApprovalToken(ctx, "all")
}

// prepareFeatureDir materializes feature.Files into a temp directory
// and chdirs there so relative paths in the DSL resolve as written.
// Returns a no-op cleanup for features without Files.
func prepareFeatureDir(feature compiler.SelfTestFeature) (cleanup func(), err error) {
	if len(feature.Files) == 0 {
		return func() {}, nil
	}
	_, cleanup, err = prepareFeatureDirMode(feature, false)
	return cleanup, err
}

func prepareSyntaxFeatureDir(feature compiler.SelfTestFeature) (name string, cleanup func(), err error) {
	dir, cleanup, err := prepareFeatureDirMode(feature, true)
	if err != nil {
		return "", nil, err
	}
	base := filepath.Base(filepath.FromSlash(feature.Source))
	if filepath.IsLocal(filepath.FromSlash(feature.Source)) {
		if _, staged := feature.Files[filepath.ToSlash(filepath.FromSlash(feature.Source))]; staged {
			base = selfTestSourceName(feature)
		}
	}
	if base == "." || base == string(filepath.Separator) || base == "" {
		base = "syntax-only.nflow"
	}
	return filepath.Join(dir, base), cleanup, nil
}

func prepareFeatureDirMode(feature compiler.SelfTestFeature, forceTempDir bool) (tempDir string, cleanup func(), err error) {
	if !forceTempDir && len(feature.Files) == 0 {
		return "", func() {}, nil
	}

	tempDir, err = os.MkdirTemp("", "nflow-selftest-")
	if err != nil {
		return "", nil, err
	}

	removeAll := func() { _ = os.RemoveAll(tempDir) }

	for name, content := range feature.Files {
		if !filepath.IsLocal(name) {
			removeAll()
			return "", nil, fmt.Errorf("selftest: fixture path %q must stay within the temporary directory", name)
		}
		target := filepath.Join(tempDir, name)
		if mkErr := os.MkdirAll(filepath.Dir(target), 0o755); mkErr != nil {
			removeAll()
			return "", nil, mkErr
		}
		writeErr := os.WriteFile(target, []byte(content), 0o600)
		if writeErr != nil {
			removeAll()
			return "", nil, writeErr
		}
	}

	prevDir, err := os.Getwd()
	if err != nil {
		removeAll()
		return "", nil, err
	}
	if err := os.Chdir(tempDir); err != nil {
		removeAll()
		return "", nil, err
	}

	return tempDir, func() {
		if chErr := os.Chdir(prevDir); chErr != nil {
			slog.Warn("selftest: chdir back failed", "err", chErr)
		}
		removeAll()
	}, nil
}

func evalAsserts(ctx context.Context, result any, assertions []string, positions []compiler.Position, localSymbols map[string]compiler.SymbolNamespace) []error {
	return flowrunner.EvaluateAssertionsContextWithPositions(ctx, result, assertions, positions, localSymbols)
}
