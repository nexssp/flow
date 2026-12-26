package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/nexssp/kernel/ai/dag"

	"github.com/nexssp/flow/internal/terminal"
)

// PrintRunBanner writes the standalone executable banner.
func PrintRunBanner(w io.Writer, version, builtAt string) {
	fmt.Fprintf(w, "nexssflow %s (built %s)\n", version, builtAt)
}

// SignalContext returns a context canceled by interrupt or termination signals.
func SignalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

type runSummaryObserver interface {
	PrintSummary(io.Writer)
}

func printRunSuccess(ex Execution, stdout, verboseOutput io.Writer, verbosity int, verboseToStderr, includeProgram bool, observer runSummaryObserver) {
	if verbosity >= 1 {
		if !ex.SuppressOutput {
			if verboseToStderr {
				fmt.Fprintln(stdout, formatOutput(ex.Output))
			} else {
				fmt.Fprintf(stdout, "✓ %v\n", ex.Output)
			}
		}
		fmt.Fprintf(verboseOutput, "  compile: %s\n", FormatDuration(ex.CompileDuration))
		fmt.Fprintf(verboseOutput, "  run:     %s\n", FormatDuration(ex.RunDuration))
		if includeProgram {
			fmt.Fprintf(verboseOutput, "  program: %s\n", FormatDuration(ex.ProgramBuildDuration))
		}
		if observer != nil {
			observer.PrintSummary(verboseOutput)
		}
		return
	}
	if !ex.SuppressOutput {
		fmt.Fprintln(stdout, formatOutput(ex.Output))
	}
}

func reportRunError(
	ex Execution,
	err error,
	stderr io.Writer,
	observer runSummaryObserver,
	verbosity int,
	detail func(useColor bool) string,
	trace func() string,
) int {
	if ex.Suspension != nil && errors.Is(err, dag.ErrSuspended) {
		fmt.Fprintf(stderr, "Approval required: gate %s (role %s): %s\n", ex.Suspension.Gate, ex.Suspension.Role, ex.Suspension.Reason)
		if !ex.Suspension.Persisted {
			fmt.Fprintln(stderr, "Approval pause was not persisted; configure a suspension-capable journal to resume safely.")
		}
		return 3
	}
	if ex.Suspension != nil {
		fmt.Fprintf(stderr, "Suspension persistence error: %v\n", err)
		fmt.Fprintln(stderr, "Approval pause was not persisted; configure a suspension-capable journal to resume safely.")
	}
	useColor := terminal.IsTerminal(stderr)
	heading := diagnosticPaint("✗ Pipeline Execution Failed", diagnosticANSIRed, useColor)
	fmt.Fprintf(stderr, "\n%s\n\n  %s\n\n", heading, detail(useColor))
	if verbosity >= 1 {
		if trace != nil {
			if text := trace(); text != "" {
				fmt.Fprintln(stderr, text)
			}
		}
		if observer != nil {
			observer.PrintSummary(stderr)
		}
	}
	return 1
}
