// Package server implements the knowledgebase-server HTTP surface: health, the JSON API
// (read, changes, checks, admin configuration), bearer and session auth, and
// the server-rendered admin UI whose templates and assets live in web/.
package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/assist"
	"github.com/astr4liteEx/knowledgebase/internal/backup"
	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/lifecycle"
	"github.com/astr4liteEx/knowledgebase/internal/live"
	"github.com/astr4liteEx/knowledgebase/internal/render"
	"github.com/astr4liteEx/knowledgebase/internal/settings"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

const (
	apiRatePerMinute   = 120
	loginRatePerMinute = 10
)

// Server owns the HTTP handler and the shared store.
type Server struct {
	cfg           Config
	store         *store.Store
	log           *slog.Logger
	handler       http.Handler
	apiLimiter    *limiter
	loginLimiter  *limiter
	changes       *change.Service
	renderer      *render.Engine
	now           func() time.Time
	uiTemplates   *template.Template
	settings      *settings.Resolver
	backups       *backup.Manager
	imports       *importStage
	banners       bannerCache
	github        *githubOAuth
	live          *live.Hub
	liveTiming    liveTiming
	assistant     *assist.OpenAI
	assistLimiter *limiter
	assistGate    chan struct{}
	// lifecycle is nil unless the operator enabled lifecycle lookups.
	lifecycle         *lifecycle.Service
	softwareLifecycle *lifecycle.SoftwareService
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
		cfg: cfg, store: st, log: logger, now: time.Now,
		apiLimiter:    newLimiter(apiRatePerMinute, apiRatePerMinute, time.Now),
		loginLimiter:  newLimiter(loginRatePerMinute, loginRatePerMinute, time.Now),
		assistLimiter: newLimiter(4, 2, time.Now),
		assistGate:    make(chan struct{}, 2),
	}
	if cfg.AI.Enabled {
		s.assistant = &assist.OpenAI{Model: cfg.AI.Model, APIKey: cfg.AI.APIKey}
	}
	if cfg.Lifecycle.Enabled {
		s.lifecycle = lifecycle.New(st, lifecycle.Options{
			UserAgent: cfg.Lifecycle.UserAgent, APIKey: cfg.Lifecycle.APIKey, BaseURL: cfg.Lifecycle.BaseURL, Logger: logger,
		})
	}
	if cfg.Lifecycle.SoftwareEnabled {
		s.softwareLifecycle = lifecycle.NewSoftware(st, lifecycle.Options{
			UserAgent: cfg.Lifecycle.UserAgent, BaseURL: cfg.Lifecycle.SoftwareBaseURL, Logger: logger,
		})
	}
	s.renderer = render.New()
	s.settings = settings.New(st, cfg.SettingsBase(), cfg.ProcessItems())
	s.changes = change.NewService(st, s.newRunner())
	s.backups = backup.NewManager(st, s.backupConfig, cfg.Backup.After, logger)
	s.imports = newImportStage()
	s.github = newGitHubOAuth()
	s.live = live.NewHub(live.Limits{Streams: liveMaxStreams, PerPrincipal: liveMaxPerPrincipal})
	s.liveTiming = defaultLiveTiming
	st.OnCommit(s.committed)
	s.backups.OnChange = func() { s.live.Publish(live.Invalidation{Kind: live.Backup}) }
	ui, err := s.parseUITemplates()
	if err != nil {
		return nil, fmt.Errorf("server: parse admin templates: %w", err)
	}
	s.uiTemplates = ui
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

// WithClock sets the clock used for relative times in the admin UI, for
// backup ages and names, and for lifecycle records.
func (s *Server) WithClock(now func() time.Time) *Server {
	if now != nil {
		s.now = now
		s.backups.Now = now
		if s.lifecycle != nil {
			s.lifecycle.Now = now
		}
		if s.softwareLifecycle != nil {
			s.softwareLifecycle.Now = now
		}
	}
	return s
}

// WithChanges replaces the default change service, used by the command to
// start the check worker with the process context. A runner without its own
// settings provider reads the checks.* settings.
func (s *Server) WithChanges(service *change.Service) *Server {
	if service != nil {
		if runner := service.Runner(); runner != nil && runner.Defaults == nil {
			runner.Defaults = s.CheckSettings
		}
		s.changes = service
	}
	return s
}

// Backups returns the backup manager, so the command can start the
// scheduler with the process context.
func (s *Server) Backups() *backup.Manager { return s.backups }

