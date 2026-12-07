package external

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler/secret"
)

func TestCheckHTTPRedirectHeaderAndInternalHostPolicy(t *testing.T) {
	t.Run("same origin preserves headers", func(t *testing.T) {
		from, _ := url.Parse("https://api.example.test/start")
		to, _ := url.Parse("https://API.example.test/next")
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, to.String(), http.NoBody)
		req.Header.Set("X-Api-Key", "keep-me")
		if err := checkHTTPRedirect(req, []*http.Request{{URL: from}}); err != nil {
			t.Fatalf("checkHTTPRedirect: %v", err)
		}
		if got := req.Header.Get("X-Api-Key"); got != "keep-me" {
			t.Fatalf("same-origin custom header = %q, want preserved", got)
		}
	})

	t.Run("cross origin removes headers", func(t *testing.T) {
		from, _ := url.Parse("https://api.example.test/start")
		to, _ := url.Parse("https://8.8.8.8/next")
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, to.String(), http.NoBody)
		req.Header.Set("X-Api-Key", "do-not-forward")
		if err := checkHTTPRedirect(req, []*http.Request{{URL: from}}); err != nil {
			t.Fatalf("checkHTTPRedirect: %v", err)
		}
		if len(req.Header) != 0 {
			t.Fatalf("cross-origin headers = %v, want none", req.Header)
		}
	})

	t.Run("cross-origin internal target is rejected", func(t *testing.T) {
		from, _ := url.Parse("https://api.example.test/start")
		to, _ := url.Parse("http://127.0.0.1:8080/secret")
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, to.String(), http.NoBody)
		if err := checkHTTPRedirect(req, []*http.Request{{URL: from}}); err == nil {
			t.Fatal("redirect to loopback target was allowed")
		}
	})
}

// TestErrorFromStatus covers the status→kind mapping in isolation.
// The HTTP round-trip itself is httptest territory and would duplicate
// net/http's own tests.
func TestErrorFromStatus(t *testing.T) {
	t.Parallel()
	cases := []struct {
		status int
		want   xerr.Kind
	}{
		{http.StatusBadRequest, xerr.KindBadRequest},
		{http.StatusUnauthorized, xerr.KindUnauthorized},
		{http.StatusForbidden, xerr.KindForbidden},
		{http.StatusNotFound, xerr.KindNotFound},
		{http.StatusMethodNotAllowed, xerr.KindMethodNotAllowed},
		{http.StatusConflict, xerr.KindConflict},
		{http.StatusTooManyRequests, xerr.KindTooManyRequests},
		{http.StatusRequestTimeout, xerr.KindTimeout},
		{http.StatusGatewayTimeout, xerr.KindTimeout},
		{http.StatusBadGateway, xerr.KindUnavailable},
		{http.StatusServiceUnavailable, xerr.KindUnavailable},
		{http.StatusInternalServerError, xerr.KindUnavailable},
		{http.StatusNotImplemented, xerr.KindUnavailable},
		{http.StatusHTTPVersionNotSupported, xerr.KindUnavailable},
		{http.StatusTeapot, xerr.KindBadRequest}, // 4xx unknown → BadRequest
	}
	for _, c := range cases {
		t.Run(http.StatusText(c.status), func(t *testing.T) {
			t.Parallel()
			err := errorFromStatus(c.status, "GET", "https://x")
			ktest.RequireErrorKind(t, err, c.want)
		})
	}
}

func TestBuildBody(t *testing.T) {
	t.Parallel()
	t.Run("nil", func(t *testing.T) {
		t.Parallel()
		r, err := buildBody(nil)
		ktest.RequireNoError(t, err)
		// http.NoBody, not nil: buildBody returns a shared sentinel
		// reader for the empty case so net/http can short-circuit.
		ktest.RequireCondition(t, r == http.NoBody,
			"buildBody(nil) = %T, want http.NoBody", r)
	})
	t.Run("string", func(t *testing.T) {
		t.Parallel()
		r, err := buildBody("hello")
		ktest.RequireNoError(t, err)
		buf := make([]byte, 5)
		_, _ = r.Read(buf)
		ktest.RequireEqual(t, string(buf), "hello")
	})
	t.Run("map", func(t *testing.T) {
		t.Parallel()
		r, err := buildBody(map[string]any{"a": 1})
		ktest.RequireNoError(t, err)
		buf := make([]byte, 7)
		_, _ = r.Read(buf)
		ktest.RequireEqual(t, string(buf), `{"a":1}`)
	})
}

