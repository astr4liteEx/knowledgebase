package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/seedstore"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func uiLogin(t testing.TB, ts *testServer, token string) (*http.Cookie, *http.Cookie) {
	t.Helper()
	form := url.Values{"_ui": {"1"}, "token": {token}, "next": {"/admin"}}
	req := httptest.NewRequest("POST", "/admin/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("ui login = %d: %s", rec.Code, rec.Body.String())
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
		t.Fatalf("cookies = %#v", rec.Result().Cookies())
	}
	return session, csrf
}

func uiCall(t testing.TB, ts *testServer, method, path string, session, csrf *http.Cookie, form url.Values, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Accept", "text/html")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if session != nil {
		req.AddCookie(session)
	}
	if csrf != nil {
		req.AddCookie(csrf)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	return rec
}

func seededUIServer(t *testing.T) *testServer {
	t.Helper()
	ts := newTestServer(t)
	if err := seedstore.Ensure(context.Background(), ts.store, store.Actor{ID: "test", Name: "test"}); err != nil {
		t.Fatal(err)
	}
	if err := ts.store.SetSetting(context.Background(), "checks.global_set", "none", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	return ts
}

func TestUILoginAndPages(t *testing.T) {
	ts := seededUIServer(t)
	if rec := uiCall(t, ts, "GET", "/admin", nil, nil, nil, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("anonymous dashboard = %d", rec.Code)
	}
	login := uiCall(t, ts, "GET", "/admin/login", nil, nil, nil, nil)
	if login.Code != 200 || !strings.Contains(login.Body.String(), "Log in") {
		t.Fatalf("login page = %d: %s", login.Code, login.Body.String())
	}
	session, csrf := uiLogin(t, ts, ts.admin)
	for _, path := range []string{
		"/admin", "/admin/entries", "/admin/entries/new", "/admin/review",
		"/admin/checks", "/admin/types", "/admin/keys", "/admin/changelog",
		"/admin/audit", "/admin/tokens", "/admin/settings",
	} {
		rec := uiCall(t, ts, "GET", path, session, csrf, nil, nil)
		if rec.Code != 200 {
			t.Fatalf("%s = %d: %s", path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "admin page failed") {
			t.Fatalf("%s rendered a template error", path)
		}
	}
	// Static assets are embedded and served without a session.
	for path, wantType := range map[string]string{
		"/admin/static/app.css":                           "text/css",
		"/admin/static/htmx.min.js":                       "text/javascript",
		"/admin/static/theme.js":                          "text/javascript",
		"/admin/static/fonts/JetBrainsMono-Regular.woff2": "font/woff2",
		"/admin/static/fonts/JetBrainsMono-Bold.woff2":    "font/woff2",
	} {
		rec := uiCall(t, ts, "GET", path, nil, nil, nil, nil)
		if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), wantType) {
			t.Fatalf("%s = %d, content-type %q", path, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	// htmx search returns just the table fragment.
	rec := uiCall(t, ts, "GET", "/admin/entries?q=note", session, csrf, nil, map[string]string{"HX-Request": "true"})
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "<!doctype html>") || !strings.Contains(rec.Body.String(), "entries-table") {
		t.Fatalf("entries fragment = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestUIPermissions(t *testing.T) {
	ts := seededUIServer(t)
	reviewerPlain, _, err := ts.store.CreateToken(context.Background(), "reviewer", "custom", []string{store.ScopeReview}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	session, csrf := uiLogin(t, ts, reviewerPlain)
	for _, path := range []string{"/admin", "/admin/entries", "/admin/review", "/admin/checks", "/admin/checks/required-tags", "/admin/changelog"} {
		if rec := uiCall(t, ts, "GET", path, session, csrf, nil, nil); rec.Code != 200 {
			t.Fatalf("reviewer %s = %d: %s", path, rec.Code, rec.Body.String())
		}
	}
	for _, path := range []string{"/admin/types", "/admin/keys", "/admin/audit", "/admin/tokens", "/admin/settings", "/admin/entries/new"} {
		if rec := uiCall(t, ts, "GET", path, session, csrf, nil, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("reviewer %s = %d", path, rec.Code)
		}
	}
	// Client tokens cannot log in to the UI.
	form := url.Values{"_ui": {"1"}, "token": {ts.client}}
	req := httptest.NewRequest("POST", "/admin/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("client ui login = %d", rec.Code)
	}
}

func TestUIEntryLifecycle(t *testing.T) {
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	entryID, err := domain.NewEntryID()
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"},
		"entry_id": {entryID}, "type": {"note"}, "base_rev": {""},
		"title": {"UI note"}, "slug": {"ui-note"}, "summary": {"A note."},
		"tags": {"web, xss"}, "message": {"Add UI note"},
		"field.body": {"Hello **world**."},
	}
	rec := uiCall(t, ts, "POST", "/admin/entries/save", session, csrf, form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save entry = %d: %s", rec.Code, rec.Body.String())
	}
	location := rec.Header().Get("Location")
	if !strings.HasPrefix(location, "/admin/changes/chg_") {
		t.Fatalf("save redirect = %q", location)
	}
	changeID := strings.TrimPrefix(strings.SplitN(location, "?", 2)[0], "/admin/changes/")
	if err := ts.server.changes.Process(context.Background(), changeID); err != nil {
		t.Fatal(err)
	}
	detail := uiCall(t, ts, "GET", "/admin/changes/"+changeID, session, csrf, nil, nil)
	if detail.Code != 200 || !strings.Contains(detail.Body.String(), "Approve and apply") {
		t.Fatalf("change page = %d: %s", detail.Code, detail.Body.String())
	}
	rec = uiCall(t, ts, "POST", "/admin/changes/"+changeID+"/approve", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "note": {"looks good"},
	}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	entry := uiCall(t, ts, "GET", "/admin/entries/ui-note", session, csrf, nil, nil)
	if entry.Code != 200 || !strings.Contains(entry.Body.String(), "<strong>world</strong>") {
		t.Fatalf("entry page = %d: %s", entry.Code, entry.Body.String())
	}
	if _, err := ts.store.Entry(context.Background(), entryID); err != nil {
		t.Fatalf("entry not published: %v", err)
	}
}

func TestUIMarkdownXSS(t *testing.T) {
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	entryID, err := domain.NewEntryID()
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"},
		"entry_id": {entryID}, "type": {"note"},
		"title": {"XSS fixture"}, "slug": {"xss-fixture"}, "message": {"Add XSS fixture"},
		"field.body": {"<script>alert(1)</script>\n\n[click](javascript:alert(1))"},
	}
	rec := uiCall(t, ts, "POST", "/admin/entries/save", session, csrf, form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save = %d: %s", rec.Code, rec.Body.String())
	}
	changeID := strings.TrimPrefix(strings.SplitN(rec.Header().Get("Location"), "?", 2)[0], "/admin/changes/")
	if err := ts.server.changes.Process(context.Background(), changeID); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.server.changes.Approve(context.Background(), changeID, domain.Author{ID: "tok_admin", Name: "admin"}, ""); err != nil {
		t.Fatal(err)
	}
	page := uiCall(t, ts, "GET", "/admin/entries/xss-fixture", session, csrf, nil, nil)
	body := page.Body.String()
	if strings.Contains(body, "<script>alert(1)</script>") || strings.Contains(body, `href="javascript:`) {
		t.Fatalf("unsafe markdown rendered: %s", body)
	}
}

func TestUIFormsRequireCSRF(t *testing.T) {
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	entryID, _ := domain.NewEntryID()
	form := url.Values{
		"_ui": {"1"}, "entry_id": {entryID}, "type": {"note"},
		"title": {"No CSRF"}, "slug": {"no-csrf"}, "message": {"test"},
		"field.body": {"body"},
	}
	rec := uiCall(t, ts, "POST", "/admin/entries/save", session, csrf, form, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing csrf = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestUIBlockedAndForce(t *testing.T) {
	ts := seededUIServer(t)
	ctx := context.Background()
	if err := checkSet(ctx, ts, "ui-blocking", "required-tags"); err != nil {
		t.Fatal(err)
	}
	typ := &domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
		Name: "ui-block", Title: "UI block",
		Fields: []domain.Field{{Name: "body", Type: domain.FieldText, Required: true}},
		Checks: domain.CheckBinding{Set: "ui-blocking"},
	}
	if _, err := ts.store.PutType(ctx, typ, "", store.Actor{ID: "test", Name: "test"}); err != nil {
		t.Fatal(err)
	}
	session, csrf := uiLogin(t, ts, ts.admin)
	entryID, _ := domain.NewEntryID()
	rec := uiCall(t, ts, "POST", "/admin/entries/save", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"},
		"entry_id": {entryID}, "type": {"ui-block"},
		"title": {"Blocked entry"}, "slug": {"blocked-entry"}, "message": {"Add blocked"},
		"field.body": {"No tags here."},
	}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save blocked = %d: %s", rec.Code, rec.Body.String())
	}
	changeID := strings.TrimPrefix(strings.SplitN(rec.Header().Get("Location"), "?", 2)[0], "/admin/changes/")
	if err := ts.server.changes.Process(ctx, changeID); err != nil {
		t.Fatal(err)
	}
	page := uiCall(t, ts, "GET", "/admin/changes/"+changeID, session, csrf, nil, nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), "no required tag") || strings.Contains(page.Body.String(), "Approve and apply") {
		t.Fatalf("blocked page = %d: %s", page.Code, page.Body.String())
	}
	// Force needs the explicit acknowledgement.
	rec = uiCall(t, ts, "POST", "/admin/changes/"+changeID+"/force", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "reason": {"false positive"},
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("force without ack = %d", rec.Code)
	}
	rec = uiCall(t, ts, "POST", "/admin/changes/"+changeID+"/force", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "ack": {"1"}, "reason": {"false positive"},
	}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("force = %d: %s", rec.Code, rec.Body.String())
	}
	if err := ts.server.changes.ProcessPostForce(ctx, changeID); err != nil {
		t.Fatal(err)
	}
	page = uiCall(t, ts, "GET", "/admin/changes/"+changeID, session, csrf, nil, nil)
	body := page.Body.String()
	if !strings.Contains(body, "forced") || !strings.Contains(body, "failed-after-force") || !strings.Contains(body, "false positive") {
		t.Fatalf("forced page = %d: %s", page.Code, body)
	}
	audit, err := ts.store.AuditList(ctx, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range audit {
		if entry.Action == "change.force" {
			found = true
		}
	}
	if !found {
		t.Fatal("force not audited")
	}
}

func checkSet(ctx context.Context, ts *testServer, name, checkName string) error {
	return saveSet(ctx, ts, name, checkName)
}

func TestUIReviewerCanDecide(t *testing.T) {
	ts := seededUIServer(t)
	ctx := context.Background()
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: "kb_01arz3ndektsv4rrffq69g5fav", Type: "note", Slug: "reviewer-note",
		Title: "Reviewer note", Content: map[string]any{"body": "Body."}, Tags: []string{"web"},
	}
	changeID := "chg_01arz3ndektsv4rrffq69g5fav"
	created, err := ts.server.changes.Create(ctx, change.CreateRequest{
		ID: changeID, Message: "add reviewer note",
		Ops: []change.InputOp{{Op: domain.OpAdd, EntryID: entry.ID, Entry: entry}},
	}, domain.Author{ID: "tok_admin", Name: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.server.changes.Process(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	plain, _, err := ts.store.CreateToken(ctx, "reviewer", "custom", []string{store.ScopeReview}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	session, csrf := uiLogin(t, ts, plain)
	rec := uiCall(t, ts, "POST", "/admin/changes/"+changeID+"/approve", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "note": {"reviewed"},
	}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("reviewer approve = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := ts.store.Entry(ctx, entry.ID); err != nil {
		t.Fatalf("reviewer approval did not publish: %v", err)
	}
	// A review token cannot force.
	rec = uiCall(t, ts, "POST", "/admin/changes/"+changeID+"/force", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "ack": {"1"}, "reason": {"nope"},
	}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reviewer force = %d", rec.Code)
	}
}

func TestUIHtmxFragmentsAndValidation(t *testing.T) {
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	preview := uiCall(t, ts, "POST", "/admin/entries/preview", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "type": {"note"}, "entry_id": {"kb_01arz3ndektsv4rrffq69g5fav"},
		"title": {"Preview"}, "slug": {"preview"}, "field.body": {"**bold**"},
	}, map[string]string{"HX-Request": "true"})
	if preview.Code != 200 || !strings.Contains(preview.Body.String(), "<strong>bold</strong>") || strings.Contains(preview.Body.String(), "<!doctype html>") {
		t.Fatalf("preview = %d: %s", preview.Code, preview.Body.String())
	}
	// Validation keeps the submitted body and reports the missing title.
	entryID, _ := domain.NewEntryID()
	invalid := uiCall(t, ts, "POST", "/admin/entries/save", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "entry_id": {entryID}, "type": {"note"},
		"title": {""}, "slug": {""}, "message": {"bad"},
		"field.body": {"keep this body"},
	}, nil)
	if invalid.Code != http.StatusUnprocessableEntity || !strings.Contains(invalid.Body.String(), "keep this body") {
		t.Fatalf("validation page = %d: %s", invalid.Code, invalid.Body.String())
	}
	empty := uiCall(t, ts, "GET", "/admin/entries", session, csrf, nil, nil)
	if !strings.Contains(empty.Body.String(), "No entries match") {
		t.Fatalf("empty entries state missing")
	}
}
