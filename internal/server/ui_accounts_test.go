package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func TestUIAccountsPagination(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	for i := 0; i <= accountPageSize; i++ {
		if _, err := ts.store.RegisterGitHubAccount(ctx, int64(1000+i), fmt.Sprintf("example-%02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	admin, csrf := uiLogin(t, ts, ts.admin)
	first := uiCall(t, ts, "GET", "/admin/accounts", admin, csrf, nil, nil)
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `aria-label="Account pages"`) ||
		!strings.Contains(first.Body.String(), "offset=25") {
		t.Fatalf("first account page = %d, pagination unavailable", first.Code)
	}
	older, err := ts.store.Accounts(ctx, 1, accountPageSize)
	if err != nil || len(older) != 1 {
		t.Fatalf("older account page = %d, %v", len(older), err)
	}
	if strings.Contains(first.Body.String(), older[0].ID) {
		t.Fatal("first page included an account from the next page")
	}
	second := uiCall(t, ts, "GET", "/admin/accounts?offset=25", admin, csrf, nil, nil)
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), older[0].ID) ||
		!strings.Contains(second.Body.String(), `name="offset" value="25"`) ||
		!strings.Contains(second.Body.String(), `href="/admin/accounts#w-accounts"`) {
		t.Fatalf("second account page = %d, missing account or previous page", second.Code)
	}
	form := url.Values{
		"_ui": {"1"}, "_csrf": {csrf.Value}, "offset": {"25"}, "state": {"active"}, "role": {"viewer"},
	}
	updated := uiCall(t, ts, "POST", "/admin/accounts/"+older[0].ID+"/access", admin, csrf, form, nil)
	location, err := url.Parse(updated.Header().Get("Location"))
	if updated.Code != http.StatusSeeOther || err != nil || location.Query().Get("offset") != "25" {
		t.Fatalf("account update = %d, page was not preserved", updated.Code)
	}
	account, err := ts.store.Account(ctx, older[0].ID)
	if err != nil || account.State != store.AccountActive || account.Role != store.RoleViewer {
		t.Fatalf("account on second page was not updated: %#v, %v", account, err)
	}
	for _, query := range []string{"offset=-1", "offset=invalid", "offset=999999999999999999999999"} {
		if rec := uiCall(t, ts, "GET", "/admin/accounts?"+query, admin, csrf, nil, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("account page %s = %d", query, rec.Code)
		}
	}
	empty := uiCall(t, ts, "GET", "/admin/accounts?offset=100", admin, csrf, nil, nil)
	if empty.Code != http.StatusOK || !strings.Contains(empty.Body.String(), "No accounts on this page.") ||
		!strings.Contains(empty.Body.String(), "Previous") {
		t.Fatalf("empty account page = %d", empty.Code)
	}
}

