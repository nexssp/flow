package schema

import (
	"strings"
	"testing"
	"time"

	"github.com/nexssp/kernel/xerr"
)

func TestApplyJSONDefaultsSupportsDurationFormsAndNestedDefaults(t *testing.T) {
	nested := Schema{Name: "Limits", Fields: []Field{
		{Name: "Retries", JSONName: "retries", Type: "int8", Kind: KindInt, Tags: map[string]string{"default": "3"}},
		{Name: "Timeout", JSONName: "timeout", Type: "time.Duration", Kind: KindDuration, Tags: map[string]string{"default": "2s"}},
	}}
	root := Schema{Name: "Request", Fields: []Field{
		{Name: "Timeout", JSONName: "timeout", Type: "time.Duration", Kind: KindDuration},
		{Name: "Limits", JSONName: "limits", Type: "Limits", Kind: KindStruct, NestedSchema: &nested},
	}}
	for _, test := range []struct {
		name string
		json string
		want time.Duration
	}{
		{name: "duration string", json: `{"timeout":"5s","limits":{}}`, want: 5 * time.Second},
		{name: "nanoseconds", json: `{"timeout":5000000000,"limits":{}}`, want: 5 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := ApplyJSONDefaults(root, []byte(test.json))
			if err != nil {
				t.Fatal(err)
			}
			if got["timeout"] != test.want {
				t.Errorf("timeout = %#v, want %s", got["timeout"], test.want)
			}
			limits, ok := got["limits"].(map[string]any)
			if !ok {
				t.Fatalf("limits = %#v, want object", got["limits"])
			}
			if limits["retries"] != int8(3) || limits["timeout"] != 2*time.Second {
				t.Errorf("nested defaults = %#v, want int8(3) and 2s", limits)
			}
		})
	}
}

func TestApplyJSONDefaultsRejectsTrailingValuesAndNumericOverflow(t *testing.T) {
	schema := Schema{Name: "Request", Fields: []Field{{
		Name: "Count", JSONName: "count", Type: "int8", Kind: KindInt,
	}}}
	for _, test := range []struct {
		name string
		json string
		want string
	}{
		{name: "trailing value", json: `{"count":1} {"count":2}`, want: "trailing values"},
		{name: "integer overflow", json: `{"count":128}`, want: "invalid numeric value"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := ApplyJSONDefaults(schema, []byte(test.json))
			if err == nil || xerr.KindFrom(err) != xerr.KindValidation {
				t.Fatalf("error = %v, want classified validation error", err)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestNormalizeInputObjectConvertsDurationWithoutMutatingInput(t *testing.T) {
	declared := Schema{Name: "Request", Fields: []Field{{
		Name: "Timeout", JSONName: "timeout", Type: "duration", Kind: KindDuration,
	}}}
	input := map[string]any{"timeout": "5s"}
	got, err := NormalizeInputObject(declared, input)
	if err != nil {
		t.Fatal(err)
	}
	if got["timeout"] != 5*time.Second {
		t.Errorf("normalized timeout = %#v, want 5s", got["timeout"])
	}
	if input["timeout"] != "5s" {
		t.Errorf("NormalizeInputObject mutated caller input: %#v", input)
	}
}
