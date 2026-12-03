package runner_test

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func BenchmarkRunSourceNoVerbosityWithoutActionAssertions(b *testing.B) {
	echo := action.New("bench.echo", func(_ context.Context, input any) (any, error) {
		return input, nil
	}).Build()
	bundles := append(native.Bundles(), compiler.Bundle{
		ID: "runner-observer-benchmark",
		Libraries: []action.Library{{
			Name:    "bench",
			Actions: []action.AnyAction{echo},
		}},
	})
	cfg, err := runner.BuildConfig(bundles)
	if err != nil {
		b.Fatalf("BuildConfig: %v", err)
	}

	var source strings.Builder
	source.WriteString("@assert: result == \"ok\"\n\"ok\"")
	for range 32 {
		source.WriteString("\n  -> bench.echo")
	}
	sourceText := source.String()
	opts := runner.Opts{Stdout: io.Discard, Stderr: io.Discard}

	b.ReportAllocs()
	for b.Loop() {
		if code := runner.RunSource(b.Context(), cfg, sourceText, "observer-benchmark.nflow", nil, opts); code != 0 {
			b.Fatalf("RunSource returned %d", code)
		}
	}
}
