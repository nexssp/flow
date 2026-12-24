package projection

import (
	"context"
	"fmt"
	"testing"

	"github.com/nexssp/kernel/action"
)

func BenchmarkProjectionActionInjectedRoot(b *testing.B) {
	benchmarkProjectionActionInjectedRoot(b, 32)
}

func BenchmarkProjectionActionInjectedRootWide(b *testing.B) {
	benchmarkProjectionActionInjectedRoot(b, 4096)
}

func benchmarkProjectionActionInjectedRoot(b *testing.B, unusedFields int) {
	const raw = "name: .name, selected: .nested.selected.value"
	root := make(map[string]any, unusedFields+2)
	root["name"] = "Julia"
	root["nested"] = map[string]any{"selected": map[string]any{"value": 42}, "unused": "ignored"}
	for index := range unusedFields {
		root[fmt.Sprintf("unused_%d", index)] = index
	}
	input := map[string]any{"raw": raw, expressionRootName: root}
	project := projectionAction(NewExprEvaluator())
	ctx := context.Background()
	if _, err := action.InvokeAny(ctx, project, input); err != nil {
		b.Fatalf("warmup projection: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := action.InvokeAny(ctx, project, input); err != nil {
			b.Fatal(err)
		}
	}
}