// Settings returns the settings resolver.
func (s *Server) Settings() *settings.Resolver { return s.settings }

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
	// Shutdown waits for open requests; ending the live streams first lets it
	// finish instead of waiting out its deadline.
	httpServer.RegisterOnShutdown(s.Close)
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
		{"GET", "/api/v1/entries/{id}/history/{rev}", s.scope(store.ScopeRead, s.handleRevision)},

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
		{"GET", "/api/v1/live", s.scopeAny([]string{store.ScopeRead, store.ScopePropose, store.ScopeReview, store.ScopeAdmin}, s.handleLive)},
		{"POST", "/api/v1/lookup", s.scope(store.ScopeRead, s.handleLookup)},
		{"GET", "/api/v1/lifecycle", s.scope(store.ScopeRead, s.handleLifecycle)},
		{"GET", "/api/v1/lifecycle/software", s.scope(store.ScopeRead, s.handleSoftwareLifecycle)},

		{"GET", "/api/v1/tokens", s.scope(store.ScopeAdmin, s.handleTokens)},
		{"POST", "/api/v1/tokens", s.scope(store.ScopeAdmin, s.handleCreateToken)},
		{"DELETE", "/api/v1/tokens/{id}", s.scope(store.ScopeAdmin, s.handleRevokeToken)},

		{"GET", "/api/v1/settings", s.scope(store.ScopeAdmin, s.handleSettings)},
		{"PUT", "/api/v1/settings", s.scope(store.ScopeAdmin, s.handleUpdateSettings)},
		{"GET", "/api/v1/audit", s.scope(store.ScopeAdmin, s.handleAudit)},

		{"GET", "/api/v1/backups", s.scope(store.ScopeAdmin, s.handleBackups)},
		{"POST", "/api/v1/backups", s.scope(store.ScopeAdmin, s.handleCreateBackup)},
		{"GET", "/api/v1/backups/{name}", s.scope(store.ScopeAdmin, s.handleDownloadBackup)},
		{"GET", "/api/v1/export", s.scope(store.ScopeAdmin, s.handleExport)},
		{"POST", "/api/v1/import", s.scope(store.ScopeAdmin, s.handleImport)},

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

		{"GET", "/admin/login", s.handleLoginPage},
		{"POST", "/admin/login", s.handleLogin},
		{"GET", "/admin/auth/github/start", s.handleGitHubStart},
		{"GET", "/admin/auth/github/callback", s.handleGitHubCallback},
		{"GET", "/admin/account/pending", s.withSession(s.handleAccountPending)},
		{"GET", "/admin/account", s.ui(scopeUIView, s.handleUIAccount)},
		{"POST", "/admin/account/tokens", s.uiAction(scopeUIView, s.handleUIAccountTokenCreate)},
		{"POST", "/admin/account/tokens/{id}/revoke", s.uiAction(scopeUIView, s.handleUIAccountTokenRevoke)},
		{"POST", "/admin/account/sessions/{id}/revoke", s.uiAction(scopeUIView, s.handleUIAccountSessionRevoke)},
		{"POST", "/admin/logout", s.withSession(s.requireCSRF(s.handleLogout))},
		{"GET", "/admin/static/", s.handleUIStatic},
		{"GET", "/admin/live", s.handleUILive},

		{"GET", "/admin", s.ui(scopeUIView, s.handleUIDashboard)},
		{"GET", "/admin/", s.ui(scopeUIView, s.handleUIRoot)},

		{"GET", "/admin/entries", s.ui(scopeUIView, s.handleUIEntries)},
		{"GET", "/admin/entries/new", s.ui(scopeUIPropose, s.handleUIEntryNew)},
		{"POST", "/admin/entries/preview", s.uiAction(scopeUIPropose, s.handleUIEntryPreview)},
		{"POST", "/admin/entries/save", s.uiAction(scopeUIPropose, s.handleUIEntrySave)},
		{"POST", "/admin/entries/assist/scan", s.uiAction(scopeUIPropose, s.handleUIAssistScan)},
		{"POST", "/admin/entries/assist/generate", s.uiAction(scopeUIPropose, s.handleUIAssistGenerate)},
		{"POST", "/admin/entries/assist/renew", s.uiAction(scopeUIPropose, s.handleUIAssistRenew)},
		{"GET", "/admin/entries/{id}", s.ui(scopeUIView, s.handleUIEntry)},
		{"GET", "/admin/entries/{id}/rev", s.ui(scopeUIView, s.handleUIEntryRev)},
		{"GET", "/admin/entries/{id}/edit", s.ui(scopeUIPropose, s.handleUIEntryEdit)},
		{"GET", "/admin/entries/{id}/remove", s.ui(scopeUIPropose, s.handleUIEntryRemove)},
		{"POST", "/admin/entries/{id}/remove", s.uiAction(scopeUIPropose, s.handleUIEntryRemoveSubmit)},

		{"GET", "/admin/review", s.ui(scopeUIReview, s.handleUIReview)},
		{"GET", "/admin/changes/{id}", s.ui(scopeUIView, s.handleUIChange)},
		{"GET", "/admin/changes/{id}/checks", s.ui(scopeUIView, s.handleUIChangeChecks)},
		{"POST", "/admin/changes/{id}/approve", s.uiAction(store.ScopeReview, s.handleUIApprove)},
		{"POST", "/admin/changes/{id}/reject", s.uiAction(store.ScopeReview, s.handleUIReject)},
		{"POST", "/admin/changes/{id}/recheck", s.uiAction(store.ScopeReview, s.handleUIRecheck)},
		{"POST", "/admin/changes/{id}/force", s.uiAction(store.ScopeForce, s.handleUIForce)},
		{"POST", "/admin/changes/{id}/withdraw", s.uiAction(scopeUIPropose, s.handleUIWithdraw)},

		{"GET", "/admin/types", s.ui(store.ScopeAdmin, s.handleUITypes)},
		{"GET", "/admin/types/new", s.ui(store.ScopeAdmin, s.handleUITypeNew)},
		{"POST", "/admin/types", s.uiAction(store.ScopeAdmin, s.handleUITypeSave)},
		{"GET", "/admin/types/{name}", s.ui(store.ScopeAdmin, s.handleUITypeEdit)},
		{"POST", "/admin/types/{name}", s.uiAction(store.ScopeAdmin, s.handleUITypeSave)},
		{"GET", "/admin/types/{name}/export", s.ui(store.ScopeAdmin, s.handleUITypeExport)},
		{"GET", "/admin/types/{name}/delete", s.ui(store.ScopeAdmin, s.handleUITypeDelete)},
		{"POST", "/admin/types/{name}/delete", s.uiAction(store.ScopeAdmin, s.handleUITypeDeleteSubmit)},

		{"GET", "/admin/keys", s.ui(store.ScopeAdmin, s.handleUIKeys)},
		{"GET", "/admin/keys/new", s.ui(store.ScopeAdmin, s.handleUIKeyNew)},
		{"POST", "/admin/keys", s.uiAction(store.ScopeAdmin, s.handleUIKeySave)},
		{"GET", "/admin/keys/{name}", s.ui(store.ScopeAdmin, s.handleUIKeyEdit)},
		{"POST", "/admin/keys/{name}", s.uiAction(store.ScopeAdmin, s.handleUIKeySave)},
		{"GET", "/admin/keys/{name}/delete", s.ui(store.ScopeAdmin, s.handleUIKeyDelete)},
		{"POST", "/admin/keys/{name}/delete", s.uiAction(store.ScopeAdmin, s.handleUIKeyDeleteSubmit)},

		{"GET", "/admin/checks", s.ui(scopeUIReview, s.handleUIChecks)},
		{"GET", "/admin/checks/new", s.ui(store.ScopeAdmin, s.handleUICheckNew)},
		{"POST", "/admin/checks", s.uiAction(store.ScopeAdmin, s.handleUICheckSave)},
		{"GET", "/admin/checks/{name}", s.ui(scopeUIReview, s.handleUICheckEdit)},
		{"POST", "/admin/checks/{name}", s.uiAction(store.ScopeAdmin, s.handleUICheckSave)},
		{"POST", "/admin/checks/{name}/test", s.uiAction(store.ScopeAdmin, s.handleUICheckTest)},
		{"GET", "/admin/checks/{name}/delete", s.ui(store.ScopeAdmin, s.handleUICheckDelete)},
		{"POST", "/admin/checks/{name}/delete", s.uiAction(store.ScopeAdmin, s.handleUICheckDeleteSubmit)},

		{"GET", "/admin/check-sets/new", s.ui(store.ScopeAdmin, s.handleUICheckSetNew)},
		{"POST", "/admin/check-sets", s.uiAction(store.ScopeAdmin, s.handleUICheckSetSave)},
		{"GET", "/admin/check-sets/{name}", s.ui(store.ScopeAdmin, s.handleUICheckSetEdit)},
		{"POST", "/admin/check-sets/{name}", s.uiAction(store.ScopeAdmin, s.handleUICheckSetSave)},
		{"GET", "/admin/check-sets/{name}/delete", s.ui(store.ScopeAdmin, s.handleUICheckSetDelete)},
		{"POST", "/admin/check-sets/{name}/delete", s.uiAction(store.ScopeAdmin, s.handleUICheckSetDeleteSubmit)},

		{"GET", "/admin/changelog", s.ui(scopeUIView, s.handleUIChangelog)},
		{"GET", "/admin/audit", s.ui(store.ScopeAdmin, s.handleUIAudit)},
		{"GET", "/admin/accounts", s.ui(store.ScopeAdmin, s.handleUIAccounts)},
		{"POST", "/admin/accounts/{id}/access", s.uiAction(store.ScopeAdmin, s.handleUIAccountAccess)},
		{"GET", "/admin/tokens", s.ui(store.ScopeAdmin, s.handleUITokens)},
		{"POST", "/admin/tokens", s.uiAction(store.ScopeAdmin, s.handleUITokenCreate)},
		{"GET", "/admin/tokens/{id}/revoke", s.ui(store.ScopeAdmin, s.handleUITokenRevoke)},
		{"POST", "/admin/tokens/{id}/revoke", s.uiAction(store.ScopeAdmin, s.handleUITokenRevokeSubmit)},
		{"GET", "/admin/settings", s.ui(store.ScopeAdmin, s.handleUISettings)},
		{"POST", "/admin/settings", s.uiAction(store.ScopeAdmin, s.handleUISettingsSave)},
		{"POST", "/admin/settings/checks", s.uiAction(store.ScopeAdmin, s.handleUISettingsChecks)},
		{"GET", "/admin/backups/status", s.ui(store.ScopeAdmin, s.handleUIBackupStatus)},
		{"POST", "/admin/backups", s.uiAction(store.ScopeAdmin, s.handleUIBackupNow)},
		{"GET", "/admin/backups/{name}", s.ui(store.ScopeAdmin, s.handleUIBackupDownload)},
		{"GET", "/admin/export", s.ui(store.ScopeAdmin, s.handleUIExport)},
		{"GET", "/admin/export/download", s.ui(store.ScopeAdmin, s.handleUIExportDownload)},
		{"GET", "/admin/import", s.ui(store.ScopeAdmin, s.handleUIImport)},
		{"POST", "/admin/import", s.uiAction(store.ScopeAdmin, s.handleUIImportCheck)},
		{"POST", "/admin/import/confirm", s.uiAction(store.ScopeAdmin, s.handleUIImportConfirm)},
	}
}

