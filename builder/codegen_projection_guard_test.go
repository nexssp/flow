package builder

import (
	"strings"
	"testing"

	exprparser "github.com/expr-lang/expr/parser"
)

func TestGeneratedProjectionUnusedLetStillUsesEnvironment(t *testing.T) {
	tree, err := exprparser.Parse(`let x = 1; true`)
	if err != nil {
		t.Fatal(err)
	}
	code, err := generatedProjectionNodeCode(tree.Node, "environment")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(code, "_ = localEnvironment") {
		t.Fatalf("unused let would not compile:\n%s", code)
	}
}

func TestGeneratedProjectionRejectsInvalidMatchesPattern(t *testing.T) {
	tree, err := exprparser.Parse(`name matches "("`)
	if err != nil {
		// expr may reject the literal itself, which is also a build-time failure.
		return
	}
	if _, err := generatedProjectionNodeCode(tree.Node, "environment"); err == nil {
		t.Fatal("expected a build-time error for an invalid pattern")
	}
}