func TestUIAccountTokenAndSessionPagination(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	account, err := ts.store.RegisterGitHubAccount(ctx, 2000, "example-owner")
	if err != nil {
		t.Fatal(err)
	}
	account, err = ts.store.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleViewer, false, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	raw, csrfRaw, current, err := ts.store.CreateAccountSession(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	session := &http.Cookie{Name: sessionCookie, Value: raw}
	csrf := &http.Cookie{Name: csrfCookie, Value: csrfRaw}
	tokens := map[string]string{}
	sessions := map[string]string{current.ID: raw}
	for i := 0; i <= accountPageSize; i++ {
		plain, token, err := ts.store.CreatePersonalToken(ctx, account.ID, fmt.Sprintf("personal-%02d", i),
			[]string{store.ScopeRead}, store.Actor{ID: account.ID})
		if err != nil {
			t.Fatal(err)
		}
		tokens[token.ID] = plain
		sessionRaw, _, meta, err := ts.store.CreateAccountSession(ctx, account)
		if err != nil {
			t.Fatal(err)
		}
		sessions[meta.ID] = sessionRaw
	}
	other, err := ts.store.RegisterGitHubAccount(ctx, 2001, "example-other")
	if err != nil {
		t.Fatal(err)
	}
	other, err = ts.store.SetAccountAccess(ctx, other.ID, store.AccountActive, store.RoleViewer, false, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	otherPlain, otherToken, err := ts.store.CreatePersonalToken(ctx, other.ID, "other-private-token",
		[]string{store.ScopeRead}, store.Actor{ID: other.ID})
	if err != nil {
		t.Fatal(err)
	}
	otherSessionRaw, _, otherSession, err := ts.store.CreateAccountSession(ctx, other)
	if err != nil {
		t.Fatal(err)
	}

	first := uiCall(t, ts, "GET", "/admin/account", session, csrf, nil, nil)
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `aria-label="Personal token pages"`) ||
		!strings.Contains(first.Body.String(), `aria-label="Session pages"`) ||
		!strings.Contains(first.Body.String(), "token_offset=25") || !strings.Contains(first.Body.String(), "session_offset=25") {
		t.Fatalf("first account page = %d, pagination unavailable", first.Code)
	}
	olderTokens, err := ts.store.PersonalTokens(ctx, account.ID, accountPageSize, accountPageSize)
	if err != nil || len(olderTokens) != 1 {
		t.Fatalf("older tokens = %d, %v", len(olderTokens), err)
	}
	olderSessions, err := ts.store.AccountSessions(ctx, account.ID, accountPageSize, accountPageSize)
	if err != nil || len(olderSessions) != 2 {
		t.Fatalf("older sessions = %d, %v", len(olderSessions), err)
	}
	var oldSession *store.AccountSession
	for _, item := range olderSessions {
		if item.ID != current.ID {
			oldSession = item
			break
		}
	}
	if oldSession == nil {
		t.Fatal("no other session on the second page")
	}
	second := uiCall(t, ts, "GET", "/admin/account?token_offset=25&session_offset=25", session, csrf, nil, nil)
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), olderTokens[0].ID) ||
		!strings.Contains(second.Body.String(), oldSession.ID) ||
		!strings.Contains(second.Body.String(), `name="token_offset" value="25"`) ||
		!strings.Contains(second.Body.String(), `name="session_offset" value="25"`) ||
		!strings.Contains(second.Body.String(), `/admin/account?session_offset=25#w-personal-tokens`) ||
		!strings.Contains(second.Body.String(), `/admin/account?token_offset=25#w-sessions`) {
		t.Fatalf("second account page = %d, missing records or navigation", second.Code)
	}
	if strings.Contains(first.Body.String(), olderTokens[0].ID) ||
		strings.Contains(first.Body.String(), "other-private-token") ||
		strings.Contains(second.Body.String(), "other-private-token") {
		t.Fatal("pagination mixed pages or exposed another account's token")
	}
	for _, plain := range tokens {
		if strings.Contains(first.Body.String(), plain) || strings.Contains(second.Body.String(), plain) {
			t.Fatal("account page exposed a personal token")
		}
	}
	for _, raw := range sessions {
		if strings.Contains(first.Body.String(), raw) || strings.Contains(second.Body.String(), raw) {
			t.Fatal("account page exposed a session credential")
		}
	}

	form := url.Values{
		"_ui": {"1"}, "_csrf": {csrf.Value},
		"token_offset": {strconv.Itoa(accountPageSize)}, "session_offset": {strconv.Itoa(accountPageSize)},
	}
	revoked := uiCall(t, ts, "POST", "/admin/account/tokens/"+olderTokens[0].ID+"/revoke", session, csrf, form, nil)
	checkAccountPageRedirect(t, revoked.Code, revoked.Header().Get("Location"))
	if _, err := ts.store.AuthenticateToken(ctx, tokens[olderTokens[0].ID]); !errors.Is(err, store.ErrAuth) {
		t.Fatalf("token on second page remains usable: %v", err)
	}
	revoked = uiCall(t, ts, "POST", "/admin/account/sessions/"+oldSession.ID+"/revoke", session, csrf, form, nil)
	checkAccountPageRedirect(t, revoked.Code, revoked.Header().Get("Location"))
	if _, _, err := ts.store.AccountSessionByToken(ctx, sessions[oldSession.ID]); !errors.Is(err, store.ErrAuth) {
		t.Fatalf("session on second page remains usable: %v", err)
	}
	if rec := uiCall(t, ts, "POST", "/admin/account/tokens/"+otherToken.ID+"/revoke", session, csrf, form, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("revoking another account's token = %d", rec.Code)
	}
	if _, err := ts.store.AuthenticateToken(ctx, otherPlain); err != nil {
		t.Fatalf("another account's token was revoked: %v", err)
	}
	if rec := uiCall(t, ts, "POST", "/admin/account/sessions/"+otherSession.ID+"/revoke", session, csrf, form, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("revoking another account's session = %d", rec.Code)
	}
	if _, _, err := ts.store.AccountSessionByToken(ctx, otherSessionRaw); err != nil {
		t.Fatalf("another account's session was revoked: %v", err)
	}
	for _, query := range []string{"token_offset=-1", "session_offset=invalid", "token_offset=999999999999999999999999"} {
		if rec := uiCall(t, ts, "GET", "/admin/account?"+query, session, csrf, nil, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("account page %s = %d", query, rec.Code)
		}
	}
	empty := uiCall(t, ts, "GET", "/admin/account?token_offset=100&session_offset=100", session, csrf, nil, nil)
	if empty.Code != http.StatusOK || !strings.Contains(empty.Body.String(), "No personal tokens on this page.") ||
		!strings.Contains(empty.Body.String(), "No sessions on this page.") {
		t.Fatalf("empty personal pages = %d", empty.Code)
	}
}

func checkAccountPageRedirect(t *testing.T, status int, raw string) {
	t.Helper()
	location, err := url.Parse(raw)
	if status != http.StatusSeeOther || err != nil || location.Path != "/admin/account" ||
		location.Query().Get("token_offset") != "25" || location.Query().Get("session_offset") != "25" {
		t.Fatalf("account action = %d, page was not preserved", status)
	}
}
