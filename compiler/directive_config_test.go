package compiler

import (
	"context"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func TestSplitFromConfigClause(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		header string
		base   string
		path   string
		found  bool
	}{
		{name: "absent", header: "generator", base: "generator"},
		{name: "double quote", header: `generator from_config "occ.generator"`, base: "generator", path: "occ.generator", found: true},
		{name: "single quote", header: `cache from_config 'storage.cache'`, base: "cache", path: "storage.cache", found: true},
		{name: "backtick", header: "primary from_config `database.primary`", base: "primary", path: "database.primary", found: true},
		{name: "spaces in path", header: `generator from_config " models.generator "`, base: "generator", path: " models.generator ", found: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			base, path, found, err := SplitFromConfigClause(test.header)
			ktest.RequireNoError(t, err)
			ktest.RequireEqual(t, found, test.found)
			ktest.RequireEqual(t, base, test.base)
			ktest.RequireEqual(t, path, test.path)
		})
	}
}

func TestSplitFromConfigClauseRejectsMalformedInput(t *testing.T) {
	t.Parallel()
	tests := []string{
		`generator from_config`,
		`generator from_config generator`,
		`generator from_config "generator`,
		`generator from_config ""`,
		`generator from_config "generator" trailing`,
	}
	for _, header := range tests {
		t.Run(header, func(t *testing.T) {
			_, _, found, err := SplitFromConfigClause(header)
			ktest.RequireCondition(t, found, "malformed clause must be reported as found")
			ktest.RequireNotNil(t, err)
		})
	}
}

func TestDirectiveConfigSection(t *testing.T) {
	t.Parallel()
	meta := map[string]any{"config": map[string]string{
		"models.generator.provider": "openai-compatible",
		"models.generator.model":    "example-model",
		"models.generator.timeout":  "30s",
		"models.planner.model":      "planner-model",
		"other.value":               "x",
	}}
	section, err := DirectiveConfigSection(meta, "models.generator")
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, section, map[string]string{
		"provider": "openai-compatible",
		"model":    "example-model",
		"timeout":  "30s",
	})
}

func TestDirectiveConfigSectionErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		meta map[string]any
		path string
	}{
		{name: "empty path", meta: map[string]any{"config": map[string]string{"models.x": "1"}}, path: ""},
		{name: "missing config", meta: map[string]any{}, path: "models.x"},
		{name: "invalid metadata", meta: map[string]any{"config": 1}, path: "models.x"},
		{name: "missing section", meta: map[string]any{"config": map[string]string{"models.x": "1"}}, path: "models.y"},
		{name: "scalar section", meta: map[string]any{"config": map[string]string{"models.x": "1"}}, path: "models.x"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := DirectiveConfigSection(test.meta, test.path)
			ktest.RequireNotNil(t, err)
		})
	}
}

func TestHostConfigSeedsDirectiveConfig(t *testing.T) {
	t.Parallel()
	_, meta, err := PreprocessWithOptions(
		context.Background(),
		nil,
		"",
		"host-config.nflow",
		WithConfigMap(map[string]string{
			"models.generator.provider": "openai-compatible",
			"models.generator.model":    "host-model",
		}),
	)
	ktest.RequireNoError(t, err)
	section, err := DirectiveConfigSection(meta, "models.generator")
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, section["provider"], "openai-compatible")
	ktest.RequireEqual(t, section["model"], "host-model")
}
