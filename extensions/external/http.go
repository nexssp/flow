package external

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler/secret"
)

// HTTPResult carries the status and the decoded body. JSON responses
// are decoded into any; other bodies are returned as a string.
type HTTPResult struct {
	Status int `json:"status"`
	Body   any `json:"body"`
}

var httpClient = &http.Client{Timeout: 30 * time.Second, CheckRedirect: checkHTTPRedirect}

// G119 is a false positive for this client: same-origin redirects retain
// headers, while cross-origin redirects clear every header and internal
// cross-origin destinations are rejected below.
//
//nolint:gosec // G119: custom redirect policy prevents forwarding sensitive headers across origins.
func checkHTTPRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 {
		return nil
	}
	previous := via[len(via)-1]
	if !sameHTTPOrigin(previous.URL, req.URL) {
		// Custom headers (including API keys) are not covered by net/http's
		// built-in Authorization/Cookie stripping on cross-origin redirects.
		req.Header = make(http.Header)
		if isInternalHTTPHost(req.Context(), req.URL.Hostname()) {
			return errors.New("http.request: refusing redirect to internal host")
		}
	}
	if len(via) >= 10 {
		return errors.New("http.request: too many redirects")
	}
	return nil
}

func sameHTTPOrigin(a, b *url.URL) bool {
	if a == nil || b == nil || !strings.EqualFold(a.Scheme, b.Scheme) || !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if strings.EqualFold(u.Scheme, "https") {
			return "443"
		}
		return "80"
	}
	return port(a) == port(b)
}

func isInternalHTTPHost(ctx context.Context, host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return true
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return isInternalHTTPAddr(ip)
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return true
	}
	for _, result := range ips {
		ip, ok := netip.AddrFromSlice(result.IP)
		if !ok || isInternalHTTPAddr(ip) {
			return true
		}
	}
	return false
}

func isInternalHTTPAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	return !ip.IsGlobalUnicast() || ip.IsPrivate()
}

const httpResponseMaxBytes = 16 << 20

// HTTPRequest performs an HTTP request and maps the status to a
// classified error kind (429 → TooManyRequests, 5xx → Unavailable, …).
// The response body is always returned, even on error, so a fallback
// pipeline can inspect it.
var HTTPRequest = action.New("http.request", func(ctx context.Context, in map[string]any) (HTTPResult, error) {
	reqURL := readStringField(in, "url")
	if reqURL == "" {
		return HTTPResult{}, xerr.BadRequest("http.request: 'url' parameter is required")
	}

	method := strings.ToUpper(readStringField(in, "method"))
	if method == "" {
		method = http.MethodGet
	}

	body, err := buildBody(in["body"])
	if err != nil {
		return HTTPResult{}, xerr.BadRequest("http.request: invalid body: " + err.Error())
	}

	req, err := http.NewRequestWithContext(ctx, method, reqURL, body)
	if err != nil {
		return HTTPResult{}, xerr.Internal("http.request: build request", sanitizeHTTPError(err, in, reqURL))
	}

	err = applyHTTPHeaders(req, in["headers"])
	if err != nil {
		return HTTPResult{}, err
	}
	auth, err := applyHTTPAuthorization(req, in)
	if err != nil {
		return HTTPResult{}, err
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		safeErr := sanitizeHTTPError(err, in, reqURL, req.URL.String())
		return HTTPResult{}, xerr.Unavailable(
			fmt.Sprintf("http.request: %s %s failed", method, safeHTTPErrorURL(req.URL.String())),
			safeErr,
		)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, httpResponseMaxBytes+1))
	if err != nil {
		return HTTPResult{}, xerr.Internal("http.request: read body", sanitizeHTTPError(err, in, reqURL, req.URL.String()))
	}
	if len(raw) > httpResponseMaxBytes {
		return HTTPResult{}, xerr.Validation(fmt.Sprintf("http.request: response body exceeds %d-byte limit", httpResponseMaxBytes))
	}

	result := HTTPResult{Status: resp.StatusCode, Body: decodeBody(raw)}
	if auth.hasBearer || auth.hasAuthorization {
		result.Body = secret.SanitizeWithSources(result.Body, auth.bearer, auth.authorization)
	}

	if resp.StatusCode >= 400 {
		return result, errorFromStatus(resp.StatusCode, method, reqURL)
	}
	return result, nil
}).
	Description("Send HTTP request and decode result").
	Tag("external", "http", "network").
	Build()

