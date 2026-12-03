package secret

import "testing"

func BenchmarkContains(b *testing.B) {
	cases := []struct {
		name  string
		value any
		want  bool
	}{
		{name: "nil"},
		{name: "string", value: "ordinary value"},
		{name: "number", value: int64(42)},
		{name: "bool", value: true},
		{name: "secret_value", value: New("benchmark-secret"), want: true},
		{name: "plain_map", value: map[string]any{"name": "ordinary", "attempt": 3}},
		{name: "secret_map", value: map[string]any{"token": New("benchmark-secret")}, want: true},
		{name: "nested_secret", value: []any{map[string]any{"token": New("benchmark-secret")}}, want: true},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			if got := Contains(tc.value); got != tc.want {
				b.Fatalf("Contains(%T) = %t, want %t", tc.value, got, tc.want)
			}
			for b.Loop() {
				Contains(tc.value)
			}
		})
	}
}
