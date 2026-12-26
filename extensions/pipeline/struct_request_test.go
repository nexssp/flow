package pipeline

import (
	"testing"

	schemaext "github.com/nexssp/flow/extensions/schema"
)

func TestStructAsObjectAcceptsTypedValues(t *testing.T) {
	type output struct {
		Name string `json:"name"`
	}
	for _, payload := range []any{output{Name: "a"}, &output{Name: "a"}} {
		got, err := structAsObject(schemaext.Schema{Name: "Input"}, payload)
		if err != nil {
			t.Fatal(err)
		}
		object, ok := got.(map[string]any)
		if !ok || object["name"] != "a" {
			t.Fatalf("structAsObject(%T) = %#v", payload, got)
		}
	}
}
