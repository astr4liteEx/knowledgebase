package server

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/web"
)

func uiNoteChange(t *testing.T, ts *testServer, id, entryID, slug string, author domain.Author) *domain.Change {
	t.Helper()
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: entryID, Type: "note", Slug: slug, Title: "Note " + slug,
		Content: map[string]any{"body": "Body."}, Tags: []string{"web"},
	}
	created, err := ts.server.changes.Create(context.Background(), change.CreateRequest{
		ID: id, Message: "add " + slug,
		Ops: []change.InputOp{{Op: domain.OpAdd, EntryID: entryID, Entry: entry}},
	}, author)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func TestUISessionExpiryAndHtmxRedirect(t *testing.T) {
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	if rec := uiCall(t, ts, "GET", "/admin/review", session, csrf, nil, nil); rec.Code != 200 {
		t.Fatalf("fresh session = %d", rec.Code)
	}
	// Past the 12 hour idle limit the session is refused.
	ts.store.WithClock(func() time.Time { return testClock.Add(13 * time.Hour) })
	rec := uiCall(t, ts, "GET", "/admin/review?status=all", session, csrf, nil, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/login?next="+url.QueryEscape("/admin/review?status=all") {
		t.Fatalf("expired session = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	// htmx must not swap the login page into a fragment.
	rec = uiCall(t, ts, "GET", "/admin/entries?q=x", session, csrf, nil, map[string]string{
		"HX-Request": "true", "HX-Current-URL": "http://example.com/admin/entries?q=x",
	})
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("HX-Redirect") != "/admin/login?next="+url.QueryEscape("/admin/entries?q=x") {
		t.Fatalf("htmx expired session = %d %q", rec.Code, rec.Header().Get("HX-Redirect"))
	}
	// An expired session cannot post either, even with a valid CSRF token.
	rec = uiCall(t, ts, "POST", "/admin/tokens", session, csrf, url.Values{"_csrf": {csrf.Value}, "_ui": {"1"}, "name": {"x"}, "role": {"client"}}, nil)
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/admin/login") {
		t.Fatalf("expired post = %d", rec.Code)
	}
	// Logout clears the session.
	ts.store.WithClock(func() time.Time { return testClock })
	fresh, freshCSRF := uiLogin(t, ts, ts.admin)
	rec = uiCall(t, ts, "POST", "/admin/logout", fresh, freshCSRF, url.Values{"_csrf": {freshCSRF.Value}, "_ui": {"1"}}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("logout = %d", rec.Code)
	}
	if rec := uiCall(t, ts, "GET", "/admin", fresh, freshCSRF, nil, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("after logout = %d", rec.Code)
	}
}

func TestUICheckPolling(t *testing.T) {
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	created := uiNoteChange(t, ts, "chg_01arz3ndektsv4rrffq69g5fav", "kb_01arz3ndektsv4rrffq69g5fav", "poll-note", domain.Author{ID: "tok_other", Name: "other"})
	path := "/admin/changes/" + created.ID + "/checks"
	rec := uiCall(t, ts, "GET", path, session, csrf, nil, map[string]string{"HX-Request": "true"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `hx-trigger="every 2s"`) || rec.Header().Get("HX-Refresh") != "" {
		t.Fatalf("pending poll = %d %q: %s", rec.Code, rec.Header().Get("HX-Refresh"), rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "<!doctype html>") {
		t.Fatal("poll returned a full page")
	}
	if err := ts.server.changes.Process(context.Background(), created.ID); err != nil {
		t.Fatal(err)
	}
	rec = uiCall(t, ts, "GET", path, session, csrf, nil, map[string]string{"HX-Request": "true"})
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "hx-trigger") || rec.Header().Get("HX-Refresh") != "true" {
		t.Fatalf("terminal poll = %d %q: %s", rec.Code, rec.Header().Get("HX-Refresh"), rec.Body.String())
	}
}

func TestUIErrorPages(t *testing.T) {
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	for path, want := range map[string]string{
		"/admin/entries/no-such-entry":                  "Entry not found",
		"/admin/changes/chg_01arz3ndektsv4rrffq69g5fav": "Change not found",
		"/admin/types/no-such-type":                     "Type not found",
		"/admin/no-such-page":                           "Not found",
	} {
		rec := uiCall(t, ts, "GET", path, session, csrf, nil, nil)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), want) || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("%s = %d: %s", path, rec.Code, rec.Body.String())
		}
	}
	// A panic in an admin handler renders an HTML 500 without the panic text.
	handler := ts.server.recoverer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("secret detail") }))
	req := httptest.NewRequest("GET", "/admin/anything", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "Something went wrong") || strings.Contains(rec.Body.String(), "secret detail") {
		t.Fatalf("panic page = %d: %s", rec.Code, rec.Body.String())
	}
}

