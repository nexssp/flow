package cli

import "testing"

func TestColorEnabledForTerminal(t *testing.T) {
	for _, tc := range []struct {
		name       string
		isTerminal bool
		noColor    string
		want       bool
	}{
		{name: "terminal", isTerminal: true, want: true},
		{name: "empty NO_COLOR", isTerminal: true, noColor: "", want: true},
		{name: "non-empty NO_COLOR", isTerminal: true, noColor: "1", want: false},
		{name: "zero NO_COLOR", isTerminal: true, noColor: "0", want: false},
		{name: "redirected output", isTerminal: false, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := colorEnabledForTerminal(tc.isTerminal, tc.noColor); got != tc.want {
				t.Fatalf("colorEnabledForTerminal(%t, %q) = %t, want %t", tc.isTerminal, tc.noColor, got, tc.want)
			}
		})
	}
}
