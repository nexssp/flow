// Package wasm provides the optional external.wasm action, backed by Wazero and WASI.
// Load Bundle explicitly or use @require github.com/nexssp/flow/extensions/external/wasm.
package wasm

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xfs"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/external"
	"github.com/nexssp/flow/extensions/external/internal/support"
)

const ID = "external-wasm"

func init() {
	compiler.Register(ID, Bundle)
}

// Bundle returns the opt-in bundle for external.wasm.
func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{
		ID: ID,
		Libraries: []action.Library{{
			Name:    ID,
			Actions: []action.AnyAction{WASM},
		}},
		ArgSchemas: compiler.DeriveArgSchemas(WASM),
		Shutdowns:  []compiler.ShutdownFunc{shutdownWASM},
	}
}

type wasmEntry struct {
	key      string
	path     string
	runtime  wazero.Runtime
	compiled wazero.CompiledModule
	active   int
	retired  bool
	lru      *list.Element
}

// wasmCacheMaxEntries bounds retained runtimes. Active entries evicted from the
// lookup cache are closed only after their last module invocation releases them.
const (
	wasmCacheMaxEntries = 32
	wasmModuleMaxBytes  = 64 << 20
)

// Wazero 1.12.0 initializes its package-level version cache without synchronization.
var wasmRuntimeInitMu sync.Mutex

var (
	wasmMu    sync.Mutex
	wasmCache = make(map[string]*wasmEntry)
	wasmLRU   list.List
)

// WASM executes a WebAssembly module compiled with WASI. The first
// call compiles the module and caches it; every call instantiates a
// fresh instance so module state does not leak between invocations.
type Request struct {
	Path  string `json:"path"`
	Input any    `json:"input"`
}

var WASM = action.New("external.wasm", func(ctx context.Context, req Request) (external.ExecResult, error) {
	if req.Path == "" {
		return external.ExecResult{}, xerr.BadRequest("wasm: 'path' parameter is required")
	}

	entry, err := acquireWASM(ctx, req.Path)
	if err != nil {
		return external.ExecResult{}, err
	}
	defer releaseWASM(ctx, entry)

	var stdin []byte
	if req.Input != nil {
		stdin = support.InputBytes(req.Input)
	}

	var stdout, stderr support.OutputCapture
	moduleConfig := wazero.NewModuleConfig().
		WithStdin(bytes.NewReader(stdin)).
		WithStdout(&stdout).
		WithStderr(&stderr).
		WithName("")

	mod, runErr := entry.runtime.InstantiateModule(ctx, entry.compiled, moduleConfig)
	if mod != nil {
		defer mod.Close(ctx)
	}

	result := external.ExecResult{
		Stdout: stdout.String(),
		Stderr: stderr.String(),
		OK:     runErr == nil,
		Output: support.DecodeJSON(stdout.String()),
	}

	if runErr == nil {
		if stdout.Truncated() || stderr.Truncated() {
			return result, support.OutputTruncatedError("wasm", stdout.Truncated(), stderr.Truncated())
		}
		return result, nil
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return result, ctxErr
	}
	exitErr := &sys.ExitError{}
	if errors.As(runErr, &exitErr) {
		result.ExitCode = int(exitErr.ExitCode())
		result.OK = false
		truncation := ""
		if stdout.Truncated() || stderr.Truncated() {
			truncation = "; " + support.OutputTruncatedError("wasm", stdout.Truncated(), stderr.Truncated()).Error()
		}
		return result, xerr.Internal(fmt.Sprintf(
			"wasm %q exited with code %d: %s%s",
			req.Path, result.ExitCode, strings.TrimSpace(result.Stderr), truncation))
	}

	if stdout.Truncated() || stderr.Truncated() {
		return result, xerr.Internal(fmt.Sprintf("wasm %q: %v; %v", req.Path, runErr,
			support.OutputTruncatedError("wasm", stdout.Truncated(), stderr.Truncated())))
	}
	return result, xerr.Internal(fmt.Sprintf("wasm %q: %v", req.Path, runErr))
}).
	Description("Execute sandboxed WebAssembly module with stdin/stdout JSON bridging").
	Tag("external", "wasm", "sandbox").
	Build()

func newWASMRuntime(ctx context.Context, config wazero.RuntimeConfig) wazero.Runtime {
	wasmRuntimeInitMu.Lock()
	defer wasmRuntimeInitMu.Unlock()
	return wazero.NewRuntimeWithConfig(ctx, config)
}

