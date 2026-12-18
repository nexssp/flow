package runner_test

import (
	"sync"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestCompilePreparedConcurrentMacroExpansion(t *testing.T) {
	cfg, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	const source = `@macro identity(value) {
  $value
}
@identity("ok")`
	prepared, err := runner.Preflight(t.Context(), cfg, source, "concurrent-macro.nflow")
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}

	const workers = 32
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			<-start
			_, compileErr := runner.CompilePrepared(t.Context(), cfg, prepared)
			errs <- compileErr
		})
	}
	close(start)
	wg.Wait()
	close(errs)
	for compileErr := range errs {
		if compileErr != nil {
			t.Errorf("CompilePrepared: %v", compileErr)
		}
	}
}
