package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func enableFakeGitHub(t *testing.T, ts *testServer) *string {
	t.Helper()
	fakeSecret, err := oauthRandom()
	if err != nil {
		t.Fatal(err)
	}
	fakeAccess, err := oauthRandom()
	if err != nil {
		t.Fatal(err)
	}
	var expectedChallenge string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if r.FormValue("client_secret") != fakeSecret || r.FormValue("redirect_uri") != "https://kb.example.test/admin/auth/github/callback" {
				t.Error("incorrect token exchange parameters")
			}
			sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != expectedChallenge {
				t.Error("token exchange verifier does not match the challenge")
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": fakeAccess, "scope": ""})
		case "/user":
			if r.Header.Get("Authorization") != "Bearer "+fakeAccess {
				t.Error("missing provider credential")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 12345, "login": "example-user"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	ts.server.cfg.BaseURL = "https://kb.example.test"
	ts.server.cfg.GitHub = GitHubConfig{ClientID: "example-client", ClientSecret: fakeSecret}
	ts.server.github.authorize = fake.URL + "/authorize"
	ts.server.github.token = fake.URL + "/token"
	ts.server.github.user = fake.URL + "/user"
	return &expectedChallenge
}

func githubLogin(t *testing.T, ts *testServer, expectedChallenge *string) (*http.Cookie, *http.Cookie, string) {
	t.Helper()
	start := uiCall(t, ts, "GET", "/admin/auth/github/start?next=%2Fadmin%2Fentries", nil, nil, nil, nil)
	if start.Code != http.StatusFound {
		t.Fatalf("start = %d: %s", start.Code, start.Body.String())
	}
	location, err := url.Parse(start.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	q := location.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" {
		t.Fatal("missing PKCE or state")
	}
	if scope, ok := q["scope"]; !ok || len(scope) != 1 || scope[0] != "" {
		t.Fatal("GitHub identity request did not explicitly request an empty scope")
	}
	if q.Get("redirect_uri") != "https://kb.example.test/admin/auth/github/callback" {
		t.Fatal("GitHub callback does not match the configured base URL")
	}
	*expectedChallenge = q.Get("code_challenge")
	var flow *http.Cookie
	for _, cookie := range start.Result().Cookies() {
		if cookie.Name == githubFlowCookie {
			flow = cookie
		}
	}
	if flow == nil || !flow.HttpOnly || !flow.Secure {
		t.Fatal("missing secure flow cookie")
	}
	callback := "/admin/auth/github/callback?" + url.Values{"state": {q.Get("state")}, "code": {"example-code"}}.Encode()
	rec := uiCall(t, ts, "GET", callback, flow, nil, nil, nil)
	// uiCall puts the first cookie in the session slot but preserves its name.
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("callback = %d: %s", rec.Code, rec.Body.String())
	}
	var session, csrf *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		switch cookie.Name {
		case sessionCookie:
			session = cookie
		case csrfCookie:
			csrf = cookie
		}
	}
	if session == nil || csrf == nil {
		t.Fatal("callback did not create session cookies")
	}
	return session, csrf, rec.Header().Get("Location")
}

