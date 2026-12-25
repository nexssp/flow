package runtime

import (
	"context"
	"testing"
	"time"
)

func TestApplyDefaultsAndValidateDurationField(t *testing.T) {
	t.Parallel()

	schema := Schema{
		Name: "Timer",
		Fields: []Field{{
			Name: "Timeout", JSONName: "timeout", Kind: KindDuration,
			HasDefault: true, Default: 5 * time.Second,
		}},
	}
	values, err := ApplyDefaultsAndValidate(context.Background(), schema, map[string]any{})
	if err != nil {
		t.Fatalf("ApplyDefaultsAndValidate duration default: %v", err)
	}
	if got := values["timeout"]; got != 5*time.Second {
		t.Fatalf("duration default = %#v, want %s", got, 5*time.Second)
	}

	if _, err := ApplyDefaultsAndValidate(context.Background(), schema, map[string]any{"timeout": "5s"}); err == nil {
		t.Fatal("duration validator accepted a string without the Go-action input normalization boundary")
	}
	values, err = ApplyDefaultsAndValidate(context.Background(), schema, map[string]any{"timeout": 7 * time.Second})
	if err != nil {
		t.Fatalf("ApplyDefaultsAndValidate typed duration: %v", err)
	}
	if got := values["timeout"]; got != 7*time.Second {
		t.Fatalf("typed duration = %#v, want %s", got, 7*time.Second)
	}
}
