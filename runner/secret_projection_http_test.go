package runner

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler/secret"
	"github.com/nexssp/flow/native"
)

func TestProjectionPassesSchemaSecretToHTTPAuthorization(t *testing.T) {
	const token = "projection-http-secret-canary"
	receivedAuthorization := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization := r.Header.Get("Authorization")
		receivedAuthorization <- authorization
		_ = json.NewEncoder(w).Encode(map[string]string{"echo": authorization})
	}))
	defer server.Close()

	cfg, err := BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	source := `@schema ApiRequest {
  APIKey! secret ` + "`json:\"api_key\"`" + `
}
@pipeline call_api
  :request-schema=ApiRequest
  { token: .api_key }
  -> http.request(url: "` + server.URL + `", authorization: .token)
@end
pipeline.call_api
`
	result, err := Execute(t.Context(), cfg, source, "secret-projection-http.nflow", map[string]any{"api_key": token})
	if err != nil {
		t.Fatalf("Execute pipeline: %v", err)
	}

	select {
	case got := <-receivedAuthorization:
		if got != token {
			t.Fatalf("server Authorization = %q, want the schema Secret", got)
		}
	default:
		t.Fatal("HTTP server did not receive the request")
	}

	output, ok := result.Output.(map[string]any)
	if !ok {
		t.Fatalf("output = %T (%#v), want a sanitized result map", result.Output, result.Output)
	}
	body, ok := output["body"].(map[string]any)
	if !ok {
		t.Fatalf("response body = %T (%#v), want map[string]any", output["body"], output["body"])
	}
	if got := body["echo"]; got != secret.Redacted {
		t.Fatalf("response echo = %#v, want redaction marker %q", got, secret.Redacted)
	}
	if strings.Contains(fmt.Sprintf("%#v", result.Output), token) {
		t.Fatal("HTTP result exposed the raw schema Secret")
	}
}
