// Package httpstatus maps HTTP response statuses to Kernel error kinds so
// retry and circuit-breaker policies react consistently across adapters.
package httpstatus

import (
	"net/http"

	"github.com/nexssp/kernel/xerr"
)

// Kind returns the stable xerr kind for an HTTP status. 5xx responses are
// transient; 4xx responses are permanent except for rate limiting and timeouts.
func Kind(status int) xerr.Kind {
	switch status {
	case http.StatusBadRequest:
		return xerr.KindBadRequest
	case http.StatusUnauthorized:
		return xerr.KindUnauthorized
	case http.StatusForbidden:
		return xerr.KindForbidden
	case http.StatusNotFound:
		return xerr.KindNotFound
	case http.StatusMethodNotAllowed:
		return xerr.KindMethodNotAllowed
	case http.StatusConflict:
		return xerr.KindConflict
	case http.StatusTooManyRequests:
		return xerr.KindTooManyRequests
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return xerr.KindTimeout
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return xerr.KindUnavailable
	default:
		if status >= 500 && status < 600 {
			return xerr.KindUnavailable
		}
		return xerr.KindBadRequest
	}
}

// Error builds the classified error for an HTTP response status.
func Error(status int, message string) error {
	return &xerr.AppError{Kind: Kind(status), Message: message}
}
