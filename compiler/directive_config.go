package compiler

import (
	"errors"
	"fmt"
	"maps"
	"strings"
)

// HostConfigMetaKey holds flattened configuration supplied by the host/CLI
// (for example nflow run --config). It is kept separate from @config metadata
// so source-level defaults remain collision-checked while host values can
// override them at lookup time.
const HostConfigMetaKey = "config.host"

// SplitFromConfigClause recognizes the directive-level `from_config "path"`
// clause and returns the directive-specific header without that clause.
//
// The clause is intentionally parsed by the compiler rather than by each
// directive. A directive still has to opt in by calling this helper and
// merging the resolved section into its own options, so source formats that do
// not accept options remain explicit.
func SplitFromConfigClause(header string) (base, path string, found bool, err error) {
	trimmed := strings.TrimSpace(header)
	index := fromConfigKeywordOffset(trimmed)
	if index < 0 {
		return trimmed, "", false, nil
	}
	path, err = parseQuotedFromConfigPath(strings.TrimSpace(trimmed[index+len("from_config"):]))
	if err != nil {
		return "", "", true, err
	}
	return strings.TrimSpace(trimmed[:index]), path, true, nil
}

func fromConfigKeywordOffset(trimmed string) int {
	const keyword = "from_config"
	for search := 0; search < len(trimmed); {
		relative := strings.Index(trimmed[search:], keyword)
		if relative < 0 {
			return -1
		}
		at := search + relative
		beforeOK := at == 0 || trimmed[at-1] == ' ' || trimmed[at-1] == '\t'
		after := at + len(keyword)
		afterOK := after == len(trimmed) || trimmed[after] == ' ' || trimmed[after] == '\t'
		if beforeOK && afterOK {
			return at
		}
		search = after
	}
	return -1
}

func parseQuotedFromConfigPath(value string) (string, error) {
	if value == "" {
		return "", errors.New("from_config requires a quoted config path")
	}
	quote := value[0]
	if quote != '"' && quote != '\'' && quote != '`' {
		return "", errors.New("from_config path must be quoted")
	}
	end := -1
	escaped := false
	for i := 1; i < len(value); i++ {
		ch := value[i]
		if quote != '`' && escaped {
			escaped = false
			continue
		}
		if quote != '`' && ch == '\\' {
			escaped = true
			continue
		}
		if ch == quote {
			end = i
			break
		}
	}
	if end < 0 {
		return "", errors.New("from_config path has an unterminated quote")
	}
	if tail := strings.TrimSpace(value[end+1:]); tail != "" {
		return "", fmt.Errorf("unexpected text after from_config path: %q", tail)
	}
	if end == 1 {
		return "", errors.New("from_config path must not be empty")
	}
	return value[1:end], nil
}

// DirectiveConfigSection returns the flattened @config/@config.load section
// selected by path, with the path prefix removed from returned keys.
func DirectiveConfigSection(meta map[string]any, path string) (map[string]string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("from_config path must not be empty")
	}
	config := DirectiveConfigValues(meta)
	if len(config) == 0 {
		return nil, errors.New("from_config requires loaded @config values (use @config.load or --config before this directive)")
	}
	if _, scalar := config[path]; scalar {
		return nil, fmt.Errorf("config path %q is a scalar, not a section", path)
	}
	prefix := path + "."
	section := make(map[string]string)
	for key, value := range config {
		if relative, found := strings.CutPrefix(key, prefix); found {
			section[relative] = value
		}
	}
	if len(section) == 0 {
		return nil, fmt.Errorf("config path %q was not found in loaded @config values", path)
	}
	return section, nil
}

// DirectiveConfigValues merges @config metadata with host-provided values.
// Host values take precedence over source defaults.
func DirectiveConfigValues(meta map[string]any) map[string]string {
	out := make(map[string]string)
	if raw, exists := meta["config"]; exists {
		if config, ok := raw.(map[string]string); ok {
			maps.Copy(out, config)
		}
	}
	if raw, exists := meta[HostConfigMetaKey]; exists {
		if config, ok := raw.(map[string]string); ok {
			maps.Copy(out, config)
		}
	}
	return out
}
