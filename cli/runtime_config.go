package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/nexssp/flow/compiler"
	configext "github.com/nexssp/flow/extensions/config"
)

// takeRuntimeConfigFlags removes --config flags from args and returns the
// flattened host configuration they select. Both --config PATH and
// --config=PATH are accepted.
func takeRuntimeConfigFlags(args []string) (result map[string]string, remaining []string, err error) {
	remaining = make([]string, 0, len(args))
	path := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		var candidate string
		switch {
		case arg == "--config":
			if i+1 >= len(args) {
				return nil, nil, errors.New("--config requires a path")
			}
			candidate = args[i+1]
			i++
		case strings.HasPrefix(arg, "--config="):
			candidate = strings.TrimPrefix(arg, "--config=")
			if candidate == "" {
				return nil, nil, errors.New("--config requires a path")
			}
		default:
			remaining = append(remaining, arg)
			continue
		}
		if path != "" {
			return nil, nil, errors.New("--config may only be provided once")
		}
		path = candidate
	}
	if path == "" {
		return nil, remaining, nil
	}
	values, err := loadRuntimeConfig(path)
	if err != nil {
		return nil, nil, err
	}
	return values, remaining, nil
}

func loadRuntimeConfig(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("--config %q: %w", path, err)
	}
	ext := strings.ToLower(filepath.Ext(path))
	var raw map[string]any
	if ext == ".yaml" || ext == ".yml" {
		if unmarshalErr := yaml.Unmarshal(data, &raw); unmarshalErr != nil {
			return nil, fmt.Errorf("--config %q: %w", path, unmarshalErr)
		}
		if raw == nil {
			return nil, fmt.Errorf("--config %q: document must be an object", path)
		}
	} else {
		raw, err = configext.DecodeFile(data, ext)
		if err != nil {
			return nil, fmt.Errorf("--config %q: %w", path, err)
		}
	}
	values, err := configext.Flatten("", raw)
	if err != nil {
		return nil, fmt.Errorf("--config %q: %w", path, err)
	}
	return values, nil
}

// runtimeConfigContext makes --config values available to preprocess-time
// @config references and directive from_config bindings without requiring a
// source @config.load directive.
func runtimeConfigContext(ctx context.Context, args []string) (context.Context, error) {
	values, _, err := takeRuntimeConfigFlags(args)
	if err != nil {
		return ctx, err
	}
	if len(values) == 0 {
		return ctx, nil
	}
	return compiler.WithCompileConfig(ctx, values, nil), nil
}
