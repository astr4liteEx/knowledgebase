// Package server implements the kb-server HTTP surface: health, read API,
// admin configuration, bearer and cookie auth, changes and checks. It does not
// contain the admin HTML pages (step 07).
package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/astr4liteEx/kb/internal/api"
	"github.com/astr4liteEx/kb/internal/change"
	"github.com/astr4liteEx/kb/internal/check"
	"github.com/astr4liteEx/kb/internal/domain"
	"github.com/astr4liteEx/kb/internal/store"
)

const (
	apiRatePerMinute   = 120
	loginRatePerMinute = 10
)

// Server owns the HTTP handler and the shared store.
type Server struct {
	cfg          Config
	store        *store.Store
	log          *slog.Logger
	handler      http.Handler
	apiLimiter   *limiter
	loginLimiter *limiter
	changes      *change.Service
}

// New builds a server. The configuration must already be validated.
func New(cfg Config, st *store.Store, logger *slog.Logger) (*Server, error) {
	if st == nil {
		return nil, fmt.Errorf("server: store is required")
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("server: %w", err)
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := &Server{
		cfg: cfg, store: st, log: logger,
		apiLimiter:   newLimiter(apiRatePerMinute, apiRatePerMinute, time.Now),
		loginLimiter: newLimiter(loginRatePerMinute, loginRatePerMinute, time.Now),
	}
	s.changes = change.NewService(st, check.NewRunner(st, nil))
	mux := http.NewServeMux()
	s.routes(mux)
	var h http.Handler = mux
	h = s.recoverer(h)
	h = s.securityHeaders(h)
	h = s.requestIDs(h)
	h = s.logRequests(h)
	s.handler = h
	return s, nil
}

// Handler returns the middleware-wrapped HTTP handler.
func (s *Server) Handler() http.Handler { return s.handler }

// WithChanges replaces the default change service, used by the command to
// start the check worker with the process context.
func (s *Server) WithChanges(service *change.Service) *Server {
	if service != nil {
		s.changes = service
	}
	return s
}

// Serve runs the HTTP server until ctx is cancelled, then shuts down
// gracefully.
func (s *Server) Serve(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	httpServer := &http.Server{
		Addr:              s.cfg.Listen,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- httpServer.ListenAndServe()
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			_ = httpServer.Close()
			return err
		}
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

type routeDef struct {
	method  string
	pattern string
	handler http.HandlerFunc
}

func (s *Server) routeDefs() []routeDef {
	return []routeDef{
		{"GET", "/healthz", s.handleHealth},
		{"GET", "/readyz", s.handleReady},

		{"GET", "/api/v1/info", s.handleInfo},
		{"GET", "/api/v1/me", s.anyToken(s.handleMe)},

		{"GET", "/api/v1/entries", s.scope(store.ScopeRead, s.handleEntries)},
		{"GET", "/api/v1/entries/{id}", s.scope(store.ScopeRead, s.handleEntry)},
		{"GET", "/api/v1/entries/{id}/history", s.scope(store.ScopeRead, s.handleHistory)},

		{"GET", "/api/v1/types", s.scope(store.ScopeRead, s.handleTypes)},
		{"GET", "/api/v1/types/{name}", s.scope(store.ScopeRead, s.handleType)},
		{"GET", "/api/v1/types/{name}/schema", s.scope(store.ScopeRead, s.handleTypeSchema)},
		{"POST", "/api/v1/types", s.scope(store.ScopeAdmin, s.handleCreateType)},
		{"PUT", "/api/v1/types/{name}", s.scope(store.ScopeAdmin, s.handleUpdateType)},
		{"DELETE", "/api/v1/types/{name}", s.scope(store.ScopeAdmin, s.handleDeleteType)},

		{"GET", "/api/v1/keys", s.scope(store.ScopeRead, s.handleKeys)},
		{"GET", "/api/v1/keys/{name}", s.scope(store.ScopeRead, s.handleKey)},
		{"POST", "/api/v1/keys", s.scope(store.ScopeAdmin, s.handleCreateKey)},
		{"PUT", "/api/v1/keys/{name}", s.scope(store.ScopeAdmin, s.handleUpdateKey)},
		{"DELETE", "/api/v1/keys/{name}", s.scope(store.ScopeAdmin, s.handleDeleteKey)},

		{"GET", "/api/v1/tags", s.scope(store.ScopeRead, s.handleTags)},
		{"GET", "/api/v1/log", s.scope(store.ScopeRead, s.handleLog)},
		{"GET", "/api/v1/sync", s.scope(store.ScopeRead, s.handleSync)},
		{"POST", "/api/v1/lookup", s.scope(store.ScopeRead, s.handleLookup)},

		{"GET", "/api/v1/tokens", s.scope(store.ScopeAdmin, s.handleTokens)},
		{"POST", "/api/v1/tokens", s.scope(store.ScopeAdmin, s.handleCreateToken)},
		{"DELETE", "/api/v1/tokens/{id}", s.scope(store.ScopeAdmin, s.handleRevokeToken)},

		{"GET", "/api/v1/settings", s.scope(store.ScopeAdmin, s.handleSettings)},
		{"PUT", "/api/v1/settings", s.scope(store.ScopeAdmin, s.handleUpdateSettings)},
		{"GET", "/api/v1/audit", s.scope(store.ScopeAdmin, s.handleAudit)},

		{"POST", "/api/v1/changes", s.scope(store.ScopePropose, s.handleCreateChange)},
		{"GET", "/api/v1/changes", s.scopeAny([]string{store.ScopePropose, store.ScopeReview, store.ScopeAdmin}, s.handleChanges)},
		{"GET", "/api/v1/changes/{id}", s.scopeAny([]string{store.ScopePropose, store.ScopeReview, store.ScopeAdmin}, s.handleChange)},
		{"POST", "/api/v1/changes/{id}/withdraw", s.scope(store.ScopePropose, s.handleWithdraw)},
		{"POST", "/api/v1/changes/{id}/recheck", s.scope(store.ScopeReview, s.handleRecheck)},
		{"POST", "/api/v1/changes/{id}/approve", s.scope(store.ScopeReview, s.handleApprove)},
		{"POST", "/api/v1/changes/{id}/reject", s.scope(store.ScopeReview, s.handleReject)},
		{"POST", "/api/v1/changes/{id}/force", s.scope(store.ScopeForce, s.handleForce)},

		{"GET", "/api/v1/checks", s.scopeAny([]string{store.ScopeReview, store.ScopeAdmin}, s.handleChecks)},
		{"GET", "/api/v1/checks/{name}", s.scopeAny([]string{store.ScopeReview, store.ScopeAdmin}, s.handleCheck)},
		{"POST", "/api/v1/checks", s.scope(store.ScopeAdmin, s.handleCreateCheck)},
		{"PUT", "/api/v1/checks/{name}", s.scope(store.ScopeAdmin, s.handleUpdateCheck)},
		{"DELETE", "/api/v1/checks/{name}", s.scope(store.ScopeAdmin, s.handleDeleteCheck)},
		{"POST", "/api/v1/checks/{name}/test", s.scope(store.ScopeAdmin, s.handleTestCheck)},
		{"GET", "/api/v1/check-sets", s.scopeAny([]string{store.ScopeReview, store.ScopeAdmin}, s.handleCheckSets)},
		{"GET", "/api/v1/check-sets/{name}", s.scopeAny([]string{store.ScopeReview, store.ScopeAdmin}, s.handleCheckSet)},
		{"POST", "/api/v1/check-sets", s.scope(store.ScopeAdmin, s.handleCreateCheckSet)},
		{"PUT", "/api/v1/check-sets/{name}", s.scope(store.ScopeAdmin, s.handleUpdateCheckSet)},
		{"DELETE", "/api/v1/check-sets/{name}", s.scope(store.ScopeAdmin, s.handleDeleteCheckSet)},

		{"POST", "/admin/login", s.handleLogin},
		{"POST", "/admin/logout", s.withSession(s.requireCSRF(s.handleLogout))},
	}
}

func (s *Server) routes(mux *http.ServeMux) {
	for _, route := range s.routeDefs() {
		mux.HandleFunc(route.method+" "+route.pattern, route.handler)
	}
}

// scope authenticates a bearer token, checks a scope and applies the API rate
// limit. Bearer requests are exempt from CSRF by construction.
func (s *Server) scope(scope string, next http.HandlerFunc) http.HandlerFunc {
	return s.scopeAny([]string{scope}, next)
}

func (s *Server) scopeAny(scopes []string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := s.authenticateBearer(w, r)
		if !ok {
			return
		}
		allowed := false
		for _, scope := range scopes {
			if token.HasScope(scope) {
				allowed = true
				break
			}
		}
		if !allowed {
			writeError(w, r, http.StatusForbidden, api.CodePermission, "token lacks the required scope", nil)
			return
		}
		if !s.apiLimiter.Allow(token.ID) {
			w.Header().Set("Retry-After", fmt.Sprint(int(s.apiLimiter.RetryAfter(token.ID).Seconds()+0.5)))
			writeError(w, r, http.StatusTooManyRequests, api.CodeRate, "rate limit exceeded", nil)
			return
		}
		if info := requestInfoFrom(r.Context()); info != nil {
			info.tokenID = token.ID
		}
		next(w, r.WithContext(context.WithValue(r.Context(), tokenKey{}, token)))
	}
}

// anyToken authenticates a token without requiring a particular scope.
func (s *Server) anyToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := s.authenticateBearer(w, r)
		if !ok {
			return
		}
		if !s.apiLimiter.Allow(token.ID) {
			w.Header().Set("Retry-After", fmt.Sprint(int(s.apiLimiter.RetryAfter(token.ID).Seconds()+0.5)))
			writeError(w, r, http.StatusTooManyRequests, api.CodeRate, "rate limit exceeded", nil)
			return
		}
		if info := requestInfoFrom(r.Context()); info != nil {
			info.tokenID = token.ID
		}
		next(w, r.WithContext(context.WithValue(r.Context(), tokenKey{}, token)))
	}
}

