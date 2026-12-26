package compiler

import "testing"

func TestSnakeCase(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"OrderID":       "order_id",
		"SKU":           "sku",
		"HTTPServer":    "http_server",
		"Version2ID":    "version2_id",
		"already_snake": "already_snake",
		"HélloWorld":    "héllo_world",
	}
	for input, want := range tests {
		t.Run(input, func(t *testing.T) {
			t.Parallel()
			if got := SnakeCase(input); got != want {
				t.Fatalf("SnakeCase(%q) = %q, want %q", input, got, want)
			}
		})
	}
}