func TestGitHubApprovalAndRoleAccess(t *testing.T) {
	ts := newTestServer(t)
	challenge := enableFakeGitHub(t, ts)
	pending, csrf, redirect := githubLogin(t, ts, challenge)
	if redirect != "/admin/account/pending" {
		t.Fatalf("pending redirect = %q", redirect)
	}
	if rec := uiCall(t, ts, "GET", "/admin/account/pending", pending, csrf, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("pending page = %d", rec.Code)
	}
	if rec := uiCall(t, ts, "GET", "/admin/entries", pending, csrf, nil, nil); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/admin/account/pending" {
		t.Fatalf("pending access = %d", rec.Code)
	}
	formPending := url.Values{"_ui": {"1"}, "_csrf": {csrf.Value}}
	if rec := uiCall(t, ts, "POST", "/admin/entries/save", pending, csrf, formPending, nil); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/admin/account/pending" {
		t.Fatalf("pending proposal = %d", rec.Code)
	}
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v1/entries"}, {"POST", "/api/v1/changes"},
	} {
		rec := ts.call(t, tc.method, tc.path, "", nil, func(r *http.Request) { r.AddCookie(pending) })
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("pending %s %s = %d", tc.method, tc.path, rec.Code)
		}
	}
	accounts, err := ts.store.Accounts(context.Background(), 100, 0)
	if err != nil || len(accounts) != 1 || accounts[0].State != store.AccountPending {
		t.Fatalf("account request = %#v, %v", accounts, err)
	}
	admin, adminCSRF := uiLogin(t, ts, ts.admin)
	form := url.Values{"_ui": {"1"}, "_csrf": {adminCSRF.Value}, "state": {"active"}, "role": {"viewer"}}
	if rec := uiCall(t, ts, "POST", "/admin/accounts/"+accounts[0].ID+"/access", admin, nil, form, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("approval without CSRF = %d", rec.Code)
	}
	approve := uiCall(t, ts, "POST", "/admin/accounts/"+accounts[0].ID+"/access", admin, adminCSRF, form, nil)
	if approve.Code != http.StatusSeeOther {
		t.Fatalf("approval = %d: %s", approve.Code, approve.Body.String())
	}
	if rec := uiCall(t, ts, "GET", "/admin/entries", pending, csrf, nil, nil); rec.Code != http.StatusSeeOther ||
		!strings.HasPrefix(rec.Header().Get("Location"), "/admin/login") {
		t.Fatalf("pending session survived approval: %d", rec.Code)
	}
	viewer, viewerCSRF, redirect := githubLogin(t, ts, challenge)
	if redirect != "/admin/entries" {
		t.Fatalf("active redirect = %q", redirect)
	}
	if rec := uiCall(t, ts, "GET", "/admin/entries", viewer, viewerCSRF, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("viewer entries = %d: %s", rec.Code, rec.Body.String())
	}
	other := uiNoteChange(t, ts, "chg_01arz3ndektsv4rrffq69g5fav", "kb_01arz3ndektsv4rrffq69g5fav",
		"unrelated-note", domain.Author{ID: "tok_other", Name: "other"})
	for _, path := range []string{"/admin/changes/" + other.ID, "/admin/changes/" + other.ID + "/checks"} {
		if rec := uiCall(t, ts, "GET", path, viewer, viewerCSRF, nil, nil); rec.Code != http.StatusNotFound {
			t.Errorf("viewer accessed another author's change at %s: %d", path, rec.Code)
		}
	}
	if rec := uiCall(t, ts, "GET", "/admin", viewer, viewerCSRF, nil, nil); strings.Contains(rec.Body.String(), "unrelated-note") {
		t.Fatal("dashboard exposed another author's pending change")
	}
	for _, path := range []string{"/admin/review", "/admin/accounts", "/admin/entries/new"} {
		if rec := uiCall(t, ts, "GET", path, viewer, viewerCSRF, nil, nil); rec.Code != http.StatusForbidden {
			t.Errorf("viewer %s = %d", path, rec.Code)
		}
	}
	if rec := uiCall(t, ts, "GET", "/admin/account", viewer, viewerCSRF, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("account page = %d", rec.Code)
	}
	secret, err := oauthRandom()
	if err != nil {
		t.Fatal(err)
	}
	personal := "kb_abcd1234_" + secret
	tokenForm := url.Values{
		"_ui": {"1"}, "_csrf": {viewerCSRF.Value}, "name": {"laptop"}, "scope": {"read"}, "token": {personal},
	}
	registered := uiCall(t, ts, "POST", "/admin/account/tokens", viewer, viewerCSRF, tokenForm, nil)
	if registered.Code != http.StatusSeeOther || strings.Contains(registered.Body.String(), personal) {
		t.Fatalf("personal token registration = %d", registered.Code)
	}
	if rec := ts.call(t, "GET", "/api/v1/entries", personal, nil); rec.Code != http.StatusOK {
		t.Fatalf("personal token read = %d", rec.Code)
	}
	tokenSession, tokenCSRF := uiLogin(t, ts, personal)
	if rec := uiCall(t, ts, "GET", "/admin/account", tokenSession, tokenCSRF, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("token session managed account = %d", rec.Code)
	}
	if rec := uiCall(t, ts, "POST", "/admin/account/sessions/ses_other/revoke", viewer, viewerCSRF,
		url.Values{"_ui": {"1"}, "_csrf": {viewerCSRF.Value}}, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("revoking another session = %d", rec.Code)
	}
	tokenForm.Set("scope", "admin")
	if rec := uiCall(t, ts, "POST", "/admin/account/tokens", viewer, viewerCSRF, tokenForm, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("personal token escalation = %d", rec.Code)
	}
	form.Set("role", "contributor")
	if rec := uiCall(t, ts, "POST", "/admin/accounts/"+accounts[0].ID+"/access", admin, adminCSRF, form, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("grant contributor = %d", rec.Code)
	}
	if rec := uiCall(t, ts, "GET", "/admin/entries/new", viewer, viewerCSRF, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("contributor entry editor = %d", rec.Code)
	}
	form.Set("state", "disabled")
	if rec := uiCall(t, ts, "POST", "/admin/accounts/"+accounts[0].ID+"/access", admin, adminCSRF, form, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("disable = %d", rec.Code)
	}
	if rec := uiCall(t, ts, "GET", "/admin/entries", viewer, viewerCSRF, nil, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("disabled session = %d", rec.Code)
	}
	if rec := ts.call(t, "GET", "/api/v1/entries", personal, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("disabled account personal token = %d", rec.Code)
	}
}

func TestGitHubFlowStateIsBoundExpiringAndSingleUse(t *testing.T) {
	g := newGitHubOAuth()
	now := time.Now()
	if !g.add("state", "binding", "verifier", "/admin", now) {
		t.Fatal("could not add flow")
	}
	if _, ok := g.take("state", "wrong", now); ok {
		t.Fatal("accepted wrong binding")
	}
	if _, ok := g.take("state", "binding", now); ok {
		t.Fatal("accepted replay")
	}
	if !g.add("state", "binding", "verifier", "/admin", now) {
		t.Fatal("could not add second flow")
	}
	if _, ok := g.take("state", "binding", now.Add(githubFlowTTL)); ok {
		t.Fatal("accepted expired flow")
	}
}