func TestDecodeBody(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   []byte
		want any
	}{
		{"json object", []byte(`{"a":1}`), map[string]any{"a": float64(1)}},
		{"json array", []byte(`[1,2]`), []any{float64(1), float64(2)}},
		{"plain text", []byte("hello"), "hello"},
		{"empty", []byte(""), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ktest.RequireEqual(t, decodeBody(c.in), c.want)
		})
	}
}

func TestHTTPRequestResponseBodyLimit(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		body     string
		tooLarge bool
	}{
		{name: "oversized text", body: strings.Repeat("x", httpResponseMaxBytes+1), tooLarge: true},
		{name: "oversized JSON", body: `"` + strings.Repeat("x", httpResponseMaxBytes-1) + `"`, tooLarge: true},
		{name: "exact limit", body: strings.Repeat("x", httpResponseMaxBytes)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			raw, err := action.InvokeAny(t.Context(), HTTPRequest, map[string]any{"url": server.URL})
			if tc.tooLarge {
				ktest.RequireErrorKind(t, err, xerr.KindValidation)
				ktest.RequireStringContains(t, err.Error(), "http.request: response body exceeds 16777216-byte limit")
				result, ok := raw.(HTTPResult)
				ktest.RequireCondition(t, ok, "result type = %T, want HTTPResult", raw)
				ktest.RequireEqual(t, result, HTTPResult{})
				return
			}

			ktest.RequireNoError(t, err)
			result, ok := raw.(HTTPResult)
			ktest.RequireCondition(t, ok, "result type = %T, want HTTPResult", raw)
			body, ok := result.Body.(string)
			ktest.RequireCondition(t, ok, "body type = %T, want string", result.Body)
			ktest.RequireEqual(t, len(body), httpResponseMaxBytes)
			ktest.RequireEqual(t, body, tc.body)
		})
	}
}

func TestHTTPRequestBearerRequiresSecret(t *testing.T) {
	t.Parallel()
	const token = "bearer-canary-value"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+token {
			t.Errorf("Authorization = %q, want the typed bearer token", got)
		}
		_, _ = w.Write([]byte(`{"echo":"` + token + `"}`))
	}))
	defer server.Close()

	raw, err := action.InvokeAny(t.Context(), HTTPRequest, map[string]any{
		"url": server.URL, "bearer": secret.New(token),
	})
	ktest.RequireNoError(t, err)
	result, ok := raw.(HTTPResult)
	ktest.RequireCondition(t, ok, "result type = %T, want HTTPResult", raw)
	body, ok := result.Body.(map[string]any)
	ktest.RequireCondition(t, ok, "body type = %T, want map[string]any", result.Body)
	ktest.RequireEqual(t, body["echo"], secret.Redacted)

	_, err = action.InvokeAny(t.Context(), HTTPRequest, map[string]any{
		"url": server.URL, "bearer": token,
	})
	ktest.RequireErrorKind(t, err, xerr.KindBadRequest)
	ktest.RequireStringNotContains(t, err.Error(), token)
}

func TestHTTPRequestRejectsEmptyBearer(t *testing.T) {
	t.Parallel()
	called := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called <- struct{}{}
	}))
	defer server.Close()

	_, err := action.InvokeAny(t.Context(), HTTPRequest, map[string]any{
		"url": server.URL, "bearer": secret.New(""),
	})
	ktest.RequireErrorKind(t, err, xerr.KindBadRequest)
	select {
	case <-called:
		t.Fatal("request with an empty bearer secret reached the server")
	default:
	}
}

