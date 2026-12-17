package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/require"
)

const toolchainSourceBundleID = "toolchain-source-preflight-test"

func init() {
	compiler.Register(toolchainSourceBundleID, func(map[string]string) compiler.Bundle {
		return compiler.Bundle{
			ID:              toolchainSourceBundleID,
			AcceptedOptions: []string{"known"},
			SourceModules: fstest.MapFS{
				"workflows/shared.nflow": &fstest.MapFile{Data: []byte(`@nflow_version "=v1.0.1"
true
`)},
			},
			ExportedModules: []string{"workflows/shared.nflow"},
		}
	})
}

func TestToolchainPreflightCollectsExportedModuleVersionConstraint(t *testing.T) {
	path := writeToolchainPreflightSource(t, `@require toolchain-source-preflight-test v1.0.0 as source
@include source:workflows/shared.nflow AS shared
true
`)
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	constraints := collectToolchainConstraints(t, inv, path)
	if !reflect.DeepEqual(constraints, []string{"=v1.0.1"}) {
		t.Fatalf("constraints = %#v, want the imported module constraint", constraints)
	}
	matched, err := versionSatisfiesConstraints("v1.0.0", constraints)
	if err != nil {
		t.Fatal(err)
	}
	if matched {
		t.Fatal("imported module constraint unexpectedly accepts v1.0.0")
	}
}

func TestToolchainPreflightCollectsExternalBundleModuleVersionConstraint(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	moduleRoot := filepath.Join(root, "backend")
	write(filepath.Join(moduleRoot, "go.mod"), "module example.invalid/backend\ngo 1.27.5\n")
	write(filepath.Join(moduleRoot, "nexssflow", "library.go"), `package nexssflow

import (
	"embed"

	"github.com/nexssp/flow/compiler"
)

//go:embed nflows
var sourceModules embed.FS

func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{ID: "external_backend", SourceModules: sourceModules, ExportedModules: []string{"nflows/public.nflow"}}
}
`)
	write(filepath.Join(moduleRoot, "nexssflow", "nflows", "public.nflow"), "@nflow_version \"=v9.9.9\"\ntrue\n")
	path := filepath.Join(root, "consumer.nflow")
	write(path, "@require ./backend as backend\n@nflow_version \">=v1.0.0\"\n@include backend:nflows/public.nflow\ntrue\n")

	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	constraints := collectToolchainConstraints(t, inv, path)
	if !reflect.DeepEqual(constraints, []string{">=v1.0.0", "=v9.9.9"}) {
		t.Fatalf("constraints = %#v, want root and external bundle-module constraints", constraints)
	}
}