func TestGitHubCallbackRejectsMismatchedAndExpiredState(t *testing.T) {
	ts := newTestServer(t)
	enableFakeGitHub(t, ts)
	var logs bytes.Buffer
	ts.server.log = slog.New(slog.NewTextHandler(&logs, nil))
	start := uiCall(t, ts, "GET", "/admin/auth/github/start", nil, nil, nil, nil)
	location, err := url.Parse(start.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	state := location.Query().Get("state")
	var flow *http.Cookie
	for _, cookie := range start.Result().Cookies() {
		if cookie.Name == githubFlowCookie {
			flow = cookie
		}
	}
	if flow == nil || state == "" {
		t.Fatal("missing flow state")
	}
	code := "example-callback-code"
	path := "/admin/auth/github/callback?" + url.Values{"state": {state}, "code": {code}}.Encode()
	wrong := &http.Cookie{Name: githubFlowCookie, Value: "wrong"}
	if rec := uiCall(t, ts, "GET", path, wrong, nil, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("mismatched binding = %d", rec.Code)
	}
	if rec := uiCall(t, ts, "GET", path, flow, nil, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed state = %d", rec.Code)
	}
	for _, sensitive := range []string{state, flow.Value, code, ts.server.cfg.GitHub.ClientSecret} {
		if strings.Contains(logs.String(), sensitive) {
			t.Fatal("OAuth value was logged")
		}
	}
	accounts, err := ts.store.Accounts(context.Background(), 10, 0)
	if err != nil || len(accounts) != 0 {
		t.Fatalf("invalid callback created accounts: %d, %v", len(accounts), err)
	}
	start = uiCall(t, ts, "GET", "/admin/auth/github/start", nil, nil, nil, nil)
	location, _ = url.Parse(start.Header().Get("Location"))
	for _, cookie := range start.Result().Cookies() {
		if cookie.Name == githubFlowCookie {
			flow = cookie
		}
	}
	ts.server.WithClock(func() time.Time { return testClock.Add(githubFlowTTL) })
	path = "/admin/auth/github/callback?" + url.Values{"state": {location.Query().Get("state")}, "code": {code}}.Encode()
	if rec := uiCall(t, ts, "GET", path, flow, nil, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired callback = %d", rec.Code)
	}
}

func TestGitHubCallbackRejectsAmbiguousParameters(t *testing.T) {
	for _, duplicate := range []string{"state", "code"} {
		t.Run(duplicate, func(t *testing.T) {
			ts := newTestServer(t)
			enableFakeGitHub(t, ts)
			start := uiCall(t, ts, "GET", "/admin/auth/github/start", nil, nil, nil, nil)
			location, err := url.Parse(start.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			var flow *http.Cookie
			for _, cookie := range start.Result().Cookies() {
				if cookie.Name == githubFlowCookie {
					flow = cookie
				}
			}
			if flow == nil {
				t.Fatal("missing flow cookie")
			}
			query := url.Values{"state": {location.Query().Get("state")}, "code": {"example-code"}}
			query.Add(duplicate, query.Get(duplicate))
			callback := "/admin/auth/github/callback?" + query.Encode()
			if rec := uiCall(t, ts, "GET", callback, flow, nil, nil, nil); rec.Code != http.StatusUnauthorized {
				t.Fatalf("duplicate %s accepted: %d", duplicate, rec.Code)
			}
			query[duplicate] = query[duplicate][:1]
			callback = "/admin/auth/github/callback?" + query.Encode()
			if rec := uiCall(t, ts, "GET", callback, flow, nil, nil, nil); rec.Code != http.StatusUnauthorized {
				t.Fatalf("ambiguous flow replay accepted: %d", rec.Code)
			}
			accounts, err := ts.store.Accounts(context.Background(), 10, 0)
			if err != nil || len(accounts) != 0 {
				t.Fatalf("ambiguous callback created %d accounts: %v", len(accounts), err)
			}
		})
	}
}

func TestGitHubFailuresDoNotGrantAccessOrLeakValues(t *testing.T) {
	for _, tc := range []struct {
		name        string
		callbackErr bool
		disconnect  bool
		tokenStatus int
		scope       string
		omitScope   bool
		userStatus  int
		wantToken   int32
		wantUser    int32
	}{
		{name: "callback error", callbackErr: true},
		{name: "provider connection lost", disconnect: true},
		{name: "token endpoint unavailable", tokenStatus: http.StatusServiceUnavailable, wantToken: 1},
		{name: "broader previous grants", scope: "repo", wantToken: 1},
		{name: "unreported scopes", omitScope: true, wantToken: 1},
		{name: "identity endpoint unavailable", userStatus: http.StatusServiceUnavailable, wantToken: 1, wantUser: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := newTestServer(t)
			var logs bytes.Buffer
			ts.server.log = slog.New(slog.NewTextHandler(&logs, nil))
			admin, csrf := uiLogin(t, ts, ts.admin)
			secret, err := oauthRandom()
			if err != nil {
				t.Fatal(err)
			}
			access, err := oauthRandom()
			if err != nil {
				t.Fatal(err)
			}
			var tokenCalls, userCalls atomic.Int32
			fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/token":
					tokenCalls.Add(1)
					if tc.tokenStatus != 0 {
						w.WriteHeader(tc.tokenStatus)
						_, _ = w.Write([]byte("sensitive-provider-response"))
						return
					}
					body := map[string]string{"access_token": access}
					if !tc.omitScope {
						body["scope"] = tc.scope
					}
					_ = json.NewEncoder(w).Encode(body)
				case "/user":
					userCalls.Add(1)
					w.WriteHeader(tc.userStatus)
					_, _ = w.Write([]byte("sensitive-provider-response"))
				default:
					http.NotFound(w, r)
				}
			}))
			defer fake.Close()
			if tc.disconnect {
				fake.Close()
			}
			ts.server.cfg.BaseURL = "https://kb.example.test"
			ts.server.cfg.GitHub = GitHubConfig{ClientID: "example-client", ClientSecret: secret}
			ts.server.github.authorize = fake.URL + "/authorize"
			ts.server.github.token = fake.URL + "/token"
			ts.server.github.user = fake.URL + "/user"
			start := uiCall(t, ts, "GET", "/admin/auth/github/start", nil, nil, nil, nil)
			location, err := url.Parse(start.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			var flow *http.Cookie
			for _, cookie := range start.Result().Cookies() {
				if cookie.Name == githubFlowCookie {
					flow = cookie
				}
			}
			if flow == nil {
				t.Fatal("missing OAuth flow cookie")
			}
			state := location.Query().Get("state")
			code := "example-callback-code"
			query := url.Values{"state": {state}, "code": {code}}
			if tc.callbackErr {
				query.Set("error", "sensitive-provider-response")
			}
			callback := "/admin/auth/github/callback?" + query.Encode()
			result := uiCall(t, ts, "GET", callback, flow, nil, nil, nil)
			if result.Code != http.StatusUnauthorized {
				t.Fatalf("failed callback = %d", result.Code)
			}
			if tokenCalls.Load() != tc.wantToken || userCalls.Load() != tc.wantUser {
				t.Fatalf("provider calls = %d token, %d user", tokenCalls.Load(), userCalls.Load())
			}
			accounts, err := ts.store.Accounts(context.Background(), 10, 0)
			if err != nil || len(accounts) != 0 {
				t.Fatalf("failed sign-in created %d accounts: %v", len(accounts), err)
			}
			for _, sensitive := range []string{secret, access, code, state, flow.Value, "sensitive-provider-response"} {
				if strings.Contains(logs.String(), sensitive) || strings.Contains(result.Body.String(), sensitive) {
					t.Fatal("OAuth value or provider response was exposed")
				}
			}
			// A GitHub outage does not end an existing session or remove the
			// independent bootstrap token's recovery login.
			if rec := uiCall(t, ts, "GET", "/admin/entries", admin, csrf, nil, nil); rec.Code != http.StatusOK {
				t.Fatalf("existing recovery session = %d", rec.Code)
			}
			recovery, recoveryCSRF := uiLogin(t, ts, ts.admin)
			if rec := uiCall(t, ts, "GET", "/admin/accounts", recovery, recoveryCSRF, nil, nil); rec.Code != http.StatusOK {
				t.Fatalf("new recovery login = %d", rec.Code)
			}
		})
	}
}

