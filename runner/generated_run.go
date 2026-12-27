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
// Kernel program. Build-time @assert directives are evaluated from lowered Go
// checks; ad-hoc --assert CLI expressions remain rejected because their source
// is not known at build time. All other supported execution lifecycle behavior
// stays in runner.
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

	generatedAssertions := GeneratedAssertionsFromMeta(program.meta)
	if len(opts.Asserts) != 0 {
		fmt.Fprintln(stderr, "❌ run: generated programs do not include Flow assertion evaluators for --assert; rebuild without --precompiled or use nflow run")
		return 2
	}

	var observer *generatedObserver
	if opts.Verbosity >= 1 || generatedAssertionsNeedActionHistory(generatedAssertions) {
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
	return runGeneratedAssertionsAfterSuccess(ctx, ex, stderr, observer, generatedAssertions, opts.Verbosity, program.meta)
}

func generatedAssertionsNeedActionHistory(assertions []GeneratedAssertion) bool {
	for _, assertion := range assertions {
		if assertion.ReferencesActions {
			return true
		}
	}
	return false
}

func runGeneratedAssertionsAfterSuccess(ctx context.Context, ex Execution, stderr io.Writer, observer *generatedObserver, assertions []GeneratedAssertion, verbosity int, meta map[string]any) int {
	var actions []string
	actionHistoryComplete := true
	if observer != nil {
		actions = observer.ActionNames()
		actionHistoryComplete = observer.ActionNamesComplete()
	}
	total := ex.CompileDuration + ex.RunDuration
	return RunGeneratedAssertionsContext(ctx, stderr, ex.Output, total.Milliseconds(), actions, actionHistoryComplete, assertions, verbosity, compiler.SymbolsFromMeta(meta))
}

func printRunGeneratedSuccess(ex Execution, stdout, verboseOutput io.Writer, verbosity int, verboseToStderr bool, observer *generatedObserver) {
	var summary runSummaryObserver
	if observer != nil {
		summary = observer
	}
	printRunSuccess(ex, stdout, verboseOutput, verbosity, verboseToStderr, true, summary)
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
