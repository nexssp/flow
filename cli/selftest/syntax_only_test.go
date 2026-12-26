package selftest

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/runtime"
	"github.com/nexssp/flow/native"
	flowrunner "github.com/nexssp/flow/runner"
)

func TestSyntaxOnlyCompilesWithoutExecutingActions(t *testing.T) {
	var calls atomic.Int32
	probe := action.New("probe.count", func(_ context.Context, input any) (any, error) {
		calls.Add(1)
		return input, nil
	}).Build()
	feature := compiler.SelfTestFeature{
		Name:   "compile-only probe",
		DSL:    "probe.count",
		Source: "probe.nflow",
	}
	bundle := compiler.Bundle{
		ID:        "syntax-only-probe",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{probe}}},
		SelfTest: func() []compiler.SelfTestSection {
			return []compiler.SelfTestSection{{Name: "Syntax only", Features: []compiler.SelfTestFeature{feature}}}
		},
	}

	var output bytes.Buffer
	code := runWithBundles(context.Background(), Options{
		Out:        &output,
		Filters:    []string{feature.Name},
		SyntaxOnly: true,
		JSON:       true,
	}, []compiler.Bundle{runtime.Bundle(nil), bundle})
	if code != 0 {
		t.Fatalf("syntax-only self-test exit code = %d; output:\n%s", code, output.String())
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("compiled action invoked %d times; syntax-only path must not execute it", got)
	}

	var report struct {
		Passed   int `json:"passed"`
		Failed   int `json:"failed"`
		Sections []struct {
			Features []struct {
				Name       string `json:"name"`
				Status     string `json:"status"`
				SyntaxOnly bool   `json:"syntax_only"`
			} `json:"features"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatalf("decode syntax-only report: %v\n%s", err, output.String())
	}
	if report.Passed != 1 || report.Failed != 0 {
		t.Fatalf("syntax-only results: passed=%d failed=%d\n%s", report.Passed, report.Failed, output.String())
	}
	featureResult := report.Sections[0].Features[0]
	if featureResult.Name != feature.Name || featureResult.Status != "passed" || !featureResult.SyntaxOnly {
		t.Fatalf("syntax-only feature result = %+v; want passed syntax-only result", featureResult)
	}
}

func TestAllEmbeddedExtensionNFlowsCompileWithoutExecution(t *testing.T) {
	bundles := native.SelftestBundles()
	cfg, err := flowrunner.BuildConfig(bundles)
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}

	fixtureCount := 0
	for _, section := range SectionsFromBundles(bundles) {
		for _, feature := range section.Features {
			if !strings.Contains(feature.Source, "nflows/") {
				continue
			}
			fixtureCount++
			t.Run(feature.Source, func(t *testing.T) {
				result := runSyntaxFeature(t.Context(), cfg, feature)
				if result.Status != StatusPass {
					t.Fatalf("compile-only fixture failed: %v", result.Err)
				}
			})
		}
	}
	if fixtureCount == 0 {
		t.Fatal("native self-test bundles exposed no embedded extension NFlow fixtures")
	}
	t.Logf("compiled %d embedded extension NFlow fixtures without execution", fixtureCount)
}

func TestGoActionIncludedFixturesCompileWithStagedTrees(t *testing.T) {
	bundles := native.SelftestBundles()
	cfg, err := flowrunner.BuildConfig(bundles)
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}

	wanted := map[string]struct{}{
		"included_action":                     {},
		"included_nested_schema_root_handler": {},
		"included_pipeline_diamond":           {},
		"included_schema_field_reference":     {},
		"included_schema_root_handler":        {},
		"multihop_schema_type_rejects":        {},
	}
	for _, section := range SectionsFromBundles(bundles) {
		if section.Name != "goactions" {
			continue
		}
		for _, feature := range section.Features {
			if feature.Name == "relay_memory_types" {
				t.Fatal("included helper relay_memory_types was discovered as a standalone fixture")
			}
			if _, ok := wanted[feature.Name]; !ok {
				continue
			}
			t.Run(feature.Name, func(t *testing.T) {
				result := runSyntaxFeature(t.Context(), cfg, feature)
				if result.Status != StatusPass {
					t.Fatalf("included fixture failed to compile with staged dependencies: %v", result.Err)
				}
			})
			delete(wanted, feature.Name)
		}
	}
	if len(wanted) != 0 {
		t.Fatalf("did not discover all targeted included fixtures: %v", wanted)
	}
}

func TestGoActionInProcessRuntimeBoundaryIsExplicit(t *testing.T) {
	filters := []string{
		"included_action",
		"included_nested_schema_root_handler",
		"included_pipeline_diamond",
		"included_schema_field_reference",
		"included_schema_root_handler",
		"multihop_schema_type_rejects",
	}
	var output bytes.Buffer
	code := runWithBundles(context.Background(), Options{
		Out:     &output,
		Filters: filters,
		JSON:    true,
	}, native.SelftestBundles())
	if code != 0 {
		t.Fatalf("affected self-test run returned %d:\n%s", code, output.String())
	}

	var report struct {
		Passed   int `json:"passed"`
		Failed   int `json:"failed"`
		Skipped  int `json:"skipped"`
		Sections []struct {
			Features []struct {
				Name       string `json:"name"`
				Status     string `json:"status"`
				SkipReason string `json:"skip_reason"`
				SyntaxOnly bool   `json:"syntax_only"`
			} `json:"features"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatalf("decode affected self-test report: %v\n%s", err, output.String())
	}
	if report.Passed != 1 || report.Failed != 0 || report.Skipped != 5 {
		t.Fatalf("affected self-test counts: passed=%d failed=%d skipped=%d\n%s", report.Passed, report.Failed, report.Skipped, output.String())
	}

	want := map[string]struct {
		status     string
		syntaxOnly bool
	}{
		"included_action":                     {status: "skipped"},
		"included_nested_schema_root_handler": {status: "skipped"},
		"included_pipeline_diamond":           {status: "skipped"},
		"included_schema_field_reference":     {status: "skipped"},
		"included_schema_root_handler":        {status: "skipped"},
		"multihop_schema_type_rejects":        {status: "passed"},
	}
	for _, section := range report.Sections {
		for _, feature := range section.Features {
			expected, ok := want[feature.Name]
			if !ok {
				t.Errorf("unexpected affected self-test feature %q", feature.Name)
				continue
			}
			if feature.Status != expected.status || feature.SyntaxOnly != expected.syntaxOnly {
				t.Errorf("feature %q status/syntax_only = %q/%t, want %q/%t", feature.Name, feature.Status, feature.SyntaxOnly, expected.status, expected.syntaxOnly)
			}
			if expected.status == "skipped" && feature.SkipReason != goActionInProcessSkipReason {
				t.Errorf("feature %q skip reason = %q, want %q", feature.Name, feature.SkipReason, goActionInProcessSkipReason)
			}
			delete(want, feature.Name)
		}
	}
	if len(want) != 0 {
		t.Errorf("affected self-test report omitted features: %v", want)
	}
}