func TestDeniedGitHubAccountRemainsRestricted(t *testing.T) {
	ts := newTestServer(t)
	challenge := enableFakeGitHub(t, ts)
	pending, csrf, _ := githubLogin(t, ts, challenge)
	accounts, err := ts.store.Accounts(context.Background(), 10, 0)
	if err != nil || len(accounts) != 1 {
		t.Fatalf("accounts = %d, %v", len(accounts), err)
	}
	admin, adminCSRF := uiLogin(t, ts, ts.admin)
	form := url.Values{"_ui": {"1"}, "_csrf": {adminCSRF.Value}, "state": {"denied"}, "role": {"admin"}, "force": {"1"}}
	if rec := uiCall(t, ts, "POST", "/admin/accounts/"+accounts[0].ID+"/access", admin, adminCSRF, form, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("deny account = %d", rec.Code)
	}
	if rec := uiCall(t, ts, "GET", "/admin/account/pending", pending, csrf, nil, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("old pending session survived denial = %d", rec.Code)
	}
	denied, deniedCSRF, redirect := githubLogin(t, ts, challenge)
	if redirect != "/admin/account/pending" {
		t.Fatalf("denied redirect = %q", redirect)
	}
	if rec := uiCall(t, ts, "GET", "/admin/account/pending", denied, deniedCSRF, nil, nil); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), "request was denied") {
		t.Fatalf("denied page = %d", rec.Code)
	}
	if rec := uiCall(t, ts, "GET", "/admin/entries", denied, deniedCSRF, nil, nil); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/admin/account/pending" {
		t.Fatalf("denied entry access = %d", rec.Code)
	}
	form = url.Values{"_ui": {"1"}, "_csrf": {deniedCSRF.Value}}
	if rec := uiCall(t, ts, "POST", "/admin/entries/save", denied, deniedCSRF, form, nil); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/admin/account/pending" {
		t.Fatalf("denied proposal = %d", rec.Code)
	}
	if rec := ts.call(t, "GET", "/api/v1/entries", "", nil, func(r *http.Request) { r.AddCookie(denied) }); rec.Code != http.StatusUnauthorized {
		t.Fatalf("denied API access = %d", rec.Code)
	}
}

