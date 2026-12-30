package scope

import (
	"context"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
)

func TestScopeBodyKeepsProjectionBoundaryAfterRawBacktick(t *testing.T) {
	t.Parallel()

	lines := []string{
		`@scope :retry=3 {`,
		`  source`,
		`  -> {`,
		"    text: `raw\\` + `}`",
		`  }`,
		`  runtime.noop`,
		`}`,
	}
	out := map[string]any{}
	res, err := handleDirective(context.Background(), compiler.DirectiveReq{
		Lines: lines,
		I:     0,
		Out:   out,
		File:  "raw-backtick.nflow",
	})
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, res.BlankLines, []int{0, 6})

	spans := spansFromMeta(out)
	ktest.RequireEqual(t, len(spans), 1)
	ktest.RequireEqual(t, spans[0].end, 6)
}

func TestParseScopeHeaderRejectsUnconsumedTokensAndAcceptsColonValues(t *testing.T) {
	t.Parallel()
	if _, err := parseScopeHeader(`@scope junk :timeout=5s`); err == nil {
		t.Fatal("expected unconsumed header token to be rejected")
	}
	mods, err := parseScopeHeader(`@scope:timeout=5s`)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, mods, []string{"timeout=5s"})
	if _, err := parseScopeHeader(`@scoped :timeout=5s`); err == nil {
		t.Fatal("expected @scoped prefix to be rejected")
	}
	mods, err = parseScopeHeader(`@scope :route=POST :path=/a:b`)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, mods, []string{"route=POST", "path=/a:b"})
}

func TestScopeBodyIgnoresBracesInsideMultilineBlockComments(t *testing.T) {
	t.Parallel()

	lines := []string{
		`@scope :retry=3 {`,
		`  /* comment starts`,
		`  }`,
		`  comment ends */`,
		`  runtime.noop`,
		`}`,
	}
	out := map[string]any{}
	res, err := handleDirective(context.Background(), compiler.DirectiveReq{
		Lines: lines,
		I:     0,
		Out:   out,
		File:  "block-comment.nflow",
	})
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, res.BlankLines, []int{0, 5})

	spans := spansFromMeta(out)
	ktest.RequireEqual(t, len(spans), 1)
	ktest.RequireEqual(t, spans[0].end, 5)
}
