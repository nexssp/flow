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

func TestLintWarnsForUnknownArgumentOnNonStrictPipeline(t *testing.T) {
	source := "@schema OptionalRequest {\n  name string `default:\"guest\"`\n}\n@pipeline greet(request: OptionalRequest)\n  noop\n@end\npipeline.greet(typo: 1)"
	issues := lintOne(t, source)
	ktest.RequireLen(t, issues, 1)
	ktest.RequireEqual(t, issues[0].Kind, lintIssueWarning)
	ktest.RequireStringContains(t, issues[0].Message, "unknown argument(s) for OptionalRequest: typo")
	ktest.RequireEqual(t, lintIssuesExitCode(issues), 0)
}

func TestLintWarnsWhenPayloadReplacingStepDropsStateField(t *testing.T) {
	source := `@pipeline probe
  { history: [], attempts: 0 }
  -> json.parse(text: "{}")
  -> { attempts: .attempts + 1 }
@end
pipeline.probe`
	issues := lintOne(t, source)
	ktest.RequireLen(t, issues, 1)
	ktest.RequireEqual(t, issues[0].Kind, lintIssueWarning)
	ktest.RequireStringContains(t, issues[0].Message, "fields .attempts, .history were set before json.parse")
	ktest.RequireEqual(t, lintIssuesExitCode(issues), 0)
}

func TestLintAggregatesReplacedStateFieldsPerReplacingAction(t *testing.T) {
	source := `@pipeline probe
  { history: [], attempts: 0 }
  -> json.parse(text: "{}")
  -> { first: .attempts + 1, second: .attempts + 2, length: len(.history) }
@end
pipeline.probe`
	issues := lintOne(t, source)
	ktest.RequireLen(t, issues, 1)
	ktest.RequireEqual(t, issues[0].Kind, lintIssueWarning)
	ktest.RequireStringContains(t, issues[0].Message, "fields .attempts, .history were set before json.parse")
	ktest.RequireStringContains(t, issues[0].Message, "`state.attempts`, `state.history`")
	ktest.RequireEqual(t, lintIssuesExitCode(issues), 0)
}