func TestGitHubLoginRenameKeepsAccountAndGrants(t *testing.T) {
	ts := newTestServer(t)
	challenge := enableFakeGitHub(t, ts)
	githubLogin(t, ts, challenge)
	ctx := context.Background()
	accounts, err := ts.store.Accounts(ctx, 10, 0)
	if err != nil || len(accounts) != 1 {
		t.Fatalf("accounts = %d, %v", len(accounts), err)
	}
	original := accounts[0]
	if _, err := ts.store.SetAccountAccess(ctx, original.ID, store.AccountActive, store.RoleContributor, false, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	user := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"id": original.GitHubID, "login": "renamed-user"})
	}))
	defer user.Close()
	ts.server.github.user = user.URL
	session, csrf, _ := githubLogin(t, ts, challenge)
	updated, err := ts.store.Account(ctx, original.ID)
	if err != nil || updated.GitHubLogin != "renamed-user" || updated.State != store.AccountActive ||
		updated.Role != store.RoleContributor {
		t.Fatalf("renamed account = %#v, %v", updated, err)
	}
	accounts, err = ts.store.Accounts(ctx, 10, 0)
	if err != nil || len(accounts) != 1 {
		t.Fatalf("rename created %d accounts: %v", len(accounts), err)
	}
	if rec := uiCall(t, ts, "GET", "/admin/entries/new", session, csrf, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("renamed account lost contributor access = %d", rec.Code)
	}
}

func TestRequestLogsExcludeCredentialsAndChangeContent(t *testing.T) {
	ts := newTestServer(t)
	var logs bytes.Buffer
	ts.server.log = slog.New(slog.NewTextHandler(&logs, nil))
	challenge := enableFakeGitHub(t, ts)
	session, csrf, _ := githubLogin(t, ts, challenge)
	body := "example confidential entry content"
	message := "example confidential change message"
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: "kb_01arz3ndektsv4rrffq69g5fav", Type: "note", Slug: "log-test",
		Title: "Log test", Content: map[string]any{"body": body},
	}
	req := api.ChangeCreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5fav", Message: message,
		Ops: []api.ChangeOpInput{{Op: "add", EntryID: entry.ID, Entry: entry}},
	}
	created := ts.call(t, "POST", "/api/v1/changes", ts.client, req)
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d", created.Code)
	}
	if id := created.Header().Get("X-Request-ID"); id == "" || !strings.Contains(logs.String(), id) {
		t.Fatal("request log lacks the response's request ID")
	}
	if rec := ts.call(t, "GET", "/api/v1/entries?q="+url.QueryEscape(body), ts.client, nil); rec.Code != http.StatusOK {
		t.Fatalf("search = %d", rec.Code)
	}
	if rec := ts.call(t, "example-private-method", "/healthz", "", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("unsupported method = %d", rec.Code)
	}
	if strings.Contains(logs.String(), "example-private-method") {
		t.Fatal("request log exposed an unrecognized method")
	}
	// Path parameters and unmatched paths are untrusted too. A user may
	// accidentally put private content or a credential in either one.
	for _, path := range []string{"/api/v1/entries/example-private-slug", "/unknown/" + ts.client} {
		if rec := ts.call(t, "GET", path, ts.client, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("unknown path = %d", rec.Code)
		}
	}
	if !strings.Contains(logs.String(), "/api/v1/entries/{id}") {
		t.Fatal("request log lacks the matched route pattern")
	}
	for _, sensitive := range []string{body, message, ts.client, session.Value, csrf.Value, ts.server.cfg.GitHub.ClientSecret, "example-code"} {
		if strings.Contains(logs.String(), sensitive) {
			t.Fatal("request log exposed content or a credential")
		}
	}
	if strings.Contains(logs.String(), "example-private-slug") {
		t.Fatal("request log exposed an entry slug")
	}
	// Unexpected storage errors can also contain untrusted values.
	failure := httptest.NewRecorder()
	ts.server.writeStoreError(failure, httptest.NewRequest("GET", "/"+ts.client, nil), errors.New(body))
	if failure.Code != http.StatusInternalServerError || strings.Contains(logs.String(), body) ||
		strings.Contains(logs.String(), ts.client) {
		t.Fatal("error logging exposed untrusted content")
	}
}

func TestAccountCannotDelegateUnheldScopes(t *testing.T) {
	account := &store.Token{
		ID: "acct_example", AccountID: "acct_example",
		Scopes: []string{store.ScopeRead, store.ScopePropose, store.ScopeReview, store.ScopeAdmin},
	}
	if canDelegateToken(account, "admin", nil) || canDelegateToken(account, "custom", []string{store.ScopeForce}) {
		t.Fatal("account delegated force without the force grant")
	}
	if !canDelegateToken(account, "client", nil) || !canDelegateToken(account, "custom", []string{store.ScopeRead}) {
		t.Fatal("account could not delegate held scopes")
	}
	legacy := &store.Token{ID: "tok_service", Scopes: []string{store.ScopeAdmin}}
	if !canDelegateToken(legacy, "admin", nil) {
		t.Fatal("legacy service token behaviour changed")
	}
}

