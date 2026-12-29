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
	"time"

	"github.com/nexssp/flow/compiler"
	flowrequire "github.com/nexssp/flow/extensions/require"
	flowresilience "github.com/nexssp/flow/extensions/resilience"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestRunBuildPrecompiledResilienceOptionsMatchSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled resilience parity build in short mode")
	}
	checkoutOptions := map[string]string{
		"default_max": "2", "backoff": "constant", "min_backoff": "1ms", "max_backoff": "1ms",
		"retry_all": "false", "failure_threshold": "3", "reset_timeout": "30s",
	}
	for _, tc := range []struct {
		name    string
		payload string
		options map[string]string
	}{
		{
			name:    "checkout_degraded.nflow",
			payload: `{"order_id":"SO-2049","sku":"USB-C-02","quantity":3,"currency":"USD"}`,
			options: checkoutOptions,
		},
		{
			name:    "checkout_profile.nflow",
			payload: `{"order_id":"SO-2048","sku":"NOTEBOOK-01","quantity":2,"currency":"USD"}`,
			options: checkoutOptions,
		},
		{
			name:    "quote_breaker_fallback.nflow",
			payload: `{}`,
			options: map[string]string{"failure_threshold": "1", "reset_timeout": "30s"},
		},
		{
			name:    "quote_retry_fallback.nflow",
			payload: `{}`,
			options: map[string]string{
				"default_max": "2", "backoff": "constant", "min_backoff": "1ms", "max_backoff": "1ms", "retry_all": "false",
			},
		},
		{
			name:    "quote_timeout_fallback.nflow",
			payload: `{}`,
			options: map[string]string{
				"default_max": "1", "backoff": "constant", "min_backoff": "1ms", "max_backoff": "1ms",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flowPath := filepath.Join("..", "extensions", "resilience", "nflows", tc.name)
			fixture, err := os.ReadFile(flowPath)
			if err != nil {
				t.Fatalf("read resilience fixture %q: %v", flowPath, err)
			}
			config, err := runner.BuildConfig(append(native.Bundles(), flowresilience.Bundle(tc.options)))
			if err != nil {
				t.Fatalf("runner.BuildConfig: %v", err)
			}
			ctx := t.Context()
			var input map[string]any
			if err := json.Unmarshal([]byte(tc.payload), &input); err != nil {
				t.Fatalf("decode payload %q: %v", tc.payload, err)
			}
			sourceExecution, err := runner.Execute(ctx, config, string(fixture), flowPath, input)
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

			binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), strings.TrimSuffix(tc.name, ".nflow")))
			compile := func(ctx context.Context, source, name string) (runner.Compilation, error) {
				prepared, err := runner.Preflight(ctx, config, source, name)
				if err != nil {
					return runner.Compilation{}, err
				}
				return runner.CompilePreparedForPrecompiledBuild(ctx, config, prepared)
			}
			if code := RunBuildWithCompiler(ctx, []string{flowPath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
				t.Fatalf("precompiled resilience build for %s returned %d", tc.name, code)
			}
			cmd := exec.CommandContext(ctx, binaryPath, "--json", tc.payload)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("run generated resilience binary: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
			}
			var actual any
			if err := json.Unmarshal(stdout.Bytes(), &actual); err != nil {
				actual = strings.TrimSpace(stdout.String())
			}
			if !reflect.DeepEqual(actual, expected) {
				t.Fatalf("source and generated resilience outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
			}
		})
	}
}

func TestGeneratedModifierInstructionsCarryResilienceOptions(t *testing.T) {
	meta := map[string]any{"require": []flowrequire.Requirement{{
		Import: "resilience",
		Options: map[string]string{
			"default_max": "7", "backoff": "constant", "min_backoff": "2ms", "max_backoff": "20ms",
			"retry_all": "true", "failure_threshold": "2", "reset_timeout": "250ms",
		},
	}}}
	instructions, err := generatedModifierInstructionsFromValues([]compiler.ModifierValue{
		{Raw: "retry"},
		{Raw: "circuit_breaker=quote-provider"},
	}, meta)
	if err != nil {
		t.Fatalf("generated modifier instructions: %v", err)
	}
	if len(instructions) != 2 {
		t.Fatalf("generated modifier instructions = %#v, want retry and circuit breaker", instructions)
	}
	retry := instructions[0]
	if retry.IntValue != 7 || retry.RetryBackoff != "constant" ||
		retry.RetryMinBackoffNanos != int64(2*time.Millisecond) ||
		retry.RetryMaxBackoffNanos != int64(20*time.Millisecond) || !retry.RetryAll {
		t.Fatalf("generated retry instruction = %#v, want configured resilience retry policy", retry)
	}
	breaker := instructions[1]
	if breaker.StringValue != "quote-provider" || breaker.CircuitFailureThreshold != 2 ||
		breaker.CircuitResetTimeoutNanos != int64(250*time.Millisecond) {
		t.Fatalf("generated circuit breaker instruction = %#v, want configured resilience breaker policy", breaker)
	}
}
