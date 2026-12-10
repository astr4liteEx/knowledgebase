package server

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
)

func queryLimit(r *http.Request) (int, error) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return 100, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("limit must be a positive integer")
	}
	if n > 1000 {
		n = 1000
	}
	return n, nil
}

func queryOffset(r *http.Request) (int, error) {
	return api.DecodeCursor(r.URL.Query().Get("cursor"))
}

func querySince(r *http.Request) (int64, error) {
	raw := r.URL.Query().Get("since")
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("since must be a non-negative sequence number")
	}
	return n, nil
}

// queryTime reads an RFC 3339 time and gives it in the changelog's form: UTC,
// whole seconds, with Z.
func queryTime(raw string) (string, error) {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return "", err
	}
	return t.UTC().Format(time.RFC3339), nil
}

func queryIntDefault(r *http.Request, name string, fallback, max int) (int, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer", name)
	}
	if max > 0 && n > max {
		n = max
	}
	return n, nil
}

func (s *Server) inputError(w http.ResponseWriter, r *http.Request, err error) {
	writeError(w, r, http.StatusBadRequest, api.CodeInput, err.Error(), nil)
}