func TestAccountWebPermissionMatrix(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	for i, tc := range []struct {
		role         string
		newEntry     int
		review       int
		accounts     int
		adminSetting int
	}{
		{store.RoleViewer, http.StatusForbidden, http.StatusForbidden, http.StatusForbidden, http.StatusForbidden},
		{store.RoleContributor, http.StatusOK, http.StatusForbidden, http.StatusForbidden, http.StatusForbidden},
		{store.RoleReviewer, http.StatusOK, http.StatusOK, http.StatusForbidden, http.StatusForbidden},
		{store.RoleAdmin, http.StatusOK, http.StatusOK, http.StatusOK, http.StatusOK},
	} {
		t.Run(tc.role, func(t *testing.T) {
			account, err := ts.store.RegisterGitHubAccount(ctx, int64(800+i), "example-"+tc.role)
			if err != nil {
				t.Fatal(err)
			}
			account, err = ts.store.SetAccountAccess(ctx, account.ID, store.AccountActive, tc.role, false, store.Actor{})
			if err != nil {
				t.Fatal(err)
			}
			raw, csrfRaw, _, err := ts.store.CreateAccountSession(ctx, account)
			if err != nil {
				t.Fatal(err)
			}
			session := &http.Cookie{Name: sessionCookie, Value: raw}
			csrf := &http.Cookie{Name: csrfCookie, Value: csrfRaw}
			for path, want := range map[string]int{
				"/admin/entries": http.StatusOK, "/admin/entries/new": tc.newEntry,
				"/admin/review": tc.review, "/admin/accounts": tc.accounts,
				"/admin/checks": tc.review, "/admin/types": tc.adminSetting,
				"/admin/keys": tc.adminSetting, "/admin/audit": tc.adminSetting,
				"/admin/tokens": tc.adminSetting, "/admin/settings": tc.adminSetting,
				"/admin/backups/status": tc.adminSetting, "/admin/export": tc.adminSetting,
				"/admin/import": tc.adminSetting, "/admin/account": http.StatusOK,
			} {
				if rec := uiCall(t, ts, "GET", path, session, csrf, nil, nil); rec.Code != want {
					t.Errorf("%s = %d, want %d", path, rec.Code, want)
				}
			}
			form := url.Values{"_ui": {"1"}, "_csrf": {csrf.Value}, "reason": {"example"}, "ack": {"1"}}
			if rec := uiCall(t, ts, "POST", "/admin/changes/chg_example/force", session, csrf, form, nil); rec.Code != http.StatusForbidden {
				t.Errorf("force without grant = %d", rec.Code)
			}
		})
	}
}

func TestServiceTokenAPIScopeMatrix(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		scopes                []string
		read, propose, review bool
		admin, force          bool
	}{
		{name: "read", scopes: []string{store.ScopeRead}, read: true},
		{name: "propose", scopes: []string{store.ScopePropose}, propose: true},
		{name: "review", scopes: []string{store.ScopeReview}, review: true},
		{name: "admin", scopes: []string{store.ScopeAdmin}, admin: true},
		{name: "force", scopes: []string{store.ScopeForce}, force: true},
		{name: "client", scopes: []string{store.ScopeRead, store.ScopePropose}, read: true, propose: true},
		{name: "full", scopes: []string{store.ScopeRead, store.ScopePropose, store.ScopeReview, store.ScopeAdmin, store.ScopeForce},
			read: true, propose: true, review: true, admin: true, force: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := newTestServer(t)
			plain, token, err := ts.store.CreateToken(context.Background(), "service", "custom", tc.scopes, store.Actor{})
			if err != nil {
				t.Fatal(err)
			}
			if token.AccountID != "" || token.PrincipalID() != token.ID {
				t.Fatal("service token was assigned to an account")
			}
			cases := []struct {
				method, path string
				body         any
				allowed      bool
				success      int
			}{
				{"GET", "/api/v1/entries", nil, tc.read, http.StatusOK},
				{"GET", "/api/v1/changes", nil, tc.propose || tc.review || tc.admin, http.StatusOK},
				{"GET", "/api/v1/tokens", nil, tc.admin, http.StatusOK},
				{"POST", "/api/v1/changes/chg_01arz3ndektsv4rrffq69g5fav/approve", api.DecisionRequest{}, tc.review, http.StatusNotFound},
				{"POST", "/api/v1/changes/chg_01arz3ndektsv4rrffq69g5fav/force", api.DecisionRequest{Reason: "example"}, tc.force, http.StatusNotFound},
			}
			for _, c := range cases {
				want := http.StatusForbidden
				if c.allowed {
					want = c.success
				}
				if rec := ts.call(t, c.method, c.path, plain, c.body); rec.Code != want {
					t.Errorf("%s %s = %d, want %d", c.method, c.path, rec.Code, want)
				}
			}
		})
	}
}

func TestViewerCannotWithdrawAfterDowngrade(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	account, err := ts.store.RegisterGitHubAccount(ctx, 600, "example-author")
	if err != nil {
		t.Fatal(err)
	}
	account, err = ts.store.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleContributor, false, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	raw, csrfRaw, _, err := ts.store.CreateAccountSession(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	session := &http.Cookie{Name: sessionCookie, Value: raw}
	csrf := &http.Cookie{Name: csrfCookie, Value: csrfRaw}
	proposal := uiNoteChange(t, ts, "chg_01arz3ndektsv4rrffq69g5fav", "kb_01arz3ndektsv4rrffq69g5fav",
		"author-note", domain.Author{ID: account.ID, Name: account.Name})
	path := "/admin/changes/" + proposal.ID
	if rec := uiCall(t, ts, "GET", path, session, csrf, nil, nil); !strings.Contains(rec.Body.String(), ">Withdraw</button>") {
		t.Fatal("contributor cannot see withdraw action")
	}
	if _, err := ts.store.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleViewer, false, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if rec := uiCall(t, ts, "GET", path, session, csrf, nil, nil); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), ">Withdraw</button>") {
		t.Fatalf("viewer change page = %d, withdraw action still visible", rec.Code)
	}
	form := url.Values{"_ui": {"1"}, "_csrf": {csrf.Value}}
	if rec := uiCall(t, ts, "POST", path+"/withdraw", session, csrf, form, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer withdraw = %d", rec.Code)
	}
	got, err := ts.store.Change(ctx, proposal.ID)
	if err != nil || got.Status != proposal.Status {
		t.Fatalf("viewer changed proposal: %#v, %v", got, err)
	}
	if _, err := ts.store.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleContributor, false, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if rec := uiCall(t, ts, "POST", path+"/withdraw", session, csrf, form, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("contributor withdraw = %d", rec.Code)
	}
}

