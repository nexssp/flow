package config

import (
	"context"
	"fmt"
	"slices"
	"strings"

	compiler "github.com/nexssp/flow/compiler"
)

const (
	// CLIFlagsMetadataKey maps a @config key to the flag aliases declared by
	// its inline `:cli="..."` modifier. Values are stored as []string.
	CLIFlagsMetadataKey = "config_cli_flags"
	// CLIDescriptionsMetadataKey maps a @config key to its inline `:desc`
	// help text. Values are stored as string.
	CLIDescriptionsMetadataKey = "config_cli_descriptions"
)

// CLIFlag is the parsed command-line metadata attached to one @config key.
type CLIFlag struct {
	Aliases []string
	Usage   string
}

// CLIFlagsFromMeta returns the CLI metadata collected by @config directives.
func CLIFlagsFromMeta(meta map[string]any) map[string]CLIFlag {
	flags, _ := meta[CLIFlagsMetadataKey].(map[string][]string)
	descriptions, _ := meta[CLIDescriptionsMetadataKey].(map[string]string)
	if len(flags) == 0 && len(descriptions) == 0 {
		return nil
	}
	result := make(map[string]CLIFlag, len(flags))
	for key, aliases := range flags {
		result[key] = CLIFlag{
			Aliases: append([]string(nil), aliases...),
			Usage:   descriptions[key],
		}
	}
	return result
}

// ConfigDirective parses both the single-line form
// `@config:key=value` and the block form `@config { key: value, ... }`.
// Each pair is written to meta["config"] under its key.
var ConfigDirective = compiler.Directive{
	Name:        "config",
	Example:     "@config:strict=true\n@config {\n  retries: 3 :cli=\"r\"\n}",
	Handler:     handleConfig,
	OpaqueBlock: true,
}

func handleConfig(_ context.Context, req compiler.DirectiveReq) (compiler.DirectiveRes, error) {
	cfg := metaConfig(req.Out)
	line := strings.TrimSpace(req.Lines[req.I])

	if _, _, ok := strings.Cut(line, "{"); ok {
		body, next, err := compiler.ReadBlock(req.Lines, req.I)
		if err != nil {
			return compiler.DirectiveRes{}, compiler.SourceError(compiler.Position{File: req.File, Line: req.I + 1}, "@config: %v", err)
		}
		flags := metaConfigCLIFlags(req.Out)
		descriptions := metaConfigCLIDescriptions(req.Out)
		for _, entry := range body {
			if err := parseConfigEntry(entry, cfg, flags, descriptions); err != nil {
				return compiler.DirectiveRes{}, compiler.SourceError(compiler.Position{File: req.File, Line: req.I + 1}, "@config: %v", err)
			}
		}
		return compiler.DirectiveRes{Next: next}, nil
	}

	rest := strings.TrimPrefix(line, "@config:")
	if eq := strings.IndexByte(rest, '='); eq > 0 {
		key := strings.TrimSpace(rest[:eq])
		value := strings.Trim(strings.TrimSpace(rest[eq+1:]), `"'`)
		if !validConfigKey(key) {
			return compiler.DirectiveRes{}, compiler.SourceError(compiler.Position{File: req.File, Line: req.I + 1}, "@config: invalid key %q", key)
		}
		cfg[key] = value
	} else {
		return compiler.DirectiveRes{}, compiler.SourceError(compiler.Position{File: req.File, Line: req.I + 1}, "@config: expected :key=value")
	}
	return compiler.DirectiveRes{Next: req.I + 1}, nil
}

// parseConfigLine parses one `key: value` pair. Inline modifiers of the
// form ` :cli="..."` are stripped before the value is stored.
func parseConfigLine(line string, cfg map[string]string) error {
	return parseConfigEntry(line, cfg, nil, nil)
}

