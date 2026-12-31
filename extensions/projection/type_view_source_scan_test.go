package projection

import "testing"

func TestProjectionSourceUsesOriginalInputIgnoresQuotedAndCommentText(t *testing.T) {
	t.Parallel()
	for _, source := range []string{
		`"input"`,
		`'input'`,
		"`input`",
		"// input\nvalue",
		"/* input */ value",
		"myinput.value",
		`f"input"`,
		`f"${myinput.value}"`,
	} {
		if projectionSourceUsesOriginalInput(source) {
			t.Errorf("projectionSourceUsesOriginalInput(%q) = true, want false", source)
		}
	}
	for _, source := range []string{
		"input.value",
		"{ request: input.value }",
		"/* comment */ input",
		`f"${input.value}"`,
		`f"${myinput.value} ${input}"`,
	} {
		if !projectionSourceUsesOriginalInput(source) {
			t.Errorf("projectionSourceUsesOriginalInput(%q) = false, want true", source)
		}
	}
}
