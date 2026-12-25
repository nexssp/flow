package runner

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/nexssp/kernel/observe"
	"github.com/nexssp/kernel/xctx"

	"github.com/nexssp/flow/compiler"
	flowconsole "github.com/nexssp/flow/extensions/console"
)

// RunGeneratedProgram is the CLI-oriented wrapper for a build-time generated
// Kernel program. Generated builds currently reject source and runtime
// assertions because their expression evaluators are not part of the emitted
// subset; all other supported execution lifecycle behavior stays in runner.
func RunGeneratedProgram(ctx context.Context, cfg GeneratedConfig, program GeneratedProgram, payload map[string]any, opts Opts) int {
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	verboseOutput := stdout
	if opts.VerboseToStderr {
		verboseOutput = stderr
	}
	if opts.ApprovalToken != "" {
		ctx = xctx.WithApprovalToken(ctx, opts.ApprovalToken)
	}
	ctx = compiler.WithExpressionMemoryBudget(ctx, cfg.ExpressionMemoryBudget)
	ctx = flowconsole.WithStderrWriter(ctx, stderr)

	if opts.Info {
		return printGeneratedProgramInfo(stdout, program)
	}
	journal, exitCode := configureGeneratedRunJournal(&cfg, opts.JournalDir, stderr)
	if exitCode != 0 {
		return exitCode
	}
	if journal != nil {
		defer func() {
			if err := journal.Close(); err != nil {
				fmt.Fprintf(stderr, "❌ journal close: %v\n", err)
			}
		}()
	}
	if opts.ExecutionID != "" && cfg.Journal == nil {
		fmt.Fprintln(stderr, "❌ run: --execution-id requires a durable journal; set --journal-dir or runner.GeneratedConfig.Journal")
		return 2
	}
	if opts.ExecutionID != "" {
		ctx = xctx.WithExecutionID(ctx, opts.ExecutionID)
	}

	if len(opts.Asserts) != 0 || len(assertionsFromMeta(program.meta)) != 0 {
		fmt.Fprintln(stderr, "❌ run: generated programs do not include Flow assertion evaluators; rebuild without --precompiled")
		return 2
	}

	var observer *generatedObserver
	if opts.Verbosity >= 1 {
		observer = newGeneratedObserver(verboseOutput, opts.Verbosity)
		cfg.Hooks = append(cfg.Hooks, observe.Hook(observer))
	}
	ex, err := ExecuteGeneratedProgram(ctx, cfg, program, payload)
	if cfg.Journal != nil && ex.ExecutionID != "" {
		fmt.Fprintf(stderr, "Execution ID: %s\n", ex.ExecutionID)
	}
	if err != nil {
		return reportRunGeneratedError(ex, err, stderr, observer, opts.Verbosity)
	}
	printRunGeneratedSuccess(ex, stdout, verboseOutput, opts.Verbosity, opts.VerboseToStderr, observer)
	return 0
}

func printRunGeneratedSuccess(ex Execution, stdout, verboseOutput io.Writer, verbosity int, verboseToStderr bool, observer *generatedObserver) {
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
		fmt.Fprintf(verboseOutput, "  program: %s\n", FormatDuration(ex.ProgramBuildDuration))
		if observer != nil {
			observer.PrintSummary(verboseOutput)
		}
		return
	}
	if !ex.SuppressOutput {
		fmt.Fprintln(stdout, formatOutput(ex.Output))
	}
}

func assertionsFromMeta(meta map[string]any) []string {
	assertions, _ := meta["asserts"].([]string)
	return assertions
}

func printGeneratedProgramInfo(w io.Writer, program GeneratedProgram) int {
	fmt.Fprintf(w, "\n📋 FLOW INSPECTION: %s\n", program.sourceName)
	fmt.Fprintln(w, "════════════════════════════════════════════════════════════")
	if description, ok := program.meta["description"].(string); ok && description != "" {
		fmt.Fprintf(w, "Description: %s\n", description)
	}
	if atoms, ok := program.meta["generated.atom_names"].([]string); ok {
		fmt.Fprintln(w, "\n⚡ Pipeline:")
		for index, name := range atoms {
			fmt.Fprintf(w, "  [%d] %s\n", index+1, name)
		}
	}
	fmt.Fprintln(w, "════════════════════════════════════════════════════════════")
	return 0
}
