package config

import (
	"context"
	"fmt"
	"strings"

	compiler "github.com/nexssp/flow/compiler"
)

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
		for _, entry := range body {
			if err := parseConfigLine(entry, cfg); err != nil {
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
	raw := stripInlineModifiers(strings.TrimSpace(line[colonIndex+1:]))
	raw = strings.TrimSuffix(strings.TrimSpace(raw), ",")
	cfg[key] = strings.Trim(strings.TrimSpace(raw), `"', `)
	return nil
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
				return strings.TrimRight(s[:i], " \t")
			}
		}
	}
	return s
}
