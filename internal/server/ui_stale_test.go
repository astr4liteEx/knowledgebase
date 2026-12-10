package server

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// An editor opened before another edit landed keeps its text and is refused
// as stale: live updates warn, they never overwrite or accept the draft.
func TestUIStaleEditorKeepsTextAndIsRefused(t *testing.T) {
	ts := seededUIServer(t)
	addNote(t, ts, "kb_01jd0000000000000000000010", "stale-note", "Stale note", "A note.")
	session, csrf := uiLogin(t, ts, ts.admin)
	entry, err := ts.store.Entry(context.Background(), "kb_01jd0000000000000000000010")
	if err != nil {
		t.Fatal(err)
	}
	// The page hands the editor the revision it read.
	page := uiCall(t, ts, "GET", "/admin/entries/"+entry.ID+"/edit", session, csrf, nil, nil)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `name="base_rev" value="`+entry.Rev+`"`) {
		t.Fatalf("editor = %d, base revision missing", page.Code)
	}

	// Another author edits the entry while the draft is open.
	after := *entry
	after.Title = "Stale note, edited elsewhere"
	applyEntry(t, ts, "chg_01jd0000000000000000000011",
		domain.Op{Op: domain.OpSet, EntryID: entry.ID, BaseRev: entry.Rev, Before: entry, After: &after})

	form := url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"},
		"entry_id": {entry.ID}, "type": {"note"}, "base_rev": {entry.Rev},
		"title": {"My unsaved draft"}, "slug": {entry.Slug}, "summary": {"A draft."},
		"tags": {"web"}, "message": {"Edit the stale note"},
		"field.body": {"Draft text that must not be lost."},
	}
	rec := uiCall(t, ts, "POST", "/admin/entries/save", session, csrf, form, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("stale save = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "My unsaved draft") || !strings.Contains(body, "Draft text that must not be lost.") {
		t.Fatal("the stale editor response lost the draft")
	}
	if !strings.Contains(body, "base_rev") {
		t.Fatal("the stale editor response does not report the changed revision")
	}
	// Nothing was stored.
	stored, err := ts.store.Entry(context.Background(), entry.ID)
	if err != nil || stored.Title != "Stale note, edited elsewhere" {
		t.Fatalf("stale draft was stored: %#v, %v", stored, err)
	}
	changes, err := ts.store.ListChanges(context.Background(), store.ChangeFilter{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if c.Message == "Edit the stale note" {
			t.Fatalf("a stale change was stored: %#v", c)
		}
	}
}
