package server

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/web"
)

func changeIDFrom(t *testing.T, location string) string {
	t.Helper()
	path := strings.SplitN(location, "?", 2)[0]
	if !strings.HasPrefix(path, "/admin/changes/chg_") {
		t.Fatalf("redirect %q is not a change page", location)
	}
	return strings.TrimPrefix(path, "/admin/changes/")
}

// TestUIAcceptanceTypeToPublishedEntry is build step 07's first acceptance
// item, entirely through the admin UI: log in, create a type, create an entry,
// submit it as a change, review the diff, approve it and see it published.
func TestUIAcceptanceTypeToPublishedEntry(t *testing.T) {
	ts := seededUIServer(t)
	ctx := context.Background()
	session, csrf := uiLogin(t, ts, ts.admin)
	rec := uiCall(t, ts, "POST", "/admin/types", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "_action": {"save"},
		"name": {"playbook"}, "title": {"Playbook"},
		"field_count":  {"2"},
		"field.0.name": {"steps"}, "field.0.label": {"Steps"}, "field.0.type": {"markdown"}, "field.0.required": {"1"},
		"field.1.name": {"risk"}, "field.1.type": {"enum"}, "field.1.values": {"low, high"},
		"checks.inherit": {"1"}, "checks.set": {"minimal"},
	}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create type = %d: %s", rec.Code, rec.Body.String())
	}
	picker := uiCall(t, ts, "GET", "/admin/entries/new", session, csrf, nil, nil)
	if !strings.Contains(picker.Body.String(), "/admin/entries/new?type=playbook") {
		t.Fatal("new type missing from the entry type picker")
	}
	editor := uiCall(t, ts, "GET", "/admin/entries/new?type=playbook", session, csrf, nil, nil)
	if editor.Code != 200 || !strings.Contains(editor.Body.String(), `name="field.steps"`) || !strings.Contains(editor.Body.String(), `<option value="high">`) {
		t.Fatalf("editor = %d", editor.Code)
	}
	form := formValues(t, editor.Body.String(), "entry-form")
	form.Set("_csrf", csrf.Value)
	form.Set("title", "Rotate a leaked token")
	form.Set("slug", "")
	form.Set("tags", "incident")
	form.Set("field.steps", "1. Revoke it.\r\n2. Issue a new one.\r\n")
	form.Set("field.risk", "high")
	form.Set("message", "Add the token rotation playbook")
	rec = uiCall(t, ts, "POST", "/admin/entries/save", session, csrf, form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("submit entry = %d: %s", rec.Code, rec.Body.String())
	}
	id := changeIDFrom(t, rec.Header().Get("Location"))
	if err := ts.server.changes.Process(ctx, id); err != nil {
		t.Fatal(err)
	}
	review := uiCall(t, ts, "GET", "/admin/review", session, csrf, nil, nil)
	if !strings.Contains(review.Body.String(), "/admin/changes/"+id) {
		t.Fatal("change missing from the review queue")
	}
	detail := uiCall(t, ts, "GET", "/admin/changes/"+id, session, csrf, nil, nil).Body.String()
	for _, want := range []string{"content.steps", "1. Revoke it.", "Rotate a leaked token", "Approve and apply", "Rendered preview"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("change page lacks %q", want)
		}
	}
	rec = uiCall(t, ts, "POST", "/admin/changes/"+id+"/approve", session, csrf, url.Values{"_csrf": {csrf.Value}, "_ui": {"1"}, "note": {"Clear steps"}}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	page := uiCall(t, ts, "GET", "/admin/entries/rotate-a-leaked-token", session, csrf, nil, nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), "<li>Revoke it.</li>") {
		t.Fatalf("published entry = %d: %s", page.Code, page.Body.String())
	}
	entry, err := ts.store.Entry(ctx, "rotate-a-leaked-token")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Content["steps"] != "1. Revoke it.\n2. Issue a new one.\n" {
		t.Fatalf("stored steps = %q", entry.Content["steps"])
	}
	if log := uiCall(t, ts, "GET", "/admin/changelog", session, csrf, nil, nil); !strings.Contains(log.Body.String(), "Add the token rotation playbook") {
		t.Fatal("changelog lacks the change")
	}
}

