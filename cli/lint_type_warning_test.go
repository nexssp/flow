package cli

import (
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func TestLintWarnsWhenBindingShadowsExpressionBuiltin(t *testing.T) {
	issues := lintOne(t, "runtime.noop as all")
	ktest.RequireLen(t, issues, 1)
	ktest.RequireEqual(t, issues[0].Kind, lintIssueWarning)
	ktest.RequireStringContains(t, issues[0].Message, `alias "all" shadows expression built-in "all"`)
	ktest.RequireEqual(t, lintIssuesExitCode(issues), 0)
}

func TestLintWarnsWhenPipelineParameterShadowsExpressionBuiltin(t *testing.T) {
	source := "@schema GreetingRequest {\n  value string\n}\n@pipeline greet(all: !GreetingRequest)\n  noop\n@end\npipeline.greet(value: \"hello\")"
	issues := lintOne(t, source)
	ktest.RequireLen(t, issues, 1)
	ktest.RequireEqual(t, issues[0].Kind, lintIssueWarning)
	ktest.RequireStringContains(t, issues[0].Message, `pipeline parameter "all" shadows expression built-in "all"`)
	ktest.RequireEqual(t, lintIssuesExitCode(issues), 0)
}
