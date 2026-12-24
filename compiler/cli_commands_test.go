package compiler_test

import (
	"testing"

	"github.com/nexssp/flow/compiler"
)

func TestSourceDeclaresCLICommand(t *testing.T) {
	t.Parallel()
	sources := compiler.SourceMap{
		"root.nflow": `
@pipeline version
  :cli="version|--version:Show the application version"
  { value: "app-version" }
@end
# :cli="commented:Comment example"
// :cli="also-commented:Line comment example"
`,
		"included.nflow": `
@pipeline info
  :cli='info:Show application info'
  { value: "app-info" }
@end
`,
	}
	for _, command := range []string{"version", "--version", "info"} {
		if !compiler.SourceDeclaresCLICommand(sources, command) {
			t.Fatalf("SourceDeclaresCLICommand(%q) = false, want true", command)
		}
	}
	for _, command := range []string{"", "help", "commented", "also-commented", "version-extra"} {
		if compiler.SourceDeclaresCLICommand(sources, command) {
			t.Fatalf("SourceDeclaresCLICommand(%q) = true, want false", command)
		}
	}
}