func (s *Server) routes(mux *http.ServeMux) {
	for _, route := range s.routeDefs() {
		pattern, handler := route.pattern, route.handler
		mux.HandleFunc(route.method+" "+pattern, func(w http.ResponseWriter, r *http.Request) {
			if info := requestInfoFrom(r.Context()); info != nil {
				info.route = pattern
			}
			handler(w, r)
		})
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
		if info := requestInfoFrom(r.Context()); info != nil {
			info.requestID = id
		}
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id)))
	})
}

type requestIDKey struct{}

type requestInfo struct {
	tokenID   string
	route     string
	requestID string
}

type requestInfoKey struct{}

func requestInfoFrom(ctx context.Context) *requestInfo {
	info, _ := ctx.Value(requestInfoKey{}).(*requestInfo)
	return info
}

// logRoute never includes path parameters, unmatched paths or query strings.
// These can contain entry content or credentials supplied by a client.
func logRoute(r *http.Request) string {
	if info := requestInfoFrom(r.Context()); info != nil && info.route != "" {
		return info.route
	}
	return "(unmatched)"
}

func logMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method
	default:
		return "OTHER"
	}
}

func requestID(r *http.Request) string {
	id, _ := r.Context().Value(requestIDKey{}).(string)
	if id == "" {
		if info := requestInfoFrom(r.Context()); info != nil {
			return info.requestID
		}
	}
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
			"method", logMethod(r.Method),
			"path", logRoute(r),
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
				s.log.Error("panic", "request_id", requestID(r), "method", logMethod(r.Method), "path", logRoute(r))
				if strings.HasPrefix(r.URL.Path, "/admin") && s.uiTemplates != nil {
					s.renderUI(w, r, http.StatusInternalServerError, "error_public", &uiPage{
						Title: "Server error", Status: http.StatusInternalServerError,
						ErrorTitle:   "Something went wrong",
						ErrorMessage: "The server could not finish this request. The error is in the server log with request ID " + requestID(r) + ".",
					})
					return
				}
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
