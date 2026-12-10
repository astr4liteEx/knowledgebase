package server

import (
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"

	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func (s *Server) handleAccountPending(w http.ResponseWriter, r *http.Request) {
	session := sessionFrom(r.Context())
	if session == nil || session.AccountID == "" || session.Kind != "pending" {
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
		return
	}
	account, err := s.store.Account(r.Context(), session.AccountID)
	if err != nil || (account.State != store.AccountPending && account.State != store.AccountDenied) {
		s.redirectToLogin(w, r)
		return
	}
	page := s.newUIPage(r, "Account approval", "")
	page.Data = account.State
	s.renderUI(w, r, http.StatusOK, "account_pending", page)
}

type accountsData struct {
	Accounts []*store.Account
	Offset   int
	Pages    accountPagination
}

type accountData struct {
	Account        *store.Account
	Tokens         []*store.Token
	Sessions       []*store.AccountSession
	CurrentSession string
	TokenOffset    int
	SessionOffset  int
	TokenPages     accountPagination
	SessionPages   accountPagination
}

const accountPageSize = 25

type accountPagination struct {
	Page                 int
	HasPrev, HasNext     bool
	PrevQuery, NextQuery template.URL
}

func accountPage(offset int, hasNext bool, link func(int) template.URL) accountPagination {
	pages := accountPagination{Page: offset/accountPageSize + 1, HasPrev: offset > 0, HasNext: hasNext}
	if pages.HasPrev {
		previous := offset - accountPageSize
		if previous < 0 {
			previous = 0
		}
		pages.PrevQuery = link(previous)
	}
	if pages.HasNext {
		pages.NextQuery = link(offset + accountPageSize)
	}
	return pages
}

// accountPageURL includes only validated offsets, not arbitrary request query
// parameters, in the pagination links.
func accountPageURL(path, anchor string, offsets map[string]int) template.URL {
	values := url.Values{}
	for key, value := range offsets {
		if value > 0 {
			values.Set(key, strconv.Itoa(value))
		}
	}
	if query := values.Encode(); query != "" {
		path += "?" + query
	}
	if anchor != "" {
		path += "#" + anchor
	}
	return template.URL(path)
}

func formOffset(r *http.Request, name string) int {
	n, err := strconv.Atoi(r.FormValue(name))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func redirectAccount(w http.ResponseWriter, r *http.Request, notice string) {
	values := url.Values{"notice": {notice}}
	for _, name := range []string{"token_offset", "session_offset"} {
		if offset := formOffset(r, name); offset > 0 {
			values.Set(name, strconv.Itoa(offset))
		}
	}
	http.Redirect(w, r, "/admin/account?"+values.Encode(), http.StatusSeeOther)
}

func (s *Server) activeAccountSession(w http.ResponseWriter, r *http.Request) *store.Session {
	session := sessionFrom(r.Context())
	if session == nil || session.AccountID == "" || session.TokenID != "" || session.Kind != "active" {
		s.renderUIError(w, r, http.StatusForbidden, "Account unavailable", "Sign in with GitHub to manage your account.")
		return nil
	}
	return session
}

func (s *Server) handleUIAccount(w http.ResponseWriter, r *http.Request) {
	session := s.activeAccountSession(w, r)
	if session == nil {
		return
	}
	tokenOffset, err := queryIntDefault(r, "token_offset", 0, 0)
	if err != nil {
		s.renderUIError(w, r, http.StatusBadRequest, "Invalid page", "Token page offset must be a non-negative integer.")
		return
	}
	sessionOffset, err := queryIntDefault(r, "session_offset", 0, 0)
	if err != nil {
		s.renderUIError(w, r, http.StatusBadRequest, "Invalid page", "Session page offset must be a non-negative integer.")
		return
	}
	account, err := s.store.Account(r.Context(), session.AccountID)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Account unavailable", "Could not load your account.")
		return
	}
	tokens, err := s.store.PersonalTokens(r.Context(), account.ID, accountPageSize+1, tokenOffset)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Account unavailable", "Could not load your personal tokens.")
		return
	}
	sessions, err := s.store.AccountSessions(r.Context(), account.ID, accountPageSize+1, sessionOffset)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Account unavailable", "Could not load your sessions.")
		return
	}
	tokenHasNext := len(tokens) > accountPageSize
	if tokenHasNext {
		tokens = tokens[:accountPageSize]
	}
	sessionHasNext := len(sessions) > accountPageSize
	if sessionHasNext {
		sessions = sessions[:accountPageSize]
	}
	page := s.newUIPage(r, "Account", "account")
	page.Data = accountData{
		Account: account, Tokens: tokens, Sessions: sessions, CurrentSession: session.ID,
		TokenOffset: tokenOffset, SessionOffset: sessionOffset,
		TokenPages: accountPage(tokenOffset, tokenHasNext, func(offset int) template.URL {
			return accountPageURL("/admin/account", "w-personal-tokens", map[string]int{
				"token_offset": offset, "session_offset": sessionOffset,
			})
		}),
		SessionPages: accountPage(sessionOffset, sessionHasNext, func(offset int) template.URL {
			return accountPageURL("/admin/account", "w-sessions", map[string]int{
				"token_offset": tokenOffset, "session_offset": offset,
			})
		}),
	}
	s.renderUI(w, r, http.StatusOK, "account", page)
}

