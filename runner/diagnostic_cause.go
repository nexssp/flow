package runner

import (
	"errors"
	"regexp"
	"strings"

	"github.com/nexssp/kernel/xerr"
)

const maxDiagnosticCauseRunes = 500

var (
	urlUserInfo = regexp.MustCompile(`(https?://)[^/\s"]*@`)
	urlQuery    = regexp.MustCompile(`(https?://[^\s"?]+)\?[^\s"]*`)
)

type diagnosticCauseSuppressor interface {
	FlowDiagnosticSuppressCause() bool
}

// diagnosticCause returns the part of the cause chain that message does not
// already contain. URL credentials and query strings are removed because
// providers may carry API keys there.
func diagnosticCause(err error, message string) string {
	var appErr *xerr.AppError
	if !errors.As(err, &appErr) || appErr == nil {
		return ""
	}
	var suppressor diagnosticCauseSuppressor
	if errors.As(appErr.Cause, &suppressor) && suppressor != nil && suppressor.FlowDiagnosticSuppressCause() {
		return ""
	}
	var parts []string
	for cause := appErr.Cause; cause != nil; {
		var wrapped *xerr.AppError
		var text string
		var next error
		if errors.As(cause, &wrapped) && wrapped != nil {
			text, next = wrapped.Message, wrapped.Cause
		} else {
			text = cause.Error()
		}
		if text != "" && !strings.Contains(message, text) {
			parts = append(parts, text)
			message += "\n" + text
		}
		cause = next
	}
	detail := urlQuery.ReplaceAllString(urlUserInfo.ReplaceAllString(strings.Join(parts, ": "), "$1"), "$1?…")
	if runes := []rune(detail); len(runes) > maxDiagnosticCauseRunes {
		return string(runes[:maxDiagnosticCauseRunes]) + "…"
	}
	return detail
}