func TestPersonalTokenAPIPermissionMatrix(t *testing.T) {
	for _, tc := range []struct {
		role    string
		propose bool
		review  bool
		admin   bool
	}{
		{role: store.RoleViewer},
		{role: store.RoleContributor, propose: true},
		{role: store.RoleReviewer, propose: true, review: true},
		{role: store.RoleAdmin, propose: true, review: true, admin: true},
	} {
		t.Run(tc.role, func(t *testing.T) {
			ts := newTestServer(t)
			ctx := context.Background()
			account, err := ts.store.RegisterGitHubAccount(ctx, 777, "example-account")
			if err != nil {
				t.Fatal(err)
			}
			account, err = ts.store.SetAccountAccess(ctx, account.ID, store.AccountActive, tc.role, false, store.Actor{})
			if err != nil {
				t.Fatal(err)
			}
			plain, _, err := ts.store.CreatePersonalToken(ctx, account.ID, "personal", account.Scopes(), store.Actor{})
			if err != nil {
				t.Fatal(err)
			}
			other := uiNoteChange(t, ts, "chg_01arz3ndektsv4rrffq69g5fav", "kb_01arz3ndektsv4rrffq69g5fav",
				"other-note", domain.Author{ID: "tok_other", Name: "other"})
			entry := &domain.Entry{
				Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
				ID: "kb_01arz3ndektsv4rrffq69g5faw", Type: "note", Slug: "personal-note",
				Title: "Personal note", Content: map[string]any{"body": "Example."},
			}
			create := api.ChangeCreateRequest{
				ID: "chg_01arz3ndektsv4rrffq69g5faw", Message: "Add note",
				Ops: []api.ChangeOpInput{{Op: "add", EntryID: entry.ID, Entry: entry}},
			}
			if rec := ts.call(t, "GET", "/api/v1/entries", plain, nil); rec.Code != http.StatusOK {
				t.Fatalf("read = %d", rec.Code)
			}
			me := ts.call(t, "GET", "/api/v1/me", plain, nil)
			if me.Code != http.StatusOK {
				t.Fatalf("me = %d", me.Code)
			}
			identity := decode[api.MeResponse](t, me)
			if identity.AccountID != account.ID || identity.AccountName != account.Name {
				t.Fatalf("personal-token principal = %#v", identity)
			}
			wantCreate := http.StatusForbidden
			if tc.propose {
				wantCreate = http.StatusCreated
			}
			if rec := ts.call(t, "POST", "/api/v1/changes", plain, create); rec.Code != wantCreate {
				t.Fatalf("propose = %d, want %d", rec.Code, wantCreate)
			}
			wantReadOther := http.StatusNotFound
			if !tc.propose {
				wantReadOther = http.StatusForbidden
			} else if tc.review {
				wantReadOther = http.StatusOK
			}
			if rec := ts.call(t, "GET", "/api/v1/changes/"+other.ID, plain, nil); rec.Code != wantReadOther {
				t.Fatalf("read another change = %d, want %d", rec.Code, wantReadOther)
			}
			wantApprove := http.StatusForbidden
			if tc.review {
				wantApprove = http.StatusBadRequest // pending changes cannot yet be approved
			}
			if rec := ts.call(t, "POST", "/api/v1/changes/"+other.ID+"/approve", plain, api.DecisionRequest{}); rec.Code != wantApprove {
				t.Fatalf("approve = %d, want %d", rec.Code, wantApprove)
			}
			wantAdmin := http.StatusForbidden
			if tc.admin {
				wantAdmin = http.StatusOK
			}
			if rec := ts.call(t, "GET", "/api/v1/tokens", plain, nil); rec.Code != wantAdmin {
				t.Fatalf("token inventory = %d, want %d", rec.Code, wantAdmin)
			}
			if rec := ts.call(t, "POST", "/api/v1/changes/"+other.ID+"/force", plain, api.DecisionRequest{Reason: "example"}); rec.Code != http.StatusForbidden {
				t.Fatalf("force without grant = %d", rec.Code)
			}
		})
	}
}

