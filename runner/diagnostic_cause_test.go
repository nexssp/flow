package runner

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xerr"
)

func TestFormatErrorDetailShowsTransportCause(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		panic(http.ErrAbortHandler) // close the connection without a response
	}))
	defer server.Close()

	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/api/chat?key=hidden", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	response, transportErr := server.Client().Do(request)
	if transportErr == nil {
		_ = response.Body.Close()
		t.Fatal("expected a transport error")
	}
	inner := xerr.Internal("llm: unclassified provider transport failure", transportErr)
	outer := xerr.Internal(`ai.team: agent "planner" turn failed: `+inner.Message, inner)

	got := FormatErrorDetail(outer, "", "", false)
	t.Log("\n" + got)
	for _, want := range []string{"cause: Post", "/api/chat?…", "EOF"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "hidden") || strings.Count(got, "unclassified") != 1 {
		t.Fatalf("leaked query or repeated message:\n%s", got)
	}
}
