package formatter

import (
	"strings"
	"testing"
)

func TestMigrateLegacyPipelineBlock(t *testing.T) {
	t.Parallel()
	source := "@pipeline work\n  runtime.noop\n@end\n"
	want := "@pipeline work {\n  runtime.noop\n}\n"
	if got := MigrateLegacyBlocks(source); got != want {
		t.Fatalf("MigrateLegacyBlocks() =\n%s\nwant\n%s", got, want)
	}
}

func TestMigrateLegacyPipelineWithInlineModifiersAndComment(t *testing.T) {
	t.Parallel()
	source := "@pipeline work:retry=2 # keep me\n  runtime.noop\n@end\n"
	want := "@pipeline work:retry=2 { # keep me\n  runtime.noop\n}\n"
	if got := MigrateLegacyBlocks(source); got != want {
		t.Fatalf("MigrateLegacyBlocks() =\n%s\nwant\n%s", got, want)
	}
}

func TestMigrateLegacyPipelineWithContinuationModifiers(t *testing.T) {
	t.Parallel()
	source := "@pipeline work\n  :retry=2\n  runtime.noop\n@end\n"
	want := "@pipeline work {\n  :retry=2\n  runtime.noop\n}\n"
	if got := MigrateLegacyBlocks(source); got != want {
		t.Fatalf("MigrateLegacyBlocks() =\n%s\nwant\n%s", got, want)
	}
}

func TestMigrateLeavesGoActionBlockUntouched(t *testing.T) {
	t.Parallel()
	// Opaque foreign blocks keep @end: the migrator must not rewrite the
	// @go header or its terminator.
	source := "@go action greet\nimport \"context\"\n\nfunc Greet() {}\n@end\nruntime.noop\n"
	if got := MigrateLegacyBlocks(source); got != source {
		t.Fatalf("MigrateLegacyBlocks() =\n%s\nwant unchanged\n%s", got, source)
	}
}

func TestMigrateLeavesStringLiteralEndUntouched(t *testing.T) {
	t.Parallel()
	source := "@pipeline work\n  step :desc=\"@end\"\n  other :desc=\"multi\n@end\nline\"\n@end\n"
	want := "@pipeline work {\n  step :desc=\"@end\"\n  other :desc=\"multi\n@end\nline\"\n}\n"
	if got := MigrateLegacyBlocks(source); got != want {
		t.Fatalf("MigrateLegacyBlocks() =\n%s\nwant\n%s", got, want)
	}
}

func TestMigrateLeavesGoRawStringEndUntouched(t *testing.T) {
	t.Parallel()
	// The @end inside the Go raw string and the block's own @end both stay:
	// @go is opaque and never rewritten.
	source := "@go action greet\nfunc Greet() string {\n\treturn `\n@end\n`\n}\n@end\n"
	if got := MigrateLegacyBlocks(source); got != source {
		t.Fatalf("MigrateLegacyBlocks() =\n%s\nwant unchanged\n%s", got, source)
	}
}

func TestMigrateGoActionThenLegacyPipeline(t *testing.T) {
	t.Parallel()
	// Mixed source: the @go block stays @end-delimited while the legacy
	// @pipeline after it migrates to braces.
	source := "@go action greet\nfunc Greet() {}\n@end\n\n@pipeline work\n  runtime.noop\n@end\n"
	want := "@go action greet\nfunc Greet() {}\n@end\n\n@pipeline work {\n  runtime.noop\n}\n"
	if got := MigrateLegacyBlocks(source); got != want {
		t.Fatalf("MigrateLegacyBlocks() =\n%s\nwant\n%s", got, want)
	}
}

func TestMigrateNestedScopeInsideLegacyPipeline(t *testing.T) {
	t.Parallel()
	source := "@pipeline work\n  @scope {\n    runtime.noop\n  }\n@end\n"
	want := "@pipeline work {\n  @scope {\n    runtime.noop\n  }\n}\n"
	if got := MigrateLegacyBlocks(source); got != want {
		t.Fatalf("MigrateLegacyBlocks() =\n%s\nwant\n%s", got, want)
	}
}

func TestMigrateAlreadyBracedIsIdempotent(t *testing.T) {
	t.Parallel()
	source := "@pipeline work {\n  runtime.noop\n}\n\n@go action greet\nfunc Greet() {}\n@end\n"
	if got := MigrateLegacyBlocks(source); got != source {
		t.Fatalf("MigrateLegacyBlocks() changed braced source:\n%s\nwant\n%s", got, source)
	}
	legacy := "@pipeline w\n  runtime.noop\n@end\n"
	if got := MigrateLegacyBlocks(MigrateLegacyBlocks(legacy)); got != MigrateLegacyBlocks(legacy) {
		t.Fatalf("migration is not idempotent: %q", got)
	}
	if !strings.Contains(MigrateLegacyBlocks(legacy), "@pipeline w {") {
		t.Fatalf("expected braced header in %q", MigrateLegacyBlocks(legacy))
	}
}

func TestMigrateStrayEndBecomesBrace(t *testing.T) {
	t.Parallel()
	source := "runtime.noop\n@end\n"
	want := "runtime.noop\n}\n"
	if got := MigrateLegacyBlocks(source); got != want {
		t.Fatalf("MigrateLegacyBlocks() = %q, want %q", got, want)
	}
}