func TestMarkedFixtureCompilesInsteadOfExecutingInOrdinaryMode(t *testing.T) {
	var calls atomic.Int32
	probe := action.New("probe.syntax_only", func(_ context.Context, input any) (any, error) {
		calls.Add(1)
		return input, nil
	}).Build()
	bundle := compiler.Bundle{
		ID:        "marked-syntax-only-probe",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{probe}}},
		SelfTest: func() []compiler.SelfTestSection {
			return []compiler.SelfTestSection{{Name: "Marked", Features: []compiler.SelfTestFeature{{
				Name:       "marked fixture",
				DSL:        "probe.syntax_only",
				Source:     "marked.nflow",
				SyntaxOnly: true,
			}}}}
		},
	}
	var output bytes.Buffer
	code := runWithBundles(context.Background(), Options{
		Out:     &output,
		Filters: []string{"marked fixture"},
		JSON:    true,
	}, []compiler.Bundle{runtime.Bundle(nil), bundle})
	if code != 0 {
		t.Fatalf("marked syntax-only self-test exit code = %d; output:\n%s", code, output.String())
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("marked fixture action invoked %d times; expected compile-only", got)
	}
}

func TestUnmatchedFilterFailsWhenSomeFeaturesMatch(t *testing.T) {
	for _, tc := range []struct {
		name string
		json bool
	}{
		{name: "text"},
		{name: "json", json: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			feature := compiler.SelfTestFeature{
				Name:       "selected feature",
				DSL:        "runtime.noop",
				Source:     "selected.nflow",
				SyntaxOnly: true,
			}
			bundle := compiler.Bundle{
				ID: "filter-probe",
				SelfTest: func() []compiler.SelfTestSection {
					return []compiler.SelfTestSection{{Name: "Filter probe", Features: []compiler.SelfTestFeature{feature}}}
				},
			}

			var output bytes.Buffer
			code := runWithBundles(context.Background(), Options{
				Out:     &output,
				Filters: []string{feature.Name, "misspelled filter"},
				JSON:    tc.json,
			}, []compiler.Bundle{runtime.Bundle(nil), bundle})
			if code != 2 {
				t.Fatalf("mixed matched/unmatched filters exit code = %d, want 2; output:\n%s", code, output.String())
			}

			if tc.json {
				var report struct {
					UnmatchedFilters []string `json:"unmatched_filters"`
				}
				if err := json.Unmarshal(output.Bytes(), &report); err != nil {
					t.Fatalf("decode self-test report: %v\n%s", err, output.String())
				}
				if len(report.UnmatchedFilters) != 1 || report.UnmatchedFilters[0] != "misspelled filter" {
					t.Fatalf("unmatched filters = %v, want [misspelled filter]", report.UnmatchedFilters)
				}
				return
			}
			if !strings.Contains(output.String(), "misspelled filter") {
				t.Fatalf("text output did not report unmatched filter:\n%s", output.String())
			}
		})
	}
}
