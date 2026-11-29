package server

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/astr4liteEx/kb/internal/api"
	"github.com/astr4liteEx/kb/internal/store"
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

// withSession resolves the admin UI session cookie and attaches the session
// and its token to the request. It does not check CSRF; wrap unsafe handlers
// with requireCSRF.
func (s *Server) withSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil || cookie.Value == "" {
			writeError(w, r, http.StatusUnauthorized, api.CodeAuth, "missing session", nil)
			return
		}
		session, token, err := s.store.SessionByToken(r.Context(), cookie.Value)
		if err != nil {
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
			writeError(w, r, http.StatusForbidden, api.CodePermission, "session is required", nil)
			return
		}
		cookie, err := r.Cookie(csrfCookie)
		if err != nil || cookie.Value == "" {
			writeError(w, r, http.StatusForbidden, api.CodePermission, "csrf token is missing", nil)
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
			writeError(w, r, http.StatusForbidden, api.CodePermission, "csrf token is missing or invalid", nil)
			return
		}
		if err := s.store.CheckCSRF(r.Context(), session.ID, submitted); err != nil {
			writeError(w, r, http.StatusForbidden, api.CodePermission, "csrf token is missing or invalid", nil)
			return
		}
		next(w, r)
	}
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.loginLimiter.Allow(clientIP(r)) {
		w.Header().Set("Retry-After", formatRetry(s.loginLimiter.RetryAfter(clientIP(r))))
		writeError(w, r, http.StatusTooManyRequests, api.CodeRate, "login rate limit exceeded", nil)
		return
	}
	if !s.readForm(w, r) {
		return
	}
	plain := r.FormValue("token")
	if plain == "" {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "token is required", nil)
		return
	}
	token, err := s.store.AuthenticateToken(r.Context(), plain)
	if err != nil {
		writeError(w, r, http.StatusUnauthorized, api.CodeAuth, "invalid token", nil)
		return
	}
	if !token.HasScope(store.ScopeReview) && !token.HasScope(store.ScopeAdmin) {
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
	_ = s.store.AppendAudit(r.Context(), store.AuditEntry{
		ActorID: token.ID, ActorName: token.Name,
		Action: "session.login", Target: token.ID, RequestID: requestID(r),
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	session := sessionFrom(r.Context())
	if session != nil {
		_ = s.store.DeleteSession(r.Context(), session.ID)
	}
	s.clearCookie(w, sessionCookie)
	s.clearCookie(w, csrfCookie)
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
