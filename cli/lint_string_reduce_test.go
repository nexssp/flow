package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func TestLintStringReduceWarningIsPositionedAndNonFatal(t *testing.T) {
	source := "\n@assert: reduce([\"a\", \"b\"], #acc + #, \"\") == \"ab\"\nruntime.noop\n"
	path := filepath.Join(t.TempDir(), "string-reduce.nflow")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, exitCode := captureLintOutput(t, func() int {
		return runLint([]string{path})
	})
	ktest.RequireEqual(t, exitCode, 0)
	ktest.RequireEqual(t, stderr, "")

	var issues []LintIssue
	if err := json.Unmarshal([]byte(stdout), &issues); err != nil {
		t.Fatalf("decode lint issues: %v\nstdout: %s", err, stdout)
	}
	ktest.RequireLen(t, issues, 1)
	ktest.RequireEqual(t, issues[0].File, path)
	ktest.RequireEqual(t, issues[0].Line, 2)
	ktest.RequireEqual(t, issues[0].Column, 10)
	ktest.RequireEqual(t, issues[0].Kind, lintIssueWarning)
	ktest.RequireStringContains(t, issues[0].Message, "join(...)")
	ktest.RequireStringContains(t, issues[0].Message, "template.render")
}

func TestLintWarnsForMappedStringReduction(t *testing.T) {
	issues := lintOne(t, `{ value: reduce(map(["a", "b"], #), #acc + #, "") }`)
	ktest.RequireLen(t, issues, 1)
	ktest.RequireEqual(t, issues[0].Kind, lintIssueWarning)
	ktest.RequireEqual(t, issues[0].Column, 10)
}

func TestLintWarnsForFlowLeadingDotStringReductionInputs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source string
	}{
		{name: "dot field", source: `{ value: reduce(.blocks, #acc + #, "") }`},
		{name: "hash dot field", source: `{ value: reduce(.items, #acc + #.text, "") }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issues := lintOne(t, tc.source)
			ktest.RequireLen(t, issues, 1)
			ktest.RequireEqual(t, issues[0].Kind, lintIssueWarning)
		})
	}
}

func TestLintStringReduceWarningRequiresRecognizablePattern(t *testing.T) {
	for _, source := range []string{
		`{ value: map(["a"], "prefix" + #) }`,
		`{ value: reduce([1, 2], #acc + #, 0) }`,
		`{ value: reduce([1, 2], #acc * #, 1) }`,
		`{ value: reduce(["a"], # + #, "") }`,
		`{ value: reduce(["a"], #acc + #, "seed") }`,
		"# reduce([\"a\"], #acc + #, \"\")\n{ value: \"reduce([\\\"a\\\"], #acc + #, \\\"\\\")\" }",
	} {
		if issues := lintOne(t, source); len(issues) != 0 {
			t.Errorf("lint(%q) = %#v, want no warning", source, issues)
		}
	}
}

func TestLintStringReduceSkipsSlashLineComments(t *testing.T) {
	topLevel := "// reduce([\"a\"], #acc + #, \"\")\n{ value: 1 }"
	ktest.RequireLen(t, lintOne(t, topLevel), 0)

	multilineCall := `reduce(
	["a"], // ) reduce(["b"], #acc + #, "")
	#acc + #,
	""
)`
	callEnd, ok := lintCallClose(multilineCall, strings.IndexByte(multilineCall, '('))
	ktest.RequireEqual(t, ok, true)
	ktest.RequireEqual(t, callEnd, len(multilineCall)-1)

	issues := lintStringReduceIssues("test.nflow", multilineCall)
	ktest.RequireLen(t, issues, 1)
}

func TestLintStringReduceSkipsHashCommentsInsideParenthesizedCalls(t *testing.T) {
	source := "runtime.noop(\n  # reduce([\"a\"], #acc + #, \"\")\n  value: 1\n)"
	ktest.RequireLen(t, lintStringReduceIssues("test.nflow", source), 0)
}

func TestLintStringReduceWarningUsesSourceByteColumns(t *testing.T) {
	source := "{ label: \"é\", value: reduce([\"a\"], #acc + #, \"\") }"
	issues := lintOne(t, source)
	ktest.RequireLen(t, issues, 1)
	ktest.RequireEqual(t, issues[0].Column, strings.Index(source, "reduce")+1)
}