func acquireWASM(ctx context.Context, path string) (*wasmEntry, error) {
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, xerr.Validation(fmt.Sprintf("wasm: resolve %q: %v", path, err))
	}
	path = absolutePath
	data, err := readWASMModule(path)
	if err != nil {
		return nil, xerr.NotFound(fmt.Sprintf("wasm: read %q: %v", path, err))
	}
	digest := sha256.Sum256(data)
	key := path + "\x00" + hex.EncodeToString(digest[:])
	wasmMu.Lock()
	if entry, ok := wasmCache[key]; ok {
		entry.active++
		wasmLRU.MoveToFront(entry.lru)
		wasmMu.Unlock()
		return entry, nil
	}
	wasmMu.Unlock()

	runtimeConfig := wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(2048) // 128 MiB per memory (64 KiB per page).
	runtimeInstance := newWASMRuntime(ctx, runtimeConfig)
	if _, initErr := wasi_snapshot_preview1.Instantiate(ctx, runtimeInstance); initErr != nil {
		_ = runtimeInstance.Close(context.WithoutCancel(ctx))
		return nil, xerr.Internal(fmt.Sprintf("wasm: initialize WASI for %q: %v", path, initErr))
	}

	compiled, err := runtimeInstance.CompileModule(ctx, data)
	if err != nil {
		_ = runtimeInstance.Close(ctx)
		return nil, xerr.Internal(fmt.Sprintf("wasm: compile %q: %v", path, err))
	}

	candidate := &wasmEntry{key: key, path: path, runtime: runtimeInstance, compiled: compiled, active: 1}
	wasmMu.Lock()
	if entry, ok := wasmCache[key]; ok {
		entry.active++
		wasmLRU.MoveToFront(entry.lru)
		wasmMu.Unlock()
		_ = candidate.runtime.Close(context.WithoutCancel(ctx))
		return entry, nil
	}
	entry := candidate
	entry.lru = wasmLRU.PushFront(entry)
	wasmCache[key] = entry
	var closeNow []*wasmEntry
	for len(wasmCache) > wasmCacheMaxEntries {
		oldest := wasmLRU.Back()
		if oldest == nil {
			break
		}
		old, ok := oldest.Value.(*wasmEntry)
		if !ok {
			wasmLRU.Remove(oldest)
			continue
		}
		delete(wasmCache, old.key)
		wasmLRU.Remove(oldest)
		old.lru = nil
		old.retired = true
		if old.active == 0 {
			closeNow = append(closeNow, old)
		}
	}
	wasmMu.Unlock()
	for _, old := range closeNow {
		_ = old.runtime.Close(context.WithoutCancel(ctx))
	}
	return entry, nil
}

func readWASMModule(path string) ([]byte, error) {
	root, err := xfs.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	relative, err := xfs.Rel(filepath.Base(path))
	if err != nil {
		return nil, err
	}
	return readWASMModuleFromRoot(root, relative, wasmModuleMaxBytes)
}

func readWASMModuleFromRoot(root *xfs.Root, relative string, maxBytes int64) ([]byte, error) {
	file, err := root.Open(relative)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("module exceeds %d-byte limit", maxBytes)
	}
	return data, nil
}

func releaseWASM(ctx context.Context, entry *wasmEntry) {
	wasmMu.Lock()
	entry.active--
	closeNow := entry.retired && entry.active == 0
	wasmMu.Unlock()
	if closeNow {
		_ = entry.runtime.Close(context.WithoutCancel(ctx))
	}
}

// shutdownWASM disposes every cached runtime owned by the bundle. In-flight
// invocations keep their leased runtime until releaseWASM drops the final lease.
func shutdownWASM(ctx context.Context) error {
	closeCtx := context.WithoutCancel(ctx)
	var closeNow []*wasmEntry
	wasmMu.Lock()
	for key, entry := range wasmCache {
		delete(wasmCache, key)
		if entry.lru != nil {
			wasmLRU.Remove(entry.lru)
			entry.lru = nil
		}
		entry.retired = true
		if entry.active == 0 {
			closeNow = append(closeNow, entry)
		}
	}
	wasmMu.Unlock()
	var closeErrors []error
	for _, entry := range closeNow {
		if err := entry.runtime.Close(closeCtx); err != nil {
			closeErrors = append(closeErrors, fmt.Errorf("wasm: close cached runtime %q: %w", entry.path, err))
		}
	}
	return errors.Join(closeErrors...)
}
