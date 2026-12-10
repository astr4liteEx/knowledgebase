package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/store"
)

const (
	githubFlowCookie = "kb_github_flow"
	githubFlowTTL    = 10 * time.Minute
	githubFlowLimit  = 1000
)

type githubFlow struct {
	binding  [32]byte
	verifier string
	next     string
	expires  time.Time
}

// githubOAuth holds only short-lived, one-use pre-authentication state. The
// endpoint fields are fixed in production and are replaced only by tests.
type githubOAuth struct {
	mu        sync.Mutex
	flows     map[[32]byte]githubFlow
	authorize string
	token     string
	user      string
	client    *http.Client
}

func newGitHubOAuth() *githubOAuth {
	return &githubOAuth{
		flows:     make(map[[32]byte]githubFlow),
		authorize: "https://github.com/login/oauth/authorize",
		token:     "https://github.com/login/oauth/access_token",
		user:      "https://api.github.com/user",
		client: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func oauthRandom() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (g *githubOAuth) add(state, binding, verifier, next string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for key, flow := range g.flows {
		if !now.Before(flow.expires) {
			delete(g.flows, key)
		}
	}
	if len(g.flows) >= githubFlowLimit {
		return false
	}
	g.flows[sha256.Sum256([]byte(state))] = githubFlow{
		binding: sha256.Sum256([]byte(binding)), verifier: verifier,
		next: next, expires: now.Add(githubFlowTTL),
	}
	return true
}

func (g *githubOAuth) take(state, binding string, now time.Time) (githubFlow, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := sha256.Sum256([]byte(state))
	flow, ok := g.flows[key]
	// Consume a known state even on a bad binding, preventing retries.
	if ok {
		delete(g.flows, key)
	}
	got := sha256.Sum256([]byte(binding))
	if !ok || state == "" || binding == "" || !now.Before(flow.expires) ||
		subtle.ConstantTimeCompare(got[:], flow.binding[:]) != 1 {
		return githubFlow{}, false
	}
	return flow, true
}

func (s *Server) githubCallbackURL() string {
	return strings.TrimRight(s.cfg.BaseURL, "/") + "/admin/auth/github/callback"
}

func (s *Server) handleGitHubStart(w http.ResponseWriter, r *http.Request) {
	if s.cfg.GitHub.ClientID == "" {
		http.NotFound(w, r)
		return
	}
	if !s.loginLimiter.Allow(clientIP(r)) {
		w.Header().Set("Retry-After", formatRetry(s.loginLimiter.RetryAfter(clientIP(r))))
		s.renderUIError(w, r, http.StatusTooManyRequests, "Login unavailable", "Too many attempts. Try again later.")
		return
	}
	state, err := oauthRandom()
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Login unavailable", "Could not start sign-in.")
		return
	}
	binding, err := oauthRandom()
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Login unavailable", "Could not start sign-in.")
		return
	}
	verifier, err := oauthRandom()
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Login unavailable", "Could not start sign-in.")
		return
	}
	if !s.github.add(state, binding, verifier, safeAdminNext(r.URL.Query().Get("next")), s.clock()) {
		s.renderUIError(w, r, http.StatusServiceUnavailable, "Login unavailable", "Too many sign-ins are in progress.")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: githubFlowCookie, Value: binding, Path: "/admin/auth/github",
		HttpOnly: true, Secure: s.cfg.SecureCookies(), SameSite: http.SameSiteLaxMode,
		MaxAge: int(githubFlowTTL.Seconds()),
	})
	challenge := sha256.Sum256([]byte(verifier))
	params := url.Values{
		"client_id":             {s.cfg.GitHub.ClientID},
		"redirect_uri":          {s.githubCallbackURL()},
		"scope":                 {""},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.github.authorize+"?"+params.Encode(), http.StatusFound)
}