func parseConfigEntry(line string, cfg map[string]string, flags map[string][]string, descriptions map[string]string) error {
	line = strings.TrimSuffix(strings.TrimSpace(line), ",")
	if line == "" {
		return nil
	}
	colonIndex := strings.IndexByte(line, ':')
	if colonIndex <= 0 {
		return fmt.Errorf("expected key: value, got %q", line)
	}
	key := strings.TrimSpace(line[:colonIndex])
	if !validConfigKey(key) {
		return fmt.Errorf("invalid key %q", key)
	}
	valuePart, modifierPart := splitInlineModifiers(strings.TrimSpace(line[colonIndex+1:]))
	raw := strings.TrimSuffix(strings.TrimSpace(valuePart), ",")
	cfg[key] = strings.Trim(strings.TrimSpace(raw), `"', `)
	modifiers := parseConfigModifiers(modifierPart)
	if aliases, exists := modifiers["cli"]; exists {
		parsed := parseFlagAliases(aliases)
		if len(parsed) > 0 && flags != nil {
			flags[key] = parsed
		}
	}
	if description, exists := modifiers["desc"]; exists {
		if descriptions != nil {
			descriptions[key] = description
		}
	} else if description, exists := modifiers["description"]; exists {
		if descriptions != nil {
			descriptions[key] = description
		}
	}
	return nil
}

func parseFlagAliases(raw string) []string {
	var aliases []string
	for part := range strings.SplitSeq(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" || part == "positional" || part == "args" {
			continue
		}
		if !slices.Contains(aliases, part) {
			aliases = append(aliases, part)
		}
	}
	return aliases
}

func metaConfigCLIFlags(out map[string]any) map[string][]string {
	flags, _ := out[CLIFlagsMetadataKey].(map[string][]string)
	if flags == nil {
		flags = make(map[string][]string)
		out[CLIFlagsMetadataKey] = flags
	}
	return flags
}

func metaConfigCLIDescriptions(out map[string]any) map[string]string {
	descriptions, _ := out[CLIDescriptionsMetadataKey].(map[string]string)
	if descriptions == nil {
		descriptions = make(map[string]string)
		out[CLIDescriptionsMetadataKey] = descriptions
	}
	return descriptions
}

func splitInlineModifiers(s string) (value, modifiers string) {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'', '`':
			quote = c
		case ' ':
			if i+1 < len(s) && s[i+1] == ':' {
				return strings.TrimRight(s[:i], " \t"), s[i+1:]
			}
		}
	}
	return s, ""
}

//nolint:gocyclo // Small scanner for :name="value" inline config modifiers.
func parseConfigModifiers(text string) map[string]string {
	modifiers := make(map[string]string)
	for index := 0; index < len(text); {
		if text[index] != ':' {
			index++
			continue
		}
		index++
		start := index
		for index < len(text) && (text[index] == '_' || text[index] == '-' ||
			text[index] >= 'a' && text[index] <= 'z' ||
			text[index] >= 'A' && text[index] <= 'Z' ||
			text[index] >= '0' && text[index] <= '9') {
			index++
		}
		name := strings.ToLower(text[start:index])
		if name == "" {
			continue
		}
		for index < len(text) && (text[index] == ' ' || text[index] == '\t') {
			index++
		}
		if index >= len(text) || text[index] != '=' {
			modifiers[name] = ""
			continue
		}
		index++
		for index < len(text) && (text[index] == ' ' || text[index] == '\t') {
			index++
		}
		if index >= len(text) {
			modifiers[name] = ""
			continue
		}
		if quote := text[index]; quote == '"' || quote == '\'' || quote == '`' {
			index++
			var value strings.Builder
			for index < len(text) {
				c := text[index]
				if c == '\\' && quote != '`' && index+1 < len(text) {
					index++
					value.WriteByte(text[index])
					index++
					continue
				}
				index++
				if c == quote {
					break
				}
				value.WriteByte(c)
			}
			modifiers[name] = value.String()
			continue
		}
		start = index
		for index < len(text) && text[index] != ' ' && text[index] != '\t' {
			index++
		}
		modifiers[name] = text[start:index]
	}
	return modifiers
}

func validConfigKey(key string) bool {
	if key == "" || strings.HasPrefix(key, "@") || strings.ContainsAny(key, "{}:,= \t\"'`") {
		return false
	}
	return true
}

// stripInlineModifiers truncates a value at the first ` :` outside
// quotes, turning `3 :cli="r"` into `3`.
func stripInlineModifiers(s string) string {
	value, _ := splitInlineModifiers(s)
	return value
}
