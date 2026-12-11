package selftest_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/cli/selftest"
)

func TestAllNFlowConformance(t *testing.T) {
	sections := selftest.Sections()
	want := 0
	for _, section := range sections {
		ktest.RequireCondition(t, len(section.Features) > 0, "empty conformance section %q", section.Name)
		for _, feature := range section.Features {
			ktest.RequireCondition(t, feature.Skip == "", "fixture %q is skipped: %s", feature.Source, feature.Skip)
			ktest.RequireCondition(t, feature.DSL != "", "empty conformance feature %q", feature.Name)
			want++
		}
	}
	ktest.RequireCondition(t, want > 0, "no conformance features were discovered")

	// The bytes fixture uses paths relative to the repository root.
	t.Chdir("../..")

	var out bytes.Buffer
	code := selftest.Run(context.Background(), selftest.Options{
		Out:     &out,
		NoColor: true,
		JSON:    true,
	})
	report, err := decodeConformanceReport(out.Bytes())
	if err != nil {
		t.Fatal(formatConformanceFailure(code, out.Bytes()))
	}
	if code != 0 || report.Failed > 0 {
		t.Fatal(formatConformanceFailure(code, out.Bytes()))
	}
	ktest.RequireEqual(t, report.Passed+report.Skipped, want)
	ktest.RequireEqual(t, report.Failed, 0)
	t.Logf("NFlow conformance: %d passed, 0 failed, %d skipped across %d sections", report.Passed, report.Skipped, len(sections))
}