func TestHTTPRequestAuthorizationRequiresSecret(t *testing.T) {
	t.Parallel()
	const authorization = "Bearer exact-authorization-canary"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != authorization {
			t.Errorf("Authorization header was not forwarded exactly")
		}
		_, _ = w.Write([]byte(`{"echo":"` + authorization + `"}`))
	}))
	defer server.Close()

	raw, err := action.InvokeAny(t.Context(), HTTPRequest, map[string]any{
		"url": server.URL, "authorization": secret.New(authorization),
	})
	ktest.RequireNoError(t, err)
	result, ok := raw.(HTTPResult)
	ktest.RequireCondition(t, ok, "result type = %T, want HTTPResult", raw)
	body, ok := result.Body.(map[string]any)
	ktest.RequireCondition(t, ok, "body type = %T, want map[string]any", result.Body)
	ktest.RequireEqual(t, body["echo"], secret.Redacted)

	_, err = action.InvokeAny(t.Context(), HTTPRequest, map[string]any{
		"url": server.URL, "authorization": authorization,
	})
	ktest.RequireErrorKind(t, err, xerr.KindBadRequest)
	ktest.RequireStringNotContains(t, err.Error(), authorization)

	for _, headerName := range []string{"Authorization", "authorization", "AUTHORIZATION", "aUtHoRiZaTiOn", " Authorization "} {
		for _, headers := range []any{
			map[string]any{headerName: authorization},
			map[string]string{headerName: authorization},
		} {
			_, err = action.InvokeAny(t.Context(), HTTPRequest, map[string]any{
				"url": server.URL, "headers": headers,
			})
			ktest.RequireErrorKind(t, err, xerr.KindBadRequest)
			ktest.RequireStringNotContains(t, err.Error(), authorization)
		}
	}

	_, err = action.InvokeAny(t.Context(), HTTPRequest, map[string]any{
		"url": server.URL, "bearer": secret.New("token"), "authorization": secret.New(authorization),
	})
	ktest.RequireErrorKind(t, err, xerr.KindBadRequest)
	ktest.RequireStringNotContains(t, err.Error(), authorization)

	_, err = action.InvokeAny(t.Context(), HTTPRequest, map[string]any{
		"url": server.URL, "authorization": secret.New(""),
	})
	ktest.RequireErrorKind(t, err, xerr.KindBadRequest)
}

func TestHTTPRequestHeadersAcceptStringMapAndRejectUnsupportedType(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Request-ID"); got != "request-123" {
			t.Errorf("X-Request-ID = %q, want request-123", got)
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	_, err := action.InvokeAny(t.Context(), HTTPRequest, map[string]any{
		"url": server.URL, "headers": map[string]string{"X-Request-ID": "request-123"},
	})
	ktest.RequireNoError(t, err)

	_, err = action.InvokeAny(t.Context(), HTTPRequest, map[string]any{
		"url": server.URL, "headers": []string{"X-Request-ID"},
	})
	ktest.RequireErrorKind(t, err, xerr.KindBadRequest)
}

func TestCheckHTTPRedirectLimitReturnsError(t *testing.T) {
	from, _ := url.Parse("https://api.example.test/start")
	to, _ := url.Parse("https://api.example.test/next")
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, to.String(), http.NoBody)
	via := make([]*http.Request, 10)
	for i := range via {
		via[i] = &http.Request{URL: from}
	}
	err := checkHTTPRedirect(req, via)
	if err == nil || errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("redirect limit error = %v, want a blocking error", err)
	}
	if !strings.Contains(err.Error(), "too many redirects") {
		t.Fatalf("redirect limit error = %q, want too many redirects", err)
	}
}

func TestIsInternalHTTPHostRejectsIPv4MappedIPv6(t *testing.T) {
	for _, host := range []string{"::ffff:127.0.0.1", "::ffff:169.254.169.254"} {
		if !isInternalHTTPHost(context.Background(), host) {
			t.Errorf("mapped internal address %q was accepted", host)
		}
	}
	public, err := netip.ParseAddr("::ffff:8.8.8.8")
	if err != nil {
		t.Fatal(err)
	}
	if isInternalHTTPAddr(public) {
		t.Fatal("mapped public IPv4 address was classified as internal")
	}
}