func (s *Server) handleGitHubCallback(w http.ResponseWriter, r *http.Request) {
	if s.cfg.GitHub.ClientID == "" {
		http.NotFound(w, r)
		return
	}
	binding := ""
	if cookie, err := r.Cookie(githubFlowCookie); err == nil {
		binding = cookie.Value
	}
	http.SetCookie(w, &http.Cookie{
		Name: githubFlowCookie, Path: "/admin/auth/github", HttpOnly: true,
		Secure: s.cfg.SecureCookies(), SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
	query := r.URL.Query()
	flow, ok := s.github.take(query.Get("state"), binding, s.clock())
	code := query.Get("code")
	if !ok || len(query["state"]) != 1 || len(query["code"]) != 1 ||
		query.Has("error") || code == "" || len(code) > 2048 {
		s.githubLoginError(w, r, http.StatusUnauthorized)
		return
	}
	identity, err := s.github.identity(r.Context(), s.cfg.GitHub, s.githubCallbackURL(), code, flow.verifier)
	if err != nil {
		s.githubLoginError(w, r, http.StatusUnauthorized)
		return
	}
	account, err := s.store.RegisterGitHubAccount(r.Context(), identity.ID, identity.Login)
	if err != nil {
		s.githubLoginError(w, r, http.StatusServiceUnavailable)
		return
	}
	raw, csrf, session, err := s.store.CreateAccountSession(r.Context(), account)
	if err != nil {
		s.githubLoginError(w, r, http.StatusForbidden)
		return
	}
	s.setCookie(w, sessionCookie, raw, parseCookieExpiry(session.ExpiresAt))
	s.setCookie(w, csrfCookie, csrf, parseCookieExpiry(session.ExpiresAt))
	_ = s.store.AppendAudit(r.Context(), store.AuditEntry{
		ActorID: account.ID, ActorName: account.Name, Action: "account.login",
		Target: account.ID, RequestID: requestID(r),
	})
	if session.Kind == "pending" {
		http.Redirect(w, r, "/admin/account/pending", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, flow.next, http.StatusSeeOther)
}

func (s *Server) githubLoginError(w http.ResponseWriter, r *http.Request, status int) {
	_ = s.store.AppendAudit(r.Context(), store.AuditEntry{
		Action: "account.login_failed", Target: clientIP(r), RequestID: requestID(r),
	})
	s.renderUI(w, r, status, "login", s.loginPage(r, status, "GitHub sign-in failed. Please try again."))
}

type githubIdentity struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
}

func (g *githubOAuth) identity(ctx context.Context, cfg GitHubConfig, callback, code, verifier string) (*githubIdentity, error) {
	values := url.Values{
		"client_id":     {cfg.ClientID},
		"client_secret": {cfg.ClientSecret},
		"code":          {code},
		"redirect_uri":  {callback},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.token, strings.NewReader(values.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var token struct {
		AccessToken string  `json:"access_token"`
		Scope       *string `json:"scope"`
	}
	// GitHub can reuse scopes previously granted to an OAuth app. Never use a
	// token with broader access than the unscoped identity lookup needs.
	if err := g.json(req, &token); err != nil || token.AccessToken == "" ||
		token.Scope == nil || strings.TrimSpace(*token.Scope) != "" {
		return nil, fmt.Errorf("GitHub token exchange failed")
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, g.user, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "knowledgebase-server")
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	var identity githubIdentity
	if err := g.json(req, &identity); err != nil || identity.ID <= 0 || identity.Login == "" {
		return nil, fmt.Errorf("GitHub identity lookup failed")
	}
	return &identity, nil
}

func (g *githubOAuth) json(req *http.Request, dest any) error {
	resp, err := g.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("provider returned an unsuccessful response")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024+1))
	if err != nil || len(data) > 64*1024 {
		return fmt.Errorf("provider response is unavailable or too large")
	}
	if err := json.Unmarshal(data, dest); err != nil {
		return fmt.Errorf("provider response is invalid")
	}
	return nil
}
