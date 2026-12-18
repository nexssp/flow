package external

import (
	"errors"
	"net/url"

	"github.com/nexssp/flow/compiler/secret"
)

func safeHTTPErrorURL(requestURL string) string {
	parsed, err := url.Parse(requestURL)
	if err != nil || parsed.Host == "" {
		return "[redacted URL]"
	}
	parsed.User = nil
	parsed.Path = ""
	parsed.RawPath = ""
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String()
}

func sanitizeHTTPError(err error, input map[string]any, requestURLs ...string) error {
	if err == nil {
		return nil
	}

	errorURLs, safeErr := sanitizeErrorURLs(err)
	sources := make([]any, 0, 1+len(requestURLs)+len(errorURLs))
	sources = append(sources, input)
	for _, requestURL := range requestURLs {
		if requestURL != "" {
			sources = append(sources, secret.New(requestURL))
		}
	}
	for _, errorURL := range errorURLs {
		if errorURL != "" {
			sources = append(sources, secret.New(errorURL))
		}
	}
	return secret.SanitizeError(safeErr, sources...)
}

func sanitizeErrorURLs(err error) ([]string, error) {
	if err == nil {
		return nil, nil
	}
	var urlErr *url.Error
	if !errors.As(err, &urlErr) || urlErr == nil {
		return nil, err
	}

	safeErr := *urlErr
	safeErr.URL = safeHTTPErrorURL(urlErr.URL)
	nestedURLs, nestedErr := sanitizeErrorURLs(urlErr.Err)
	safeErr.Err = nestedErr
	return append([]string{urlErr.URL}, nestedURLs...), &safeErr
}
