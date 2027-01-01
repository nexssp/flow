package main

// config_yaml registers its bundle so `@require config_yaml` resolves,
// but it is not in native.Bundles(): its actions are only mounted when
// a source opts in. The CLI still installs its YAML decoder at startup
// because directive preprocessing may evaluate @config.load before
// requirements are built. Compile-time configuration is opt-in in source.
//
// Every other bundle the CLI ships is imported by native, not here.
import "github.com/nexssp/flow/extensions/config_yaml"

// Preprocessing can read YAML through @config.load before @require bundles
// are built. Install the decoder at CLI startup; the bundle itself is still
// only mounted when a source declares @require config_yaml.
func init() {
	_ = config_yaml.Bundle(nil)
}
