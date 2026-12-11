package selftest_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

type conformanceReport struct {
	Passed    int                  `json:"passed"`
	Failed    int                  `json:"failed"`
	Skipped   int                  `json:"skipped"`
	Unmatched []string             `json:"unmatched_filters"`
	Sections  []conformanceSection `json:"sections"`
}

type conformanceSection struct {
	Name     string               `json:"name"`
	Features []conformanceFeature `json:"features"`
	Sections []conformanceSection `json:"sections"`
}

type conformanceFeature struct {
	Name    string `json:"name"`
	Section string `json:"section"`
	Source  string `json:"source"`
	Status  string `json:"status"`
	Error   string `json:"error"`
}

type conformanceFailure struct {
	section string
	feature conformanceFeature
}

func decodeConformanceReport(output []byte) (conformanceReport, error) {
	if len(bytes.TrimSpace(output)) == 0 {
		return conformanceReport{}, errors.New("no JSON report was produced")
	}
	var report conformanceReport
	if err := json.Unmarshal(output, &report); err != nil {
		return conformanceReport{}, fmt.Errorf("invalid JSON report: %w", err)
	}
	if report.Sections == nil {
		return conformanceReport{}, errors.New("JSON report is missing sections")
	}
	if len(report.Sections) == 0 {
		return conformanceReport{}, errors.New("JSON report contains no sections")
	}
	return report, nil
}

func formatConformanceFailure(exitCode int, output []byte) string {
	report, err := decodeConformanceReport(output)
	if err != nil {
		message := fmt.Sprintf("NFlow conformance self-test failed (exit %d): %v", exitCode, err)
		trimmed := strings.TrimSpace(string(output))
		if trimmed != "" && !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
			message += "; output: " + compactDiagnostic(trimmed, 240)
		}
		return message
	}

	var failures []conformanceFailure
	for _, section := range report.Sections {
		collectConformanceFailures(&failures, section, nil)
	}
	if len(failures) == 0 {
		detail := fmt.Sprintf("report has no failed feature entries (passed=%d, failed=%d, skipped=%d)", report.Passed, report.Failed, report.Skipped)
		if len(report.Unmatched) > 0 {
			detail += "; unmatched filters: " + strings.Join(report.Unmatched, ", ")
		}
		return fmt.Sprintf("NFlow conformance self-test failed (exit %d): %s", exitCode, detail)
	}

	var message strings.Builder
	fmt.Fprintf(&message, "NFlow conformance self-test failed (exit %d; %d failed feature(s)):\n", exitCode, len(failures))
	for _, failure := range failures {
		section := failure.section
		if section == "" {
			section = strings.TrimSpace(failure.feature.Section)
		}
		if section == "" {
			section = "unknown section"
		}
		name := strings.TrimSpace(failure.feature.Name)
		if name == "" {
			name = "unnamed feature"
		}
		fmt.Fprintf(&message, "- [%s] %s", section, name)
		if source := strings.TrimSpace(failure.feature.Source); source != "" {
			fmt.Fprintf(&message, " (%s)", source)
		}
		detail := strings.TrimSpace(failure.feature.Error)
		if detail == "" {
			detail = "no error detail in report"
		}
		fmt.Fprintf(&message, "\n  error: %s\n", compactDiagnostic(detail, 500))
	}
	return strings.TrimRight(message.String(), "\n")
}

func collectConformanceFailures(failures *[]conformanceFailure, section conformanceSection, parents []string) {
	name := strings.TrimSpace(section.Name)
	path := parents
	if name != "" {
		path = append(append([]string(nil), parents...), name)
	}
	sectionName := strings.Join(path, " / ")
	for _, feature := range section.Features {
		if feature.Status == "failed" {
			*failures = append(*failures, conformanceFailure{section: sectionName, feature: feature})
		}
	}
	for _, child := range section.Sections {
		collectConformanceFailures(failures, child, path)
	}
}

func compactDiagnostic(value string, maxRunes int) string {
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return value
}

func TestFormatConformanceFailureShowsOnlyFailedFeatures(t *testing.T) {
	output := []byte(`{
		"passed": 2,
		"failed": 2,
		"skipped": 1,
		"sections": [{
			"name": "syntax",
			"features": [
				{"name":"passing feature","status":"passed"},
				{"name":"broken parser","source":"syntax/broken.nflow","status":"failed","error":"unexpected token near line 4"},
				{"name":"skipped feature","status":"skipped"}
			],
			"sections": [{
				"name": "nested runtime",
				"features": [{"name":"runtime failure","source":"runtime/fail.nflow","status":"failed","error":"action returned an error"}]
			}]
		}]
	}`)

	got := formatConformanceFailure(1, output)
	for _, want := range []string{
		"2 failed feature(s)",
		"[syntax] broken parser (syntax/broken.nflow)",
		"unexpected token near line 4",
		"[syntax / nested runtime] runtime failure (runtime/fail.nflow)",
		"action returned an error",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("failure summary missing %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"passing feature", "skipped feature"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("failure summary included non-failing feature %q:\n%s", unwanted, got)
		}
	}
}

func TestFormatConformanceFailureHandlesMissingOrInvalidReports(t *testing.T) {
	tests := []struct {
		name     string
		output   []byte
		want     string
		maxRunes int
	}{
		{name: "empty output", want: "no JSON report was produced"},
		{name: "malformed JSON", output: []byte(`{"sections": [`), want: "invalid JSON report"},
		{name: "missing sections", output: []byte(`{"failed":1}`), want: "missing sections"},
		{name: "empty sections", output: []byte(`{"sections":[]}`), want: "contains no sections"},
		{name: "runner failure", output: []byte("self test: build config failed: missing bundle"), want: "missing bundle"},
		{name: "long runner failure", output: []byte(strings.Repeat("runner error ", 200)), want: "runner error", maxRunes: 400},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := formatConformanceFailure(7, test.output)
			if !strings.Contains(got, test.want) || !strings.Contains(got, "exit 7") {
				t.Fatalf("failure summary = %q; want %q and exit code", got, test.want)
			}
			if test.maxRunes > 0 && len([]rune(got)) > test.maxRunes {
				t.Fatalf("failure summary length = %d runes; want <= %d", len([]rune(got)), test.maxRunes)
			}
		})
	}
}
