package compiler

import (
	"context"
	"strings"
	"testing"
)

func TestImportSourceRejectsInvalidNamespaceAtIncludePosition(t *testing.T) {
	err := importSourceAt(
		context.Background(), nil, nil, nil,
		DirectiveReq{File: "root.nflow", I: 2},
		"child.nflow", "bad/name", SourceSpan{}, SourceSpan{}, SourceSpan{}, false,
	)
	if err == nil || !strings.Contains(err.Error(), "invalid namespace") {
		t.Fatalf("importSourceAt error = %v, want invalid-namespace diagnostic", err)
	}
	position, ok := PositionOf(err)
	if !ok || position.File != "root.nflow" || position.Line != 3 {
		t.Fatalf("include error position = %#v (found %t), want root.nflow:3", position, ok)
	}
}

func TestValidSourceNamespacePreservesFlowNamespaceTokens(t *testing.T) {
	for _, test := range []struct {
		name      string
		namespace string
		valid     bool
	}{
		{name: "identifier", namespace: "my_utils", valid: true},
		{name: "hyphenated include filename", namespace: "my-utils", valid: true},
		{name: "virtual source name", namespace: "virtual-not-on-disk", valid: true},
		{name: "Flow keyword used as include alias", namespace: "type", valid: true},
		{name: "path separator", namespace: "bad/name"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := validSourceNamespace(test.namespace); got != test.valid {
				t.Fatalf("validSourceNamespace(%q) = %t, want %t", test.namespace, got, test.valid)
			}
		})
	}
}
