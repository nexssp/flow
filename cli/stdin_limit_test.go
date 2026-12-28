package cli

import (
	"strings"
	"testing"
)

func TestReadInputBounded(t *testing.T) {
	t.Parallel()
	data, exceeded, err := readInputBounded(strings.NewReader("12345"), 5)
	if err != nil || exceeded || string(data) != "12345" {
		t.Fatalf("exact-limit read = %q, exceeded=%t, err=%v", data, exceeded, err)
	}
	data, exceeded, err = readInputBounded(strings.NewReader("123456"), 5)
	if err != nil || !exceeded || data != nil {
		t.Fatalf("over-limit read = %q, exceeded=%t, err=%v; want nil/true/nil", data, exceeded, err)
	}
}