func (s *Server) handleUIAccountSessionRevoke(w http.ResponseWriter, r *http.Request) {
	session := s.activeAccountSession(w, r)
	if session == nil {
		return
	}
	id := r.PathValue("id")
	if err := s.store.RevokeAccountSession(r.Context(), session.AccountID, id, s.actor(r)); err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Session not found", "That session does not exist.")
		return
	}
	if id == session.ID {
		s.clearCookie(w, sessionCookie)
		s.clearCookie(w, csrfCookie)
		http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
		return
	}
	redirectAccount(w, r, "Session revoked")
}

func (s *Server) handleUIAccountTokenCreate(w http.ResponseWriter, r *http.Request) {
	session := s.activeAccountSession(w, r)
	if session == nil {
		return
	}
	_, err := s.store.CreatePersonalTokenWithValue(r.Context(), session.AccountID, r.FormValue("name"),
		r.Form["scope"], r.FormValue("token"), s.actor(r))
	if err != nil {
		s.renderUIError(w, r, http.StatusUnprocessableEntity, "Token not registered",
			"Check the token format, name and selected permissions. The token was not stored.")
		return
	}
	redirectAccount(w, r, "Personal token registered")
}

func (s *Server) handleUIAccountTokenRevoke(w http.ResponseWriter, r *http.Request) {
	session := s.activeAccountSession(w, r)
	if session == nil {
		return
	}
	token, err := s.store.Token(r.Context(), r.PathValue("id"))
	if err != nil || token.AccountID != session.AccountID {
		s.renderUIError(w, r, http.StatusNotFound, "Token not found", "That personal token does not exist.")
		return
	}
	if err := s.store.RevokeToken(r.Context(), token.ID, s.actor(r)); err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Token not revoked", "Could not revoke that token.")
		return
	}
	redirectAccount(w, r, "Personal token revoked")
}

func (s *Server) handleUIAccounts(w http.ResponseWriter, r *http.Request) {
	offset, err := queryIntDefault(r, "offset", 0, 0)
	if err != nil {
		s.renderUIError(w, r, http.StatusBadRequest, "Invalid page", "Account page offset must be a non-negative integer.")
		return
	}
	accounts, err := s.store.Accounts(r.Context(), accountPageSize+1, offset)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Accounts unavailable", "Could not load accounts.")
		return
	}
	hasNext := len(accounts) > accountPageSize
	if hasNext {
		accounts = accounts[:accountPageSize]
	}
	page := s.newUIPage(r, "Accounts", "accounts")
	page.Data = accountsData{
		Accounts: accounts, Offset: offset,
		Pages: accountPage(offset, hasNext, func(offset int) template.URL {
			return accountPageURL("/admin/accounts", "w-accounts", map[string]int{"offset": offset})
		}),
	}
	s.renderUI(w, r, http.StatusOK, "accounts", page)
}

func (s *Server) handleUIAccountAccess(w http.ResponseWriter, r *http.Request) {
	state := r.FormValue("state")
	role := r.FormValue("role")
	force := r.FormValue("force") == "1"
	if state == store.AccountDenied {
		role, force = "", false
	}
	_, err := s.store.SetAccountAccess(r.Context(), r.PathValue("id"), state, role, force, s.actor(r))
	if err != nil {
		status := http.StatusUnprocessableEntity
		if errors.Is(err, store.ErrNotFound) {
			status = http.StatusNotFound
		}
		s.renderUIError(w, r, status, "Account access not changed", "The account or requested access is invalid.")
		return
	}
	values := url.Values{"notice": {"Account access updated"}}
	if offset := formOffset(r, "offset"); offset > 0 {
		values.Set("offset", strconv.Itoa(offset))
	}
	http.Redirect(w, r, "/admin/accounts?"+values.Encode(), http.StatusSeeOther)
}