func TestToolchainPreflightKeepsLocalIncludeConstraintWithRootExternalRequirement(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "local.nflow")
	if err := os.WriteFile(child, []byte("@nflow_version \"=v1.0.2\"\ntrue\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "main.nflow")
	if err := os.WriteFile(path, []byte(`@require example.invalid/external v1.0.0 as external
@nflow_version ">=v1.0.0"
@include ./local.nflow AS local
true
`), 0o600); err != nil {
		t.Fatal(err)
	}
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	constraints := collectToolchainConstraints(t, inv, path)
	if !reflect.DeepEqual(constraints, []string{">=v1.0.0", "=v1.0.2"}) {
		t.Fatalf("constraints = %#v, want root and local include constraints", constraints)
	}
}

func TestToolchainPreflightHandlesTransitiveExternalRequirementInLocalInclude(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "child.nflow")
	if err := os.WriteFile(child, []byte(`@require example.invalid/transitive v1.0.0 as remote
@nflow_version "=v1.0.3"
true
`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "main.nflow")
	if err := os.WriteFile(path, []byte("@include ./child.nflow AS child\ntrue\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	constraints := collectToolchainConstraints(t, inv, path)
	if !reflect.DeepEqual(constraints, []string{"=v1.0.3"}) {
		t.Fatalf("constraints = %#v, want the local include constraint", constraints)
	}
}

func TestToolchainPreflightLoadsRegisteredModulesAlongsideExternalRequirements(t *testing.T) {
	path := writeToolchainPreflightSource(t, `@require toolchain-source-preflight-test v1.0.0 as source
@require example.invalid/unrelated-toolchain-dependency v1.0.0 as external
@include source:workflows/shared.nflow AS shared
true
`)
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	constraints := collectToolchainConstraints(t, inv, path)
	if !reflect.DeepEqual(constraints, []string{"=v1.0.1"}) {
		t.Fatalf("constraints = %#v, want the registered module constraint without resolving the unrelated external requirement", constraints)
	}
}

func TestToolchainPreflightKeepsRootVersionAcrossBasenameCollision(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	childPath := filepath.Join(root, "nested", "consumer.nflow")
	if err := os.WriteFile(childPath, []byte("@require example.invalid/child v1.0.0 as child\ntrue\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "consumer.nflow")
	if err := os.WriteFile(path, []byte(`@require example.invalid/external-tools v1.0.0 as external
@include ./nested/consumer.nflow AS local
@nflow_version "=v1.0.4"
true
`), 0o600); err != nil {
		t.Fatal(err)
	}
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var constraints []string
	var requirements []require.Requirement
	err = inv.host.Run(t.Context(), func(ctx context.Context) error {
		var inspectErr error
		constraints, inspectErr = collectVersionConstraints(ctx, inv, path)
		if inspectErr != nil {
			return inspectErr
		}
		requirements, inspectErr = inv.requirementsForHarness(ctx, path)
		return inspectErr
	})
	if err != nil {
		t.Fatalf("preflight/harness metadata: %v", err)
	}
	if !reflect.DeepEqual(constraints, []string{"=v1.0.4"}) {
		t.Fatalf("constraints = %#v, want root-only version metadata", constraints)
	}
	if len(requirements) != 2 || requirements[0].Import != "example.invalid/external-tools" || requirements[0].Alias != "external" || requirements[1].Import != "example.invalid/child" || requirements[1].Alias != "child" {
		t.Fatalf("harness requirements = %#v, want root and local-include requirements in source order", requirements)
	}
}

func TestToolchainPreflightDoesNotValidateFutureRegisteredOptions(t *testing.T) {
	path := writeToolchainPreflightSource(t, `@nflow_version ">=9.0.0"
@require toolchain-source-preflight-test v1.0.0 as source {
  future_option: "accepted-by-newer-toolchain"
}
@include source:workflows/shared.nflow AS shared
true
`)
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	constraints := collectToolchainConstraints(t, inv, path)
	if !reflect.DeepEqual(constraints, []string{">=9.0.0", "=v1.0.1"}) {
		t.Fatalf("constraints = %#v, want root and exported-module constraints", constraints)
	}
}

func TestToolchainPreflightDoesNotLoadUnrequiredRegisteredSourceModules(t *testing.T) {
	path := writeToolchainPreflightSource(t, `@include toolchain-source-preflight-test:workflows/shared.nflow AS shared
true
`)
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var collectErr error
	err = inv.host.Run(t.Context(), func(ctx context.Context) error {
		_, collectErr = collectVersionConstraints(ctx, inv, path)
		return collectErr
	})
	if err == nil || !strings.Contains(err.Error(), "requires a loaded @require bundle") {
		t.Fatalf("collectVersionConstraints error = %v, want missing @require bundle error", err)
	}
}

func TestToolchainPreflightDoesNotReinstantiateNativeBundleWithoutSourceModules(t *testing.T) {
	id := nextToolchainPreflightBundleID()
	var factoryCalls atomic.Int32
	compiler.Register(id, func(map[string]string) compiler.Bundle {
		factoryCalls.Add(1)
		return compiler.Bundle{ID: id}
	})
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inv.nativeBundles(); err != nil {
		t.Fatal(err)
	}
	inv.native = append(inv.native, compiler.Bundle{ID: id})
	path := writeToolchainPreflightSource(t, fmt.Sprintf("@require %s v1.0.0\ntrue\n", id))
	if constraints := collectToolchainConstraints(t, inv, path); len(constraints) != 0 {
		t.Fatalf("constraints = %#v, want none", constraints)
	}
	if got := factoryCalls.Load(); got != 0 {
		t.Fatalf("factory calls = %d, want 0 for an already-present native bundle", got)
	}
}

func TestToolchainPreflightShutsDownTemporaryBundleAfterSuccessfulPreprocess(t *testing.T) {
	id := nextToolchainPreflightBundleID()
	state := registerTrackedToolchainSourceBundle(t, id, map[string]string{
		"workflows/shared.nflow": "@nflow_version \"=v1.0.5\"\ntrue\n",
	})
	path := writeToolchainPreflightSource(t, fmt.Sprintf(`@require %s v1.0.0 as source
@include source:workflows/shared.nflow AS shared
true
`, id))
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	constraints := collectToolchainConstraints(t, inv, path)
	if !reflect.DeepEqual(constraints, []string{"=v1.0.5"}) {
		t.Fatalf("constraints = %#v, want the imported module constraint", constraints)
	}
	assertTrackedPreflightCleanup(t, state)
}

func TestToolchainPreflightShutsDownTemporaryBundleAfterPreprocessError(t *testing.T) {
	id := nextToolchainPreflightBundleID()
	state := registerTrackedToolchainSourceBundle(t, id, map[string]string{
		"workflows/broken.nflow": "@include source:../escape.nflow AS invalid\ntrue\n",
	})
	path := writeToolchainPreflightSource(t, fmt.Sprintf(`@require %s v1.0.0 as source
@include source:workflows/broken.nflow AS broken
true
`, id))
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var collectErr error
	runErr := inv.host.Run(t.Context(), func(ctx context.Context) error {
		_, collectErr = collectVersionConstraints(ctx, inv, path)
		return collectErr
	})
	if runErr == nil || collectErr == nil {
		t.Fatalf("collectVersionConstraints error = %v, host error = %v; want preprocessing error", collectErr, runErr)
	}
	if !errors.Is(collectErr, fs.ErrInvalid) && !strings.Contains(collectErr.Error(), "invalid bundle module path") {
		t.Fatalf("preprocessing error = %v, want invalid bundle module path", collectErr)
	}
	assertTrackedPreflightCleanup(t, state)
}

func TestToolchainPreflightMatchesInjectedBundleByAlias(t *testing.T) {
	state := newTrackedToolchainSourceState()
	bundle := compiler.Bundle{
		ID:              "toolchain-injected-source",
		Alias:           "injected_source",
		SourceModules:   trackedToolchainSourceFS{backing: fstest.MapFS{"workflows/shared.nflow": &fstest.MapFile{Data: []byte("@nflow_version \"=v1.0.6\"\ntrue\n")}}, state: state},
		ExportedModules: []string{"workflows/shared.nflow"},
		Shutdowns: []compiler.ShutdownFunc{func(context.Context) error {
			state.shutdownCalls.Add(1)
			state.closed.Store(true)
			return nil
		}},
	}
	inv, err := newNativeInvocation([]compiler.Bundle{bundle}, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := writeToolchainPreflightSource(t, `@require example.invalid/other v1.0.0 as injected_source
@include injected_source:workflows/shared.nflow AS shared
true
`)
	constraints := collectToolchainConstraints(t, inv, path)
	if !reflect.DeepEqual(constraints, []string{"=v1.0.6"}) {
		t.Fatalf("constraints = %#v, want the injected bundle's module constraint", constraints)
	}
	if got := state.reads.Load(); got == 0 {
		t.Fatal("injected source modules were not read")
	}
	if got := state.shutdownCalls.Load(); got != 1 {
		t.Fatalf("injected bundle shutdown calls = %d, want 1 at host shutdown", got)
	}
}

func TestToolchainPreflightDoesNotExposeUnrequiredInjectedSourceModules(t *testing.T) {
	state := newTrackedToolchainSourceState()
	bundle := compiler.Bundle{
		ID:              "toolchain-unrequired-injected-source",
		Alias:           "unrequired_source",
		SourceModules:   trackedToolchainSourceFS{backing: fstest.MapFS{"workflows/shared.nflow": &fstest.MapFile{Data: []byte("@nflow_version \"=v1.0.7\"\ntrue\n")}}, state: state},
		ExportedModules: []string{"workflows/shared.nflow"},
	}
	inv, err := newNativeInvocation([]compiler.Bundle{bundle}, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := writeToolchainPreflightSource(t, `@include unrequired_source:workflows/shared.nflow AS shared
true
`)
	var collectErr error
	err = inv.host.Run(t.Context(), func(ctx context.Context) error {
		_, collectErr = collectVersionConstraints(ctx, inv, path)
		return collectErr
	})
	if err == nil || !strings.Contains(err.Error(), "requires a loaded @require bundle") {
		t.Fatalf("collectVersionConstraints error = %v, want missing @require bundle error", err)
	}
	if got := state.reads.Load(); got != 0 {
		t.Fatalf("unrequired injected source read calls = %d, want 0", got)
	}
}

type trackedToolchainSourceState struct {
	factoryCalls  atomic.Int32
	reads         atomic.Int32
	shutdownCalls atomic.Int32
	closed        atomic.Bool
}

type trackedToolchainSourceFS struct {
	backing fs.FS
	state   *trackedToolchainSourceState
}

func (source trackedToolchainSourceFS) Open(name string) (fs.File, error) {
	if source.state.closed.Load() {
		return nil, errors.New("source modules closed before preprocessing finished")
	}
	source.state.reads.Add(1)
	return source.backing.Open(name)
}

func nextToolchainPreflightBundleID() string {
	return fmt.Sprintf("toolchain-source-preflight-test-%d", toolchainPreflightBundleSequence.Add(1))
}

var toolchainPreflightBundleSequence atomic.Uint64

func newTrackedToolchainSourceState() *trackedToolchainSourceState {
	return &trackedToolchainSourceState{}
}

func registerTrackedToolchainSourceBundle(t *testing.T, id string, files map[string]string) *trackedToolchainSourceState {
	t.Helper()
	state := newTrackedToolchainSourceState()
	backing := make(fstest.MapFS, len(files))
	for name, source := range files {
		backing[name] = &fstest.MapFile{Data: []byte(source)}
	}
	compiler.Register(id, func(map[string]string) compiler.Bundle {
		state.factoryCalls.Add(1)
		return compiler.Bundle{
			ID:              id,
			SourceModules:   trackedToolchainSourceFS{backing: backing, state: state},
			ExportedModules: []string{"workflows/shared.nflow", "workflows/broken.nflow"},
			Shutdowns: []compiler.ShutdownFunc{func(context.Context) error {
				state.shutdownCalls.Add(1)
				if state.reads.Load() == 0 {
					return errors.New("preflight bundle shut down before source module read")
				}
				state.closed.Store(true)
				return nil
			}},
		}
	})
	return state
}

func assertTrackedPreflightCleanup(t *testing.T, state *trackedToolchainSourceState) {
	t.Helper()
	if got := state.factoryCalls.Load(); got != 1 {
		t.Fatalf("factory calls = %d, want 1", got)
	}
	if got := state.reads.Load(); got == 0 {
		t.Fatal("source module was not read before cleanup")
	}
	if got := state.shutdownCalls.Load(); got != 1 {
		t.Fatalf("shutdown calls = %d, want 1", got)
	}
	if !state.closed.Load() {
		t.Fatal("temporary source bundle was not shut down")
	}
}

func writeToolchainPreflightSource(t *testing.T, source string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "consumer.nflow")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func collectToolchainConstraints(t *testing.T, inv *invocation, path string) []string {
	t.Helper()
	var constraints []string
	err := inv.host.Run(t.Context(), func(ctx context.Context) error {
		var collectErr error
		constraints, collectErr = collectVersionConstraints(ctx, inv, path)
		return collectErr
	})
	if err != nil {
		t.Fatalf("collectVersionConstraints: %v", err)
	}
	return constraints
}