func TestUILargeNessusKeyList(t *testing.T) {
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	values := make([]string, 500)
	for i := range values {
		values[i] = fmt.Sprint(100000 + i)
	}
	rec := uiCall(t, ts, "POST", "/admin/entries/save", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "type": {"report-finding"},
		"title": {"Outdated software"}, "slug": {"outdated-software"},
		"field.severity": {"medium"}, "field.description": {"Software is outdated."},
		"field.remediation": {"Update the software."}, "key.nessus.plugin_id": {strings.Join(values, ", ")},
	}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("submit finding = %d: %s", rec.Code, rec.Body.String())
	}
	change, err := ts.store.Change(context.Background(), changeIDFrom(t, rec.Header().Get("Location")))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(change.Ops[0].After.Keys["nessus.plugin_id"]); got != len(values) {
		t.Fatalf("change retained %d key values, want %d", got, len(values))
	}
	page := uiCall(t, ts, "GET", "/admin/settings", session, csrf, nil, nil)
	if !strings.Contains(page.Body.String(), "10000 per key, 200 characters each") {
		t.Fatal("settings do not show the key value limit")
	}
}

// A warning-level problem is shown but does not prevent approval.
func TestUIWarningDoesNotBlock(t *testing.T) {
	ts := seededUIServer(t)
	ctx := context.Background()
	actor := store.Actor{ID: "test", Name: "test"}
	if err := check.SaveSet(ctx, ts.store, check.Set{Name: "warn-only", Stages: [][]string{{"title-unique"}}}, actor); err != nil {
		t.Fatal(err)
	}
	typ, err := ts.store.Type(ctx, "note")
	if err != nil {
		t.Fatal(err)
	}
	typ.Checks.Set = "warn-only"
	if _, err := ts.store.PutType(ctx, typ, typ.Rev, actor); err != nil {
		t.Fatal(err)
	}
	author := domain.Author{ID: "tok_other", Name: "other"}
	first := uiNoteChange(t, ts, "chg_01arz3ndektsv4rrffq69g5fav", "kb_01arz3ndektsv4rrffq69g5fav", "same-one", author)
	if err := ts.server.changes.Process(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.server.changes.Approve(ctx, first.ID, domain.Author{ID: "tok_admin", Name: "admin"}, ""); err != nil {
		t.Fatal(err)
	}
	// Same title as the published note: title-unique warns.
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: "kb_01arz3ndektsv4rrffq69g5faw", Type: "note", Slug: "same-two", Title: "Note same-one",
		Content: map[string]any{"body": "Body."}, Tags: []string{"web"},
	}
	second := uiNoteChange(t, ts, "chg_01arz3ndektsv4rrffq69g5faw", "kb_01arz3ndektsv4rrffq69g5faw", "same-two", author)
	c, _ := ts.server.changes.Get(ctx, second.ID)
	c.Ops[0].After = entry
	if err := ts.store.SaveChange(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := ts.server.changes.Process(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	session, csrf := uiLogin(t, ts, ts.admin)
	page := uiCall(t, ts, "GET", "/admin/changes/"+second.ID, session, csrf, nil, nil).Body.String()
	if !strings.Contains(page, "status-warned") || !strings.Contains(page, "is used by 2 entries") || !strings.Contains(page, "Approve and apply") {
		t.Fatalf("warned change page: %s", page)
	}
}

func TestUIReviewerRejects(t *testing.T) {
	ts := seededUIServer(t)
	ctx := context.Background()
	created := uiNoteChange(t, ts, "chg_01arz3ndektsv4rrffq69g5fav", "kb_01arz3ndektsv4rrffq69g5fav", "rejected-note", domain.Author{ID: "tok_other", Name: "other"})
	if err := ts.server.changes.Process(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	plain, _, err := ts.store.CreateToken(ctx, "reviewer", "custom", []string{store.ScopeReview}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	session, csrf := uiLogin(t, ts, plain)
	if rec := uiCall(t, ts, "POST", "/admin/changes/"+created.ID+"/reject", session, csrf, url.Values{"_csrf": {csrf.Value}, "_ui": {"1"}, "reason": {""}}, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reject without reason = %d", rec.Code)
	}
	rec := uiCall(t, ts, "POST", "/admin/changes/"+created.ID+"/reject", session, csrf, url.Values{"_csrf": {csrf.Value}, "_ui": {"1"}, "reason": {"Duplicate of an existing note"}}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("reject = %d: %s", rec.Code, rec.Body.String())
	}
	got, _ := ts.server.changes.Get(ctx, created.ID)
	if got.Status != domain.ChangeRejected || got.ReviewNote != "Duplicate of an existing note" {
		t.Fatalf("rejected change = %s %q", got.Status, got.ReviewNote)
	}
	if _, err := ts.store.Entry(ctx, "rejected-note"); err == nil {
		t.Fatal("a rejected change published")
	}
}

// Search, filters and pagination are plain GET forms and links.
func TestUIEntriesWorkWithoutJavaScript(t *testing.T) {
	ts := seededUIServer(t)
	for i := 0; i < 30; i++ {
		id, err := domain.NewEntryID()
		if err != nil {
			t.Fatal(err)
		}
		ts.addEntry(t, id, fmt.Sprintf("finding-%02d", i), fmt.Sprintf("Finding %02d", i), fmt.Sprintf("%d", 10000+i))
	}
	session, csrf := uiLogin(t, ts, ts.admin)
	first := uiCall(t, ts, "GET", "/admin/entries?sort=title", session, csrf, nil, nil).Body.String()
	if !strings.Contains(first, "30 matching entries") || !strings.Contains(first, "offset=25") || strings.Contains(first, "finding-29") {
		t.Fatalf("first page: %s", first)
	}
	second := uiCall(t, ts, "GET", "/admin/entries?sort=title&offset=25", session, csrf, nil, nil).Body.String()
	if !strings.Contains(second, "page 2") || !strings.Contains(second, "finding-29") || strings.Contains(second, "finding-00") {
		t.Fatalf("second page: %s", second)
	}
	search := uiCall(t, ts, "GET", "/admin/entries?q="+url.QueryEscape("Finding 07"), session, csrf, nil, nil).Body.String()
	if !strings.Contains(search, "<!doctype html>") || !strings.Contains(search, "finding-07") || strings.Contains(search, "finding-08") {
		t.Fatalf("plain search: %s", search)
	}
	filtered := uiCall(t, ts, "GET", "/admin/entries?type=note", session, csrf, nil, nil).Body.String()
	if !strings.Contains(filtered, "No entries match") {
		t.Fatal("type filter did not apply")
	}
	byKey := uiCall(t, ts, "GET", "/admin/entries?key=nessus.plugin_id&value=10012", session, csrf, nil, nil).Body.String()
	if !strings.Contains(byKey, "finding-12") || strings.Contains(byKey, "finding-13") {
		t.Fatal("key filter did not apply")
	}
	tagged := uiCall(t, ts, "GET", "/admin/entries?tag=web", session, csrf, nil, nil).Body.String()
	if !strings.Contains(tagged, "30 matching entries") {
		t.Fatal("tag filter lost entries")
	}
}

// Every unsafe form in the templates carries the CSRF token; the login form
// is the only exception, as it creates the session.
func TestUIFormsCarryCSRF(t *testing.T) {
	formRe := regexp.MustCompile(`(?s)<form\b([^>]*)>(.*?)</form>`)
	err := fs.WalkDir(web.Files, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := web.Files.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range formRe.FindAllStringSubmatch(string(data), -1) {
			if !strings.Contains(m[1], `method="post"`) || strings.Contains(m[1], `action="/admin/login"`) {
				continue
			}
			if !strings.Contains(m[2], `name="_csrf"`) {
				t.Errorf("%s: form %s has no CSRF token", path, strings.TrimSpace(m[1]))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Editing a key revalidates the entries that carry it; a pattern that would
// invalidate one is refused and nothing changes.
func TestUIKeyPatternRevalidatesEntries(t *testing.T) {
	ts := seededUIServer(t)
	ctx := context.Background()
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "numeric-plugin", "Numeric plugin", "12345")
	before, err := ts.store.Key(ctx, "nessus.plugin_id")
	if err != nil {
		t.Fatal(err)
	}
	session, csrf := uiLogin(t, ts, ts.admin)
	page := uiCall(t, ts, "GET", "/admin/keys/nessus.plugin_id", session, csrf, nil, nil).Body.String()
	if !strings.Contains(page, "1 entries carry this key") || !strings.Contains(page, `aria-disabled="true">Delete key`) {
		t.Fatalf("key page lacks usage or the delete guard: %s", page)
	}
	form := formValues(t, page, "key-form")
	form.Set("_csrf", csrf.Value)
	form.Set("pattern", "^[a-z]+$")
	rec := uiCall(t, ts, "POST", "/admin/keys/nessus.plugin_id", session, csrf, form, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "does not match") {
		t.Fatalf("breaking pattern = %d: %s", rec.Code, rec.Body.String())
	}
	after, _ := ts.store.Key(ctx, "nessus.plugin_id")
	if after.Rev != before.Rev {
		t.Fatal("a refused key edit changed the key")
	}
	form.Set("pattern", "^[0-9]+$")
	if rec := uiCall(t, ts, "POST", "/admin/keys/nessus.plugin_id", session, csrf, form, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("compatible pattern = %d: %s", rec.Code, rec.Body.String())
	}
}
