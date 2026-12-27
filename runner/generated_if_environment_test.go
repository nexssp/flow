package runner

import (
	"reflect"
	"testing"

	"github.com/nexssp/flow/compiler"
)

func TestGeneratedIfReferencedEnvironmentMatchesBuildExpressionEnv(t *testing.T) {
	type input struct {
		Result map[string]any `json:"result"`
		Len    int            `json:"len"`
		OK     bool           `json:"ok"`
	}
	inputs := []any{
		map[string]any{"ok": true},
		map[string]any{"result": map[string]any{"ok": true}, "ok": true},
		input{Result: map[string]any{"ok": true}, Len: 3, OK: true},
	}
	for index, value := range inputs {
		source := compiler.BuildExpressionEnv(value)
		generated := generatedIfReferencedEnvironment(value, []string{"result", "len", "ok"})
		for _, name := range []string{"result", "len", "ok"} {
			sourceValue, sourceExists := source[name]
			generatedValue, generatedExists := generated[name]
			if sourceExists != generatedExists || !reflect.DeepEqual(sourceValue, generatedValue) {
				t.Fatalf("input %d name %q: source = (%#v, %t), generated = (%#v, %t)", index, name, sourceValue, sourceExists, generatedValue, generatedExists)
			}
		}
	}
}