type httpAuthorization struct {
	bearer           secret.Value
	authorization    secret.Value
	hasBearer        bool
	hasAuthorization bool
}

func applyHTTPHeaders(req *http.Request, raw any) error {
	switch headers := raw.(type) {
	case nil:
		return nil
	case map[string]any:
		for name, value := range headers {
			if err := setHTTPHeader(req, name, fmt.Sprint(value)); err != nil {
				return err
			}
		}
	case map[string]string:
		for name, value := range headers {
			if err := setHTTPHeader(req, name, value); err != nil {
				return err
			}
		}
	default:
		return xerr.BadRequest("http.request: 'headers' parameter must be a string-keyed map")
	}
	return nil
}

func setHTTPHeader(req *http.Request, name, value string) error {
	if strings.EqualFold(strings.TrimSpace(name), "Authorization") {
		return xerr.BadRequest("http.request: use the typed 'authorization' parameter for Authorization")
	}
	req.Header.Set(name, value)
	return nil
}

func applyHTTPAuthorization(req *http.Request, input map[string]any) (httpAuthorization, error) {
	var auth httpAuthorization
	var err error
	auth.bearer, auth.hasBearer, err = readHTTPSecret(input, "bearer")
	if err != nil {
		return auth, err
	}
	auth.authorization, auth.hasAuthorization, err = readHTTPSecret(input, "authorization")
	if err != nil {
		return auth, err
	}
	if auth.hasBearer && auth.hasAuthorization {
		return auth, xerr.BadRequest("http.request: 'bearer' and 'authorization' are mutually exclusive")
	}
	if auth.hasBearer {
		if setErr := setHTTPAuthorization(req, auth.bearer, "Bearer "); setErr != nil {
			return auth, xerr.Internal("http.request: invalid bearer secret", secret.SanitizeError(setErr, auth.bearer))
		}
	}
	if auth.hasAuthorization {
		if setErr := setHTTPAuthorization(req, auth.authorization, ""); setErr != nil {
			return auth, xerr.Internal("http.request: invalid authorization secret", secret.SanitizeError(setErr, auth.authorization))
		}
	}
	return auth, nil
}

func readHTTPSecret(input map[string]any, name string) (secret.Value, bool, error) {
	raw, present := input[name]
	if !present || raw == nil {
		return secret.Value{}, false, nil
	}
	value, ok := raw.(secret.Value)
	if !ok {
		return secret.Value{}, false, xerr.BadRequest("http.request: '" + name + "' parameter must be a secret")
	}
	if secret.IsEmpty(value) {
		return secret.Value{}, false, xerr.BadRequest("http.request: '" + name + "' secret must not be empty")
	}
	return value, true, nil
}

func setHTTPAuthorization(req *http.Request, value secret.Value, prefix string) error {
	return secret.WithValue(value, func(raw []byte) error {
		req.Header.Set("Authorization", prefix+string(raw))
		return nil
	})
}

func buildBody(raw any) (io.Reader, error) {
	if raw == nil {
		return http.NoBody, nil
	}
	switch v := raw.(type) {
	case string:
		return strings.NewReader(v), nil
	case []byte:
		return bytes.NewReader(v), nil
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		return bytes.NewReader(data), nil
	}
}

// decodeBody returns the parsed JSON body, or the raw string when the
// body is not JSON.
func decodeBody(raw []byte) any {
	var parsed any
	if json.Unmarshal(raw, &parsed) == nil {
		return parsed
	}
	return string(raw)
}

// errorFromStatus maps an HTTP status to the matching xerr kind so
// retry and circuit-breaker policies can react correctly.
func errorFromStatus(status int, method, requestURL string) error {
	msg := fmt.Sprintf("http.request: %s %s returned %d", method, safeHTTPErrorURL(requestURL), status)
	switch status {
	case http.StatusBadRequest:
		return xerr.BadRequest(msg)
	case http.StatusUnauthorized:
		return xerr.Unauthorized(msg)
	case http.StatusForbidden:
		return xerr.Forbidden(msg)
	case http.StatusNotFound:
		return xerr.NotFound(msg)
	case http.StatusMethodNotAllowed:
		return xerr.MethodNotAllowed(msg)
	case http.StatusConflict:
		return xerr.Conflict(msg)
	case http.StatusTooManyRequests:
		return xerr.TooManyRequests(msg)
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return xerr.Timeout(msg)
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return xerr.Unavailable(msg)
	default:
		if status >= 500 && status < 600 {
			return xerr.Unavailable(msg)
		}
		return xerr.BadRequest(msg)
	}
}
