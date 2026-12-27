// Package config provides the @config and @config.load directives that
// populate meta["config"], which OnPreprocess forwards to the compiler
// as a compile-time key-value map.
//
// Typical use:
//
//	@config:strict=true
//	@config {
//	  retries: 3       :cli="r,retries"
//	  timeout: "10s"   :cli="t"
//	}
//	@config.load:path="nexss.yml"
package config

import (
	"embed"
	"sync/atomic"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

const ID = "config"

//go:embed nflows
var fixturesFS embed.FS

func init() {
	compiler.Register(ID, Bundle)
}

func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{
		ID:           ID,
		Libraries:    []action.Library{{Name: ID}},
		Directives:   []compiler.Directive{ConfigDirective, ConfigLoadDirective},
		OnPreprocess: forwardConfigToCompiler,
		Fixtures:     fixturesFS,
	}
}

// yamlLoader holds the optional YAML decoder registered by
// extensions/config_yaml.Bundle. Registration is process-global and remains
// active for the host lifetime once that bundle is explicitly loaded.
var yamlLoader atomic.Pointer[func([]byte) (map[string]any, error)]

// RegisterYAMLLoader installs a YAML decoder. Called from the
// config_yaml bundle factory. Idempotent; later registrations win.
func RegisterYAMLLoader(fn func([]byte) (map[string]any, error)) {
	yamlLoader.Store(&fn)
}

// forwardConfigToCompiler hands the accumulated meta["config"] to the
// compile pipeline via WithConfigMap. The compiler resolves @config.x
// references through it.
func forwardConfigToCompiler(meta map[string]any) compiler.PreprocessContributions {
	cfg, _ := meta["config"].(map[string]string)
	if len(cfg) == 0 {
		return compiler.PreprocessContributions{}
	}
	cliFlags := make(map[string][]string)
	for key, flag := range CLIFlagsFromMeta(meta) {
		if len(flag.Aliases) != 0 {
			cliFlags[key] = flag.Aliases
		}
	}
	options := []compiler.CompileOption{compiler.WithConfigMap(cfg)}
	if len(cliFlags) != 0 {
		options = append(options, compiler.WithConfigCLI(cliFlags))
	}
	return compiler.PreprocessContributions{
		CompileOpts: options,
	}
}

// metaConfig returns the mutable config map stored in out, creating it
// on first access. Directives append to it in source order.
func metaConfig(out map[string]any) map[string]string {
	cfg, _ := out["config"].(map[string]string)
	if cfg == nil {
		cfg = make(map[string]string)
		out["config"] = cfg
	}
	return cfg
}
