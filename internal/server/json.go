package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(value)
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string, problems []domain.Problem) {
	body := api.ErrorResponse{Error: api.ErrorBody{
		Code: code, Message: message, RequestID: requestID(r), Problems: problems,
	}}
	writeJSON(w, status, body)
}

func problemStatus(problems domain.Problems) (int, string) {
	for _, problem := range problems {
		if problem.Level != domain.LevelError {
			continue
		}
		switch problem.Rule {
		case domain.RuleRev:
			return http.StatusConflict, api.CodeRev
		case domain.RuleSlug:
			return http.StatusConflict, api.CodeSlug
		case domain.RuleLimit:
			return http.StatusRequestEntityTooLarge, api.CodeLimit
		case domain.RuleInput:
			return http.StatusBadRequest, api.CodeInput
		case domain.RuleKey:
			return http.StatusUnprocessableEntity, api.CodeKey
		case domain.RuleLink:
			return http.StatusUnprocessableEntity, api.CodeLink
		case domain.RuleSchema:
			return http.StatusUnprocessableEntity, api.CodeSchema
		case domain.RuleExists:
			return http.StatusNotFound, api.CodeExists
		}
	}
	return http.StatusUnprocessableEntity, api.CodeSchema
}

func (s *Server) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	var validation *store.ValidationError
	switch {
	case errors.As(err, &validation):
		status, code := problemStatus(validation.Problems)
		writeError(w, r, status, code, validation.Error(), validation.Problems)
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, api.CodeExists, "not found", nil)
	case errors.Is(err, store.ErrStale):
		writeError(w, r, http.StatusConflict, api.CodeRev, err.Error(), nil)
	case errors.Is(err, store.ErrExists):
		writeError(w, r, http.StatusConflict, api.CodeExists, err.Error(), nil)
	case errors.Is(err, store.ErrInUse):
		writeError(w, r, http.StatusConflict, api.CodeLink, err.Error(), nil)
	case errors.Is(err, store.ErrInvalid):
		writeError(w, r, http.StatusBadRequest, api.CodeInput, err.Error(), nil)
	case errors.Is(err, store.ErrAuth):
		writeError(w, r, http.StatusUnauthorized, api.CodeAuth, "authentication failed", nil)
	case errors.Is(err, store.ErrPermission):
		writeError(w, r, http.StatusForbidden, api.CodePermission, err.Error(), nil)
	default:
		// An error can contain untrusted data, including credentials. Keep its
		// type for diagnosis without logging its message.
		s.log.Error("request failed", "request_id", requestID(r), "method", logMethod(r.Method),
			"path", logRoute(r), "error_type", fmt.Sprintf("%T", err))
		writeError(w, r, http.StatusInternalServerError, api.CodeServer, "internal server error", nil)
	}
}

func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	limit := s.cfg.RequestBodyLimit()
	if limit <= 0 {
		limit = 32 * 1024 * 1024
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(target); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, r, http.StatusRequestEntityTooLarge, api.CodeLimit, "request body is too large", nil)
			return false
		}
		if errors.Is(err, io.EOF) {
			writeError(w, r, http.StatusBadRequest, api.CodeInput, "request body is empty", nil)
			return false
		}
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "invalid JSON body", nil)
		return false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "request body has trailing data", nil)
		return false
	}
	return true
}

func (s *Server) readForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.RequestBodyLimit())
	parse := r.ParseForm
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		// The import upload is the one multipart form. ParseForm skips
		// multipart bodies, so parse it here, in memory: the body cap
		// already bounds it, and nothing spills to temporary files.
		parse = func() error { return r.ParseMultipartForm(s.cfg.RequestBodyLimit()) }
	}
	if err := parse(); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, r, http.StatusRequestEntityTooLarge, api.CodeLimit, "form body is too large", nil)
			return false
		}
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "invalid form body", nil)
		return false
	}
	return true
}
