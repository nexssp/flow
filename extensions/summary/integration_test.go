package summary_test

import (
	"context"
	"strings"
	"testing"

	summaryext "github.com/nexssp/flow/extensions/summary"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestFlowSummarizeActionIsReachableFromNFlow(t *testing.T) {
	cfg, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	const flowSource = `{
  source: "@pipeline run\n  jobs.run\n@end\n",
  name: "main.nflow",
  profile: "arch"
} -> flow.summarize`
	execution, err := runner.Execute(context.Background(), cfg, flowSource, "summary-action.nflow", nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	got, ok := execution.Output.(summaryext.SummarizeResult)
	if !ok {
		t.Fatalf("Output = %T; want SummarizeResult", execution.Output)
	}
	if !strings.Contains(got.Summary, "actions: jobs.run") {
		t.Fatalf("summary output = %q; missing action list", got.Summary)
	}
	if got.Pipelines != 1 {
		t.Fatalf("pipelines = %d; want 1", got.Pipelines)
	}
}