func TestFourEyesBlocksPersonalTokenApprovalAndApplyWhenReady(t *testing.T) {
	ts := seededUIServer(t)
	ctx := context.Background()
	account, err := ts.store.RegisterGitHubAccount(ctx, 700, "example-author")
	if err != nil {
		t.Fatal(err)
	}
	account, err = ts.store.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleReviewer, true, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	scopes := []string{store.ScopeRead, store.ScopePropose, store.ScopeReview, store.ScopeForce}
	first, _, err := ts.store.CreatePersonalToken(ctx, account.ID, "first", scopes, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := ts.store.CreatePersonalToken(ctx, account.ID, "second", scopes, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: "kb_01arz3ndektsv4rrffq69g5fav", Type: "note", Slug: "four-eyes-api",
		Title: "Four eyes", Content: map[string]any{"body": "Example."}, Tags: []string{"web"},
	}
	create := api.ChangeCreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5fav", Message: "Add note",
		Ops: []api.ChangeOpInput{{Op: "add", EntryID: entry.ID, Entry: entry}},
	}
	if rec := ts.call(t, "POST", "/api/v1/changes", first, create); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d", rec.Code)
	}
	if err := ts.server.changes.Process(ctx, create.ID); err != nil {
		t.Fatal(err)
	}
	if err := ts.store.SetSetting(ctx, "review.four_eyes", "true", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if rec := ts.call(t, "POST", "/api/v1/changes/"+create.ID+"/approve", second, api.DecisionRequest{}); rec.Code != http.StatusBadRequest {
		t.Fatalf("self approval with second token = %d", rec.Code)
	}
	if rec := ts.call(t, "POST", "/api/v1/changes/"+create.ID+"/force", second, api.DecisionRequest{Reason: "example"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("self force with second token = %d", rec.Code)
	}
	raw, csrfRaw, _, err := ts.store.CreateAccountSession(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	session := &http.Cookie{Name: sessionCookie, Value: raw}
	csrf := &http.Cookie{Name: csrfCookie, Value: csrfRaw}
	form := url.Values{"_ui": {"1"}, "_csrf": {csrfRaw}, "apply": {"1"}}
	if rec := uiCall(t, ts, "POST", "/admin/entries/save", session, csrf, form, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("apply when ready under four eyes = %d", rec.Code)
	}
	if _, err := ts.store.Entry(ctx, entry.ID); err == nil {
		t.Fatal("self approval published an entry")
	}
	reviewer, err := ts.store.RegisterGitHubAccount(ctx, 701, "independent-reviewer")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.store.SetAccountAccess(ctx, reviewer.ID, store.AccountActive, store.RoleReviewer, false, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	independent, _, err := ts.store.CreatePersonalToken(ctx, reviewer.ID, "reviewer", []string{store.ScopeReview}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	if rec := ts.call(t, "POST", "/api/v1/changes/"+create.ID+"/approve", independent, api.DecisionRequest{}); rec.Code != http.StatusOK {
		t.Fatalf("independent approval = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestPersonalTokensSharePrincipalAndFourEyes(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	owner, err := ts.store.RegisterGitHubAccount(ctx, 701, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.store.SetAccountAccess(ctx, owner.ID, store.AccountActive, store.RoleReviewer, true, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	scopes := []string{store.ScopeRead, store.ScopePropose, store.ScopeReview, store.ScopeForce}
	first, firstMeta, err := ts.store.CreatePersonalToken(ctx, owner.ID, "first", scopes, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := ts.store.CreatePersonalToken(ctx, owner.ID, "second", scopes, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: "kb_01arz3ndektsv4rrffq69g5fba", Type: "note", Slug: "account-proposal",
		Title: "Account proposal", Content: map[string]any{"body": "Example."}, Tags: []string{"web"},
	}
	create := api.ChangeCreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5fba", Message: "Add note",
		Ops: []api.ChangeOpInput{{Op: "add", EntryID: entry.ID, Entry: entry}},
	}
	created := ts.call(t, "POST", "/api/v1/changes", first, create)
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", created.Code, created.Body.String())
	}
	var proposal domain.Change
	if err := json.Unmarshal(created.Body.Bytes(), &proposal); err != nil {
		t.Fatal(err)
	}
	if proposal.Author.ID != owner.ID || proposal.Author.CredentialID != firstMeta.ID {
		t.Fatalf("author = %#v", proposal.Author)
	}
	if rec := ts.call(t, "GET", "/api/v1/changes/"+proposal.ID, second, nil); rec.Code != http.StatusOK {
		t.Fatalf("second token cannot read own change: %d", rec.Code)
	}
	if err := ts.store.SetSetting(ctx, "review.four_eyes", "true", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	force := ts.call(t, "POST", "/api/v1/changes/"+proposal.ID+"/force", second, api.DecisionRequest{Reason: "test"})
	if force.Code != http.StatusBadRequest {
		t.Fatalf("self force via second token = %d: %s", force.Code, force.Body.String())
	}
	reviewer, err := ts.store.RegisterGitHubAccount(ctx, 702, "reviewer")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.store.SetAccountAccess(ctx, reviewer.ID, store.AccountActive, store.RoleReviewer, true, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	independent, reviewerMeta, err := ts.store.CreatePersonalToken(ctx, reviewer.ID, "reviewer-token",
		[]string{store.ScopeRead, store.ScopeForce}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	force = ts.call(t, "POST", "/api/v1/changes/"+proposal.ID+"/force", independent, api.DecisionRequest{Reason: "test"})
	if force.Code != http.StatusOK {
		t.Fatalf("independent force = %d: %s", force.Code, force.Body.String())
	}
	audit, err := ts.store.AuditList(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range audit {
		if item.Action == "change.force" && item.Target == proposal.ID &&
			item.ActorID == reviewer.ID && item.CredentialID == reviewerMeta.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("force audit lacks principal and credential identity")
	}
}
