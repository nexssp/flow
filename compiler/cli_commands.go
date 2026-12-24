package compiler

import (
	"regexp"
	"strings"
)

var cliBindingPattern = regexp.MustCompile(`:cli\s*=\s*(?:"([^"]*)"|'([^']*)')`)

// SourceDeclaresCLICommand reports whether any source in the snapshot declares
// a TCLI route for command. A :cli annotation uses the same commandSpec as
// TCLI: route names and aliases separated by '|', optionally followed by ':'
// and a description.
func SourceDeclaresCLICommand(sources SourceMap, command string) bool {
	command = strings.TrimSpace(command)
	if command == "" {
		return false
	}
	for _, source := range sources {
		for line := range strings.SplitSeq(source, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
				continue
			}
			for _, match := range cliBindingPattern.FindAllStringSubmatch(line, -1) {
				spec := match[1]
				if spec == "" {
					spec = match[2]
				}
				names, _, _ := strings.Cut(spec, ":")
				for name := range strings.SplitSeq(names, "|") {
					if strings.TrimSpace(name) == command {
						return true
					}
				}
			}
		}
	}
	return false
}