// TestUICSPHygiene keeps the templates compatible with the strict CSP: no
// inline styles, no inline scripts or event handlers, no javascript: links,
// and htmx configured not to inject its indicator style or eval.
func TestUICSPHygiene(t *testing.T) {
	scriptTag := regexp.MustCompile(`<script\b[^>]*>`)
	handlerAttr := regexp.MustCompile(`\son[a-z]+\s*=`)
	err := fs.WalkDir(web.Files, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := web.Files.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(data)
		if strings.Contains(text, "style=") || strings.Contains(text, "<style") {
			t.Errorf("%s has an inline style", path)
		}
		for _, tag := range scriptTag.FindAllString(text, -1) {
			if !strings.Contains(tag, `src="/admin/static/`) {
				t.Errorf("%s has an inline script: %s", path, tag)
			}
		}
		if handlerAttr.MatchString(text) {
			t.Errorf("%s has an inline event handler", path)
		}
		if strings.Contains(text, "javascript:") || strings.Contains(text, "hx-on") || strings.Contains(text, "hx-vars") {
			t.Errorf("%s needs eval or a javascript: URL", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, script := range []string{"static/app.js", "static/theme.js", "static/live.js"} {
		code, err := web.Files.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"eval(", "new Function", "innerHTML", ".style."} {
			if strings.Contains(string(code), banned) {
				t.Errorf("%s uses %s", script, banned)
			}
		}
	}
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	rec := uiCall(t, ts, "GET", "/admin", session, csrf, nil, nil)
	const policy = "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"
	if got := rec.Header().Get("Content-Security-Policy"); got != policy {
		t.Fatalf("CSP = %q", got)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"includeIndicatorStyles":false`) || !strings.Contains(body, `"allowEval":false`) || !strings.Contains(body, `"historyCacheSize":0`) {
		t.Fatal("htmx config does not disable injected styles, eval or the history cache")
	}
	if !strings.Contains(body, `hx-headers='{"X-CSRF-Token": "`+csrf.Value+`"}'`) {
		t.Fatal("htmx requests do not carry the CSRF token")
	}
	// The saved theme is applied by a blocking first-party script before the
	// stylesheet, so a light page never flashes dark first.
	theme := strings.Index(body, `<script src="/admin/static/theme.js"></script>`)
	sheet := strings.Index(body, `<link rel="stylesheet" href="/admin/static/app.css">`)
	if theme < 0 || sheet < 0 || theme > sheet {
		t.Fatalf("theme.js must load before app.css (theme %d, stylesheet %d)", theme, sheet)
	}
	// The header form carries the token too, so htmx and plain posts agree.
	rec = uiCall(t, ts, "POST", "/admin/entries/preview", session, csrf, url.Values{"type": {"note"}}, map[string]string{
		"HX-Request": "true", "X-CSRF-Token": csrf.Value,
	})
	if rec.Code != 200 {
		t.Fatalf("htmx post with header token = %d", rec.Code)
	}
	rec = uiCall(t, ts, "POST", "/admin/entries/preview", session, csrf, url.Values{"type": {"note"}}, map[string]string{"HX-Request": "true"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("htmx post without token = %d", rec.Code)
	}
}

func TestUIWithdrawAndApplyWhenReady(t *testing.T) {
	ts := seededUIServer(t)
	ctx := context.Background()
	session, csrf := uiLogin(t, ts, ts.admin)
	admin, err := ts.store.AuthenticateToken(ctx, ts.admin)
	if err != nil {
		t.Fatal(err)
	}
	own := uiNoteChange(t, ts, "chg_01arz3ndektsv4rrffq69g5fav", "kb_01arz3ndektsv4rrffq69g5fav", "own-note", domain.Author{ID: admin.ID, Name: admin.Name})
	page := uiCall(t, ts, "GET", "/admin/changes/"+own.ID, session, csrf, nil, nil)
	if !strings.Contains(page.Body.String(), "/withdraw") {
		t.Fatal("author does not see withdraw")
	}
	rec := uiCall(t, ts, "POST", "/admin/changes/"+own.ID+"/withdraw", session, csrf, url.Values{"_csrf": {csrf.Value}, "_ui": {"1"}}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("withdraw = %d: %s", rec.Code, rec.Body.String())
	}
	if got, _ := ts.server.changes.Get(ctx, own.ID); got.Status != domain.ChangeWithdrawn {
		t.Fatalf("status = %s", got.Status)
	}
	other := uiNoteChange(t, ts, "chg_01arz3ndektsv4rrffq69g5faw", "kb_01arz3ndektsv4rrffq69g5faw", "other-note", domain.Author{ID: "tok_other", Name: "other"})
	if page := uiCall(t, ts, "GET", "/admin/changes/"+other.ID, session, csrf, nil, nil); strings.Contains(page.Body.String(), "/withdraw") {
		t.Fatal("a non-author sees withdraw")
	}

	// "Apply when checks pass" records the approval; the worker applies it.
	entryID, _ := domain.NewEntryID()
	rec = uiCall(t, ts, "POST", "/admin/entries/save", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "entry_id": {entryID}, "type": {"note"},
		"title": {"Auto note"}, "slug": {"auto-note"}, "message": {"Add auto note"},
		"field.body": {"Body."}, "tags": {"web"}, "apply": {"1"},
	}, nil)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "notice=") {
		t.Fatalf("apply-when-ready save = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	changeID := strings.TrimPrefix(strings.SplitN(rec.Header().Get("Location"), "?", 2)[0], "/admin/changes/")
	page = uiCall(t, ts, "GET", "/admin/changes/"+changeID, session, csrf, nil, nil)
	if !strings.Contains(page.Body.String(), "applies when ready") {
		t.Fatal("change page does not show the recorded approval")
	}
	if err := ts.server.changes.Process(ctx, changeID); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.store.Entry(ctx, entryID); err != nil {
		t.Fatalf("apply-when-ready did not publish: %v", err)
	}
}

func TestUIDashboardWarnsAboutMissingCheckers(t *testing.T) {
	ts := seededUIServer(t)
	ctx := context.Background()
	actor := store.Actor{ID: "test", Name: "test"}
	if err := check.SaveDefinition(ctx, ts.store, check.Definition{
		Name: "ui-missing", Kind: check.KindCommand, Enabled: true, Required: true,
		Config: map[string]any{"command": "knowledgebase-test-no-such-checker", "format": "none"},
	}, actor); err != nil {
		t.Fatal(err)
	}
	if err := check.SaveSet(ctx, ts.store, check.Set{Name: "ui-missing-set", Stages: [][]string{{"ui-missing"}}}, actor); err != nil {
		t.Fatal(err)
	}
	session, csrf := uiLogin(t, ts, ts.admin)
	body := uiCall(t, ts, "GET", "/admin", session, csrf, nil, nil).Body.String()
	if !strings.Contains(body, "knowledgebase-test-no-such-checker is not installed") || !strings.Contains(body, "ui-missing") {
		t.Fatalf("missing checker warning absent: %s", body)
	}
}

func TestUILoginBodyIsCapped(t *testing.T) {
	ts := seededUIServer(t)
	body := "_ui=1&token=" + strings.Repeat("a", 128*1024)
	req := httptest.NewRequest("POST", "/admin/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized login = %d", rec.Code)
	}
}