func (s *Server) authenticateBearer(w http.ResponseWriter, r *http.Request) (*store.Token, bool) {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		writeError(w, r, http.StatusUnauthorized, api.CodeAuth, "missing bearer token", nil)
		return nil, false
	}
	plain := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	token, err := s.store.AuthenticateToken(r.Context(), plain)
	if err != nil {
		writeError(w, r, http.StatusUnauthorized, api.CodeAuth, "invalid token", nil)
		return nil, false
	}
	return token, true
}

type tokenKey struct{}

func tokenFrom(ctx context.Context) *store.Token {
	token, _ := ctx.Value(tokenKey{}).(*store.Token)
	return token
}

// --- middleware ---------------------------------------------------------

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *statusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += n
	return n, err
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) requestIDs(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := newRequestID()
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id)))
	})
}

type requestIDKey struct{}

type requestInfo struct {
	tokenID string
}

type requestInfoKey struct{}

func requestInfoFrom(ctx context.Context) *requestInfo {
	info, _ := ctx.Value(requestInfoKey{}).(*requestInfo)
	return info
}

func requestID(r *http.Request) string {
	id, _ := r.Context().Value(requestIDKey{}).(string)
	return id
}

func newRequestID() string {
	ulid, err := domain.NewULIDAt(time.Now().UTC(), rand.Reader)
	if err != nil {
		return fmt.Sprintf("req_%d", time.Now().UnixNano())
	}
	return "req_" + ulid
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		info := &requestInfo{}
		r = r.WithContext(context.WithValue(r.Context(), requestInfoKey{}, info))
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		actor := info.tokenID
		s.log.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"duration_ms", time.Since(start).Milliseconds(),
			"request_id", requestID(r),
			"actor", actor,
			"bytes", sw.bytes,
		)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if value := recover(); value != nil {
				s.log.Error("panic", "request_id", requestID(r), "method", r.Method, "path", r.URL.Path)
				writeError(w, r, http.StatusInternalServerError, api.CodeServer, "internal server error", nil)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
