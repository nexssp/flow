package runner

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestGeneratedProjectionBuiltinJSONAndCollections(t *testing.T) {
	t.Parallel()
	encoded, err := GeneratedProjectionBuiltin("toJSON", map[string]any{"ok": true})
	encodedText, ok := encoded.(string)
	if err != nil || !ok || !strings.Contains(encodedText, `"ok": true`) {
		t.Fatalf("toJSON = %v, %v", encoded, err)
	}
	decoded, err := GeneratedProjectionBuiltin("fromJSON", `{"ok":true}`)
	if err != nil || !reflect.DeepEqual(decoded, map[string]any{"ok": true}) {
		t.Fatalf("fromJSON = %#v, %v", decoded, err)
	}
	concatenated, err := GeneratedProjectionBuiltin("concat", []any{1}, []any{2, 3})
	if err != nil || !reflect.DeepEqual(concatenated, []any{1, 2, 3}) {
		t.Fatalf("concat = %#v, %v", concatenated, err)
	}
	flattened, err := GeneratedProjectionBuiltin("flatten", []any{1, []any{2, []any{3}}})
	if err != nil || !reflect.DeepEqual(flattened, []any{1, 2, 3}) {
		t.Fatalf("flatten = %#v, %v", flattened, err)
	}
	reversed, err := GeneratedProjectionBuiltin("reverse", []any{1, 2, 3})
	if err != nil || !reflect.DeepEqual(reversed, []any{3, 2, 1}) {
		t.Fatalf("reverse = %#v, %v", reversed, err)
	}
	sorted, err := GeneratedProjectionBuiltin("sort", []any{3, 1, 2}, "desc")
	if err != nil || !reflect.DeepEqual(sorted, []any{3, 2, 1}) {
		t.Fatalf("sort = %#v, %v", sorted, err)
	}
	maximum, err := GeneratedProjectionBuiltin("max", 0, int64(7))
	if err != nil || maximum != int64(7) {
		t.Fatalf("max = %#v, %v", maximum, err)
	}
	value, err := GeneratedProjectionBuiltin("get", map[string]any{"a": 1}, "a")
	if err != nil || value != 1 {
		t.Fatalf("get = %#v, %v", value, err)
	}
}

func TestGeneratedProjectionBuiltinCountAndNow(t *testing.T) {
	t.Parallel()
	count, err := GeneratedProjectionCount([]any{1, 2, 3}, func(item any, _ int) (any, error) {
		value, ok := item.(int)
		if !ok {
			return nil, fmt.Errorf("count item = %T, want int", item)
		}
		return value > 1, nil
	})
	if err != nil || count != 2 {
		t.Fatalf("count = %d, %v", count, err)
	}
	now, err := GeneratedProjectionBuiltin("now")
	if err != nil {
		t.Fatalf("now: %v", err)
	}
	if _, ok := now.(time.Time); !ok {
		t.Fatalf("now = %T, want time.Time", now)
	}
}
