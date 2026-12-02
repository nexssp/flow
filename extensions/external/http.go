package external

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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

var httpClient = &http.Client{Timeout: 30 * time.Second}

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
		return HTTPResult{}, xerr.Internal("http.request: build request", err)
	}

	if headers, ok := in["headers"].(map[string]any); ok {
		for k, v := range headers {
			req.Header.Set(k, fmt.Sprint(v))
		}
	}
	var bearer secret.Value
	var hasBearer bool
	if rawBearer, present := in["bearer"]; present && rawBearer != nil {
		var ok bool
		bearer, ok = rawBearer.(secret.Value)
		if !ok {
			return HTTPResult{}, xerr.BadRequest("http.request: 'bearer' parameter must be a secret")
		}
		hasBearer = true
		if secretErr := secret.WithValue(bearer, func(value []byte) error {
			req.Header.Set("Authorization", "Bearer "+string(value))
			return nil
		}); secretErr != nil {
			return HTTPResult{}, xerr.Internal("http.request: invalid bearer secret", secret.SanitizeError(secretErr, bearer))
		}
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return HTTPResult{}, xerr.Unavailable(
			fmt.Sprintf("http.request: %s %s failed", method, reqURL),
			secret.SanitizeError(err, in),
		)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, httpResponseMaxBytes+1))
	if err != nil {
		return HTTPResult{}, xerr.Internal("http.request: read body", secret.SanitizeError(err, in))
	}
	if len(raw) > httpResponseMaxBytes {
		return HTTPResult{}, xerr.Validation(fmt.Sprintf("http.request: response body exceeds %d-byte limit", httpResponseMaxBytes))
	}

	result := HTTPResult{Status: resp.StatusCode, Body: decodeBody(raw)}
	if hasBearer {
		result.Body = secret.SanitizeWithSources(result.Body, bearer)
	}

	if resp.StatusCode >= 400 {
		return result, errorFromStatus(resp.StatusCode, method, reqURL)
	}
	return result, nil
}).
	Description("Send HTTP request and decode result").
	Tag("external", "http", "network").
	Build()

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
func errorFromStatus(status int, method, url string) error {
	msg := fmt.Sprintf("http.request: %s %s returned %d", method, url, status)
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
