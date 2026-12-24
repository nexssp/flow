package compiler_test

import (
	"testing"

	"github.com/nexssp/flow/compiler"
)

func TestSourceDeclaresCLICommand(t *testing.T) {
	t.Parallel()
	sources := compiler.SourceMap{
		"root.nflow": `
@config {
  info: "v1" :cli="info"
}

/*
@pipeline commented_block
  :cli="blockcomment"
@end
*/

@description "string with @pipeline fake and :cli=\"stringfake\""

@pipeline version(request: !Request) : Response
  :cli="version|--version:Show the versioning: details"
  noop
@end

@pipeline flagged
  :cli='flag-alias:Single quoted'
  noop
@end

@pipeline backtick
  :cli=` + "`backtick:Backtick quoted`" + `
  noop
@end

@pipeline bare
  :cli=unquoted
  noop
@end

@pipeline escaped
  :cli="escaped:\"quoted\":description"
  noop
@end
`,
		"commented.nflow": `
# @pipeline hidden
#   :cli="hidden"
/* @pipeline hiddenblock :cli="hiddenblock" */
noop # :cli="trailing"
noop @pipeline version :cli="inlinepipeline"
`,
	}
	for _, command := range []string{"version", "--version", "flag-alias", "backtick", "unquoted", "escaped"} {
		if !compiler.SourceDeclaresCLICommand(sources, command) {
			t.Fatalf("SourceDeclaresCLICommand(%q) = false, want true", command)
		}
	}
	for _, command := range []string{"", "help", "info", "blockcomment", "stringfake", "hidden", "hiddenblock", "trailing", "inlinepipeline", "version-extra"} {
		if compiler.SourceDeclaresCLICommand(sources, command) {
			t.Fatalf("SourceDeclaresCLICommand(%q) = true, want false", command)
		}
	}
}
