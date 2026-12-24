package compiler

import (
	"context"
	"strings"
	"testing"
)

func TestBuildPayloadMergesArgumentMapSpread(t *testing.T) {
	t.Parallel()
	atom := &Atom{
		Name:       "test.action",
		ArgSpreads: []*Value{{Kind: ValueRef, Ref: "defaults"}},
		Args: map[string]*Value{
			"url": {Kind: ValueRef, Ref: "url"},
		},
	}
	payload, err := buildPayload(context.Background(), map[string]any{
		"defaults": map[string]any{"timeout": 5, "retries": 2},
		"url":      "/v1",
	}, atom)
	if err != nil {
		t.Fatalf("buildPayload: %v", err)
	}
	if payload["timeout"] != 5 || payload["retries"] != 2 || payload["url"] != "/v1" {
		t.Fatalf("payload = %#v, want spread defaults and explicit url", payload)
	}
}

func TestBuildExplicitArgumentsPayloadUsesInputOnlyForArgumentResolution(t *testing.T) {
	t.Parallel()
	input := map[string]any{"prompt": "outer context prompt", "trace": "outer trace context"}
	payload, err := buildExplicitArgumentsPayload(context.Background(), input, &Atom{
		Name: "test.action",
		Args: map[string]*Value{
			"user":   {Kind: ValueRef, Ref: "prompt"},
			"schema": {Kind: ValueString, Str: "Output"},
		},
	})
	if err != nil {
		t.Fatalf("buildExplicitArgumentsPayload: %v", err)
	}
	if len(payload) != 2 || payload["user"] != "outer context prompt" || payload["schema"] != "Output" {
		t.Fatalf("explicit argument payload = %#v, want only resolved user and schema fields", payload)
	}
}

func TestBuildPayloadArgumentMapSpreadLaterWins(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		spreads   []*Value
		args      map[string]*Value
		state     map[string]any
		wantKey   string
		wantValue any
	}{
		{
			name:    "spread with explicit key",
			spreads: []*Value{{Kind: ValueRef, Ref: "defaults"}},
			args:    map[string]*Value{"url": {Kind: ValueRef, Ref: "url"}},
			state: map[string]any{
				"defaults": map[string]any{"url": "/defaults"},
				"url":      "/explicit",
			},
			wantKey:   "url",
			wantValue: "/explicit",
		},
		{
			name: "two spreads",
			spreads: []*Value{
				{Kind: ValueRef, Ref: "defaults"},
				{Kind: ValueRef, Ref: "overrides"},
			},
			state: map[string]any{
				"defaults":  map[string]any{"timeout": 5},
				"overrides": map[string]any{"timeout": 10},
			},
			wantKey:   "timeout",
			wantValue: 10,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			payload, err := buildPayload(context.Background(), tc.state, &Atom{
				Name:       "test.action",
				ArgSpreads: tc.spreads,
				Args:       tc.args,
			})
			if err != nil {
				t.Fatalf("buildPayload error = %v", err)
			}
			if payload[tc.wantKey] != tc.wantValue {
				t.Fatalf("payload[%q] = %#v, want %#v", tc.wantKey, payload[tc.wantKey], tc.wantValue)
			}
		})
	}
}

func TestResolveValueMergesNestedObjectSpreads(t *testing.T) {
	t.Parallel()
	value := &Value{
		Kind:    ValueMap,
		Spreads: []*Value{{Kind: ValueRef, Ref: "labels"}},
		Map: []MapEntry{
			{Key: "owner", Value: &Value{Kind: ValueString, Str: "srcpack"}},
			{Key: "team", Value: &Value{Kind: ValueString, Str: "override"}},
		},
	}
	resolved, err := resolveValue(context.Background(), value, map[string]any{
		"labels": map[string]any{"team": "flow", "tier": "core"},
	})
	if err != nil {
		t.Fatalf("resolveValue error = %v", err)
	}
	want := map[string]any{"team": "override", "tier": "core", "owner": "srcpack"}
	got, ok := resolved.(map[string]any)
	if !ok || len(got) != len(want) {
		t.Fatalf("resolveValue = %#v, want %#v", resolved, want)
	}
	for key, expected := range want {
		if got[key] != expected {
			t.Fatalf("resolved[%q] = %#v, want %#v", key, got[key], expected)
		}
	}
}

func TestBuildPayloadRejectsNonObjectArgumentMapSpread(t *testing.T) {
	t.Parallel()
	_, err := buildPayload(context.Background(), map[string]any{"timeout": 5}, &Atom{
		Name:       "test.action",
		ArgSpreads: []*Value{{Kind: ValueRef, Ref: "timeout"}},
	})
	if err == nil || !strings.Contains(err.Error(), "must resolve to an object") {
		t.Fatalf("buildPayload error = %v, want non-object spread error", err)
	}
}

func TestBuildPayloadPreservesCLIReferenceString(t *testing.T) {
	t.Parallel()
	payload, err := buildPayload(context.Background(), nil, &Atom{
		Name: "test.action",
		Args: map[string]*Value{
			"value": {Kind: ValueString, Str: "42", preserveString: true},
		},
	})
	if err != nil {
		t.Fatalf("buildPayload: %v", err)
	}
	if got, ok := payload["value"].(string); !ok || got != "42" {
		t.Fatalf("payload value = %#v, want preserved string \"42\"", payload["value"])
	}
}

func TestArgumentMapSpreadDefersRequiredSchemaFieldValidation(t *testing.T) {
	t.Parallel()
	schema := []ArgFieldSpec{{Name: "handler", Kind: ArgCapabilityRef}}
	atom := &Atom{Name: "test.request"}
	if err := resolveArgSchema(nil, atom, schema); err == nil || !strings.Contains(err.Error(), "required capability reference") {
		t.Fatalf("schema error without spread = %v, want required capability reference", err)
	}
	atom.ArgSpreads = []*Value{{Kind: ValueRef, Ref: "defaults"}}
	if err := resolveArgSchema(nil, atom, schema); err != nil {
		t.Fatalf("schema error with runtime spread = %v, want deferred validation", err)
	}
}
