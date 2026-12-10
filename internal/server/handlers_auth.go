package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

const (
	sessionCookie = "kb_session"
	csrfCookie    = "kb_csrf"
)

type sessionKey struct{}

func sessionFrom(ctx context.Context) *store.Session {
	session, _ := ctx.Value(sessionKey{}).(*store.Session)
	return session
}

// resolveUISession supports both the legacy token session and a GitHub
// account session. Pending accounts receive no scopes.
func (s *Server) resolveUISession(ctx context.Context, raw string) (*store.Session, *store.Token, error) {
	session, token, err := s.store.SessionByToken(ctx, raw)
	if err == nil {
		return session, token, nil
	}
	if !errors.Is(err, store.ErrAuth) {
		return nil, nil, err
	}
	accountSession, account, err := s.store.AccountSessionByToken(ctx, raw)
	if err != nil {
		return nil, nil, err
	}
	session = &store.Session{
		ID: accountSession.ID, AccountID: account.ID, Kind: accountSession.Kind,
		CreatedAt: accountSession.CreatedAt, LastSeenAt: accountSession.LastSeenAt,
		ExpiresAt: accountSession.ExpiresAt,
	}
	token = &store.Token{
		ID: account.ID, AccountID: account.ID, Name: account.Name,
		PrincipalName: account.Name, Role: account.Role, Scopes: account.Scopes(),
	}
	return session, token, nil
}

// withSession resolves the admin UI session cookie and attaches the session
// and its token to the request. It does not check CSRF; wrap unsafe handlers
// with requireCSRF.
func (s *Server) withSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil || cookie.Value == "" {
			if wantsHTML(r) {
				s.redirectToLogin(w, r)
				return
			}
			writeError(w, r, http.StatusUnauthorized, api.CodeAuth, "missing session", nil)
			return
		}
		session, token, err := s.resolveUISession(r.Context(), cookie.Value)
		if err != nil {
			if wantsHTML(r) {
				s.redirectToLogin(w, r)
				return
			}
			writeError(w, r, http.StatusUnauthorized, api.CodeAuth, "invalid or expired session", nil)
			return
		}
		if info := requestInfoFrom(r.Context()); info != nil {
			info.tokenID = token.ID
		}
		ctx := context.WithValue(r.Context(), sessionKey{}, session)
		ctx = context.WithValue(ctx, tokenKey{}, token)
		next(w, r.WithContext(ctx))
	}
}

// requireCSRF enforces the CSRF token on unsafe cookie-authenticated requests.
func (s *Server) requireCSRF(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next(w, r)
			return
		}
		session := sessionFrom(r.Context())
		if session == nil {
			s.csrfError(w, r, "session is required")
			return
		}
		cookie, err := r.Cookie(csrfCookie)
		if err != nil || cookie.Value == "" {
			s.csrfError(w, r, "csrf token is missing")
			return
		}
		if !s.readForm(w, r) {
			return
		}
		submitted := r.Header.Get("X-CSRF-Token")
		if submitted == "" {
			submitted = r.FormValue("_csrf")
		}
		if submitted == "" || submitted != cookie.Value {
			s.csrfError(w, r, "csrf token is missing or invalid")
			return
		}
		var checkErr error
		if session.AccountID != "" && session.TokenID == "" {
			checkErr = s.store.CheckAccountCSRF(r.Context(), session.ID, submitted)
		} else {
			checkErr = s.store.CheckCSRF(r.Context(), session.ID, submitted)
		}
		if checkErr != nil {
			s.csrfError(w, r, "csrf token is missing or invalid")
			return
		}
		next(w, r)
	}
}

func (s *Server) csrfError(w http.ResponseWriter, r *http.Request, message string) {
	if wantsHTML(r) {
		s.renderUIError(w, r, http.StatusForbidden, "Forbidden", message)
		return
	}
	writeError(w, r, http.StatusForbidden, api.CodePermission, message, nil)
}

