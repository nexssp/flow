package summary

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSummarizeDeclarationsSignaturesAndActions(t *testing.T) {
	const source = `@schema CreateRequest {}
@schema CreateResponse {}
# Pipeline documentation.
@pipeline create_order(order_req: !CreateRequest): !CreateResponse
  orders.create(payload: "SUMMARY_BODY_MARKER")
@end
`
	got, err := summarize(context.Background(), SummarizeRequest{
		Source: source, Name: "main.nflow", Profile: "api", Comments: true,
	})
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}
	for _, want := range []string{
		"NFlow structure (api)",
		"# Pipeline documentation.",
		"@schema CreateRequest",
		"@schema CreateResponse",
		"@pipeline create_order(order_req: !CreateRequest): !CreateResponse",
		"actions: orders.create",
	} {
		if !strings.Contains(got.Summary, want) {
			t.Errorf("summary omitted %q:\n%s", want, got.Summary)
		}
	}
	if got.Pipelines != 1 {
		t.Errorf("Pipelines = %d; want 1", got.Pipelines)
	}
	if strings.Contains(got.Summary, "SUMMARY_BODY_MARKER") {
		t.Errorf("summary exposed pipeline body:\n%s", got.Summary)
	}
}

func TestSummarizeIncludesImportedMacros(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("shared.nflow", `@macro notify() {
  notifications.send(payload: "INCLUDED_MACRO_BODY_MARKER")
}`)
	write("main.nflow", `@include "shared.nflow" AS billing
@macro audit() {
  audit.record(payload: "LOCAL_MACRO_BODY_MARKER")
}
@pipeline run
  @audit() -> billing.@notify()
@end
`)
	t.Chdir(root)
	got, err := summarize(context.Background(), SummarizeRequest{
		Source: mustReadFile(t, filepath.Join(root, "main.nflow")),
		Name:   filepath.Join(root, "main.nflow"), Profile: "api", Comments: true,
	})
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}
	for _, want := range []string{
		"includes:\n  - billing",
		"@macro audit()",
		"@macro billing.notify()",
		"@pipeline run",
		"actions: audit.record, notifications.send",
	} {
		if !strings.Contains(got.Summary, want) {
			t.Errorf("summary omitted %q:\n%s", want, got.Summary)
		}
	}
	for _, secret := range []string{"INCLUDED_MACRO_BODY_MARKER", "LOCAL_MACRO_BODY_MARKER"} {
		if strings.Contains(got.Summary, secret) {
			t.Errorf("summary exposed macro body marker %q:\n%s", secret, got.Summary)
		}
	}
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSummarizeHonorsComments(t *testing.T) {
	const source = `# Public docs.
@pipeline run
  jobs.run(payload: "BODY_MARKER")
@end
`
	for _, tc := range []struct {
		name     string
		comments bool
		want     bool
	}{{"without", false, false}, {"with", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := summarize(context.Background(), SummarizeRequest{
				Source: source, Name: "main.nflow", Profile: "arch", Comments: tc.comments,
			})
			if err != nil {
				t.Fatalf("summarize: %v", err)
			}
			if strings.Contains(got.Summary, "Public docs.") != tc.want {
				t.Errorf("comments present = %v; want %v:\n%s", !tc.want, tc.want, got.Summary)
			}
			if strings.Contains(got.Summary, "BODY_MARKER") {
				t.Errorf("summary exposed pipeline body:\n%s", got.Summary)
			}
		})
	}
}
