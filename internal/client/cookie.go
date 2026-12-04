package client

import (
	"errors"
	"net/http"
	"strings"
)

// MaxCookieHeader is the maximum size accepted for a proxy Cookie header.
const MaxCookieHeader = 16 << 10

// ValidateCookieHeader accepts cookie pairs as a Cookie request header value.
// An optional "Cookie:" prefix is convenient when copying a browser header.
// Its errors never include the supplied credential.
func ValidateCookieHeader(raw string) (string, error) {
	if len(raw) > MaxCookieHeader {
		return "", errors.New("cookie header is too long (maximum 16 KiB)")
	}
	header := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(header), "cookie:") {
		header = strings.TrimSpace(header[len("cookie:"):])
	}
	if header == "" {
		if raw == "" {
			return "", nil
		}
		return "", errors.New("cookie header is empty")
	}
	if strings.ContainsAny(header, "\r\n") {
		return "", errors.New("cookie header must be a single line")
	}
	if _, err := http.ParseCookie(header); err != nil {
		return "", errors.New("cookie header must contain name=value pairs separated by semicolons")
	}
	return header, nil
}
