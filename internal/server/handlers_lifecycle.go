package server

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/astr4liteEx/kb/internal/api"
	"github.com/astr4liteEx/kb/internal/domain"
	"github.com/astr4liteEx/kb/internal/lifecycle"
)

// handleLifecycle answers one lifecycle query from the cache or the source.
// Like a page that is not there, the endpoint is a 404 while the operator has
// lookups off.
func (s *Server) handleLifecycle(w http.ResponseWriter, r *http.Request) {
	if s.lifecycle == nil {
		writeError(w, r, http.StatusNotFound, api.CodeExists, "lifecycle lookups are not enabled on this server", nil)
		return
	}
	params := r.URL.Query()
	query, err := lifecycle.ParseQuery(params.Get("q"), params.Get("vendor"))
	if err != nil {
		s.inputError(w, r, err)
		return
	}
	answer, err := s.lifecycle.Lookup(r.Context(), query)
	var input *lifecycle.InputError
	var unavailable *lifecycle.UnavailableError
	switch {
	case err == nil:
	case errors.As(err, &input):
		s.inputError(w, r, err)
		return
	case errors.As(err, &unavailable):
		status, code := http.StatusServiceUnavailable, api.CodeUnavailable
		if unavailable.Limited {
			status, code = http.StatusTooManyRequests, api.CodeRate
		}
		// Rounded up, so that a client that waits this long is not early.
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(unavailable.RetryAfter.Seconds())))))
		writeError(w, r, status, code, unavailable.Message, nil)
		return
	case errors.Is(err, context.Canceled):
		return // The client has gone; nobody reads an answer.
	default:
		s.writeStoreError(w, r, err)
		return
	}
	records := answer.Records
	if records == nil {
		records = []domain.Lifecycle{}
	}
	writeJSON(w, http.StatusOK, api.LifecycleResponse{
		Records: records, Total: answer.Total,
		FetchedAt: answer.FetchedAt.UTC().Format(time.RFC3339), Stale: answer.Stale,
	})
}