func (s *Server) loginPage(r *http.Request, status int, message string) *uiPage {
	page := &uiPage{
		Title: "Log in", ServerName: s.serverName(r), Next: safeAdminNext(r.URL.Query().Get("next")),
		GitHubEnabled: s.cfg.GitHub.ClientID != "",
	}
	if r.Method == http.MethodPost {
		page.Next = safeAdminNext(r.FormValue("next"))
	}
	if message != "" {
		page.Error = message
	}
	_ = status
	return page
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	next := safeAdminNext(r.URL.Query().Get("next"))
	if cookie, err := r.Cookie(sessionCookie); err == nil && cookie.Value != "" {
		if session, _, err := s.resolveUISession(r.Context(), cookie.Value); err == nil {
			if session.Kind == "pending" {
				http.Redirect(w, r, "/admin/account/pending", http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
	}
	s.renderUI(w, r, http.StatusOK, "login", s.loginPage(r, http.StatusOK, ""))
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.loginLimiter.Allow(clientIP(r)) {
		retry := formatRetry(s.loginLimiter.RetryAfter(clientIP(r)))
		w.Header().Set("Retry-After", retry)
		_ = s.store.AppendAudit(r.Context(), store.AuditEntry{
			Action: "session.login_rate_limited", Target: clientIP(r), RequestID: requestID(r),
		})
		if acceptsHTML(r) {
			s.renderUI(w, r, http.StatusTooManyRequests, "login", s.loginPage(r, http.StatusTooManyRequests, "Too many attempts. Retry in "+retry+" seconds."))
			return
		}
		writeError(w, r, http.StatusTooManyRequests, api.CodeRate, "login rate limit exceeded", nil)
		return
	}
	// The login form is tiny and unauthenticated; cap it well below the
	// request limit that authenticated forms get.
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	if !s.readForm(w, r) {
		return
	}
	ui := r.FormValue("_ui") == "1" || acceptsHTML(r)
	plain := r.FormValue("token")
	if plain == "" {
		if ui {
			s.renderUI(w, r, http.StatusBadRequest, "login", s.loginPage(r, http.StatusBadRequest, "Token is required."))
			return
		}
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "token is required", nil)
		return
	}
	token, err := s.store.AuthenticateToken(r.Context(), plain)
	if err != nil {
		_ = s.store.AppendAudit(r.Context(), store.AuditEntry{
			Action: "session.login_failed", Target: clientIP(r), Detail: "invalid token", RequestID: requestID(r),
		})
		if ui {
			s.renderUI(w, r, http.StatusUnauthorized, "login", s.loginPage(r, http.StatusUnauthorized, "Invalid token."))
			return
		}
		writeError(w, r, http.StatusUnauthorized, api.CodeAuth, "invalid token", nil)
		return
	}
	if !token.HasScope(store.ScopeReview) && !token.HasScope(store.ScopeAdmin) &&
		!(token.AccountID != "" && token.HasScope(store.ScopeRead)) {
		actor := actorOfToken(token)
		_ = s.store.AppendAudit(r.Context(), store.AuditEntry{
			ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
			Action: "session.login_denied", Target: token.ID, Detail: "no review or admin scope", RequestID: requestID(r),
		})
		if ui {
			s.renderUI(w, r, http.StatusForbidden, "login", s.loginPage(r, http.StatusForbidden, "This token cannot use the admin UI."))
			return
		}
		writeError(w, r, http.StatusForbidden, api.CodePermission, "token cannot use the admin UI", nil)
		return
	}
	sessionRaw, csrfRaw, session, err := s.store.CreateSession(r.Context(), token.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	expires := parseCookieExpiry(session.ExpiresAt)
	s.setCookie(w, sessionCookie, sessionRaw, expires)
	s.setCookie(w, csrfCookie, csrfRaw, expires)
	actor := actorOfToken(token)
	_ = s.store.AppendAudit(r.Context(), store.AuditEntry{
		ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
		Action: "session.login", Target: token.ID, RequestID: requestID(r),
	})
	if ui {
		http.Redirect(w, r, safeAdminNext(r.FormValue("next")), http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	session := sessionFrom(r.Context())
	if session != nil {
		if session.AccountID != "" && session.TokenID == "" {
			_ = s.store.DeleteAccountSession(r.Context(), session.ID)
		} else {
			_ = s.store.DeleteSession(r.Context(), session.ID)
		}
	}
	s.clearCookie(w, sessionCookie)
	s.clearCookie(w, csrfCookie)
	if wantsHTML(r) {
		http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) setCookie(w http.ResponseWriter, name, value string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/admin", HttpOnly: true,
		Secure: s.cfg.SecureCookies(), SameSite: http.SameSiteLaxMode,
		Expires: expires, MaxAge: 7 * 24 * 60 * 60,
	})
}

func (s *Server) clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: "", Path: "/admin", HttpOnly: true,
		Secure: s.cfg.SecureCookies(), SameSite: http.SameSiteLaxMode,
		MaxAge: -1, Expires: time.Unix(0, 0),
	})
}

func parseCookieExpiry(value string) time.Time {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Now().Add(7 * 24 * time.Hour)
	}
	return t
}

func formatRetry(d time.Duration) string {
	seconds := int(d.Seconds() + 0.5)
	if seconds < 1 {
		seconds = 1
	}
	return strconv.Itoa(seconds)
}
