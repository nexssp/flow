package external

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xtest/ktest"
)

func TestHTTPRequestErrorsDoNotExposeURLSecrets(t *testing.T) {
	t.Parallel()

	const canary = "query-secret-canary"
	t.Run("malformed URL", func(t *testing.T) {
		t.Parallel()
		requestURL := "http://%zz/private?access_token=" + canary
		_, err := action.InvokeAny(t.Context(), HTTPRequest, map[string]any{"url": requestURL})
		ktest.RequireErrorKind(t, err, xerr.KindInternal)
		ktest.RequireStringNotContains(t, err.Error(), canary)
		ktest.RequireStringNotContains(t, err.Error(), "access_token")
		ktest.RequireStringNotContains(t, err.Error(), "/private")
	})

	t.Run("status response", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()

		requestURL := server.URL + "/private/" + canary + "?access_token=" + canary
		_, err := action.InvokeAny(t.Context(), HTTPRequest, map[string]any{"url": requestURL})
		ktest.RequireErrorKind(t, err, xerr.KindUnavailable)
		ktest.RequireStringNotContains(t, err.Error(), canary)
		ktest.RequireStringNotContains(t, err.Error(), "access_token")
		ktest.RequireStringNotContains(t, err.Error(), "/private/")
		ktest.RequireStringContains(t, err.Error(), server.Listener.Addr().String())
	})

	t.Run("transport failure", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		requestURL := strings.Replace(server.URL, "http://", "http://alice:password@", 1) + "/private?access_token=" + canary
		server.Close()

		_, err := action.InvokeAny(t.Context(), HTTPRequest, map[string]any{"url": requestURL})
		ktest.RequireErrorKind(t, err, xerr.KindUnavailable)
		ktest.RequireStringNotContains(t, err.Error(), canary)
		ktest.RequireStringNotContains(t, err.Error(), "access_token")
		ktest.RequireStringNotContains(t, err.Error(), "alice")
		ktest.RequireStringNotContains(t, err.Error(), "password")
		ktest.RequireStringNotContains(t, err.Error(), "/private")
		ktest.RequireStringContains(t, err.Error(), strings.TrimPrefix(server.URL, "http://"))
	})

	t.Run("blocked internal redirect", func(t *testing.T) {
		t.Parallel()
		const redirectToken = "redirect-query-secret"
		var redirectURL string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, redirectURL, http.StatusFound)
		}))
		defer server.Close()
		redirectURL = strings.Replace(server.URL, "127.0.0.1", "localhost", 1) + "/admin?access_token=" + redirectToken

		_, err := action.InvokeAny(t.Context(), HTTPRequest, map[string]any{"url": server.URL + "/start"})
		ktest.RequireErrorKind(t, err, xerr.KindUnavailable)
		ktest.RequireStringContains(t, err.Error(), "refusing redirect to internal host")
		ktest.RequireStringNotContains(t, err.Error(), redirectToken)
		ktest.RequireStringNotContains(t, err.Error(), "access_token")
		ktest.RequireStringNotContains(t, err.Error(), "/admin")
	})
}
