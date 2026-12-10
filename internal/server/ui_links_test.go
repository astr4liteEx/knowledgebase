package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// An entry page lists outgoing links by the target's slug and title, and the
// target lists the link as incoming.
func TestUIEntryShowsLinks(t *testing.T) {
	ts := seededUIServer(t)
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fa1", "target-finding", "Target finding", "12345")
	source := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: "kb_01arz3ndektsv4rrffq69g5fa2", Type: "note", Slug: "linking-note", Title: "Linking note",
		Content: map[string]any{"body": "Body."},
		Links:   []domain.Link{{Relation: "related", Target: "kb_01arz3ndektsv4rrffq69g5fa1"}},
	}
	change := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: "chg_01arz3ndektsv4rrffq69g5fa2", Author: domain.Author{ID: "tok_test", Name: "tester"},
		Message: "add linking-note", Status: domain.ChangePending,
		Ops: []domain.Op{{Op: domain.OpAdd, EntryID: source.ID, After: source}},
	}
	if _, err := ts.store.Apply(context.Background(), change, store.ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	session, csrf := uiLogin(t, ts, ts.admin)

	page := uiCall(t, ts, "GET", "/admin/entries/linking-note", session, csrf, nil, nil)
	if page.Code != http.StatusOK {
		t.Fatalf("source entry page = %d", page.Code)
	}
	if body := page.Body.String(); !strings.Contains(body, `<a href="/admin/entries/target-finding">Target finding</a>`) {
		t.Fatal("source entry page does not link to the target by slug and title")
	}
	page = uiCall(t, ts, "GET", "/admin/entries/target-finding", session, csrf, nil, nil)
	if page.Code != http.StatusOK {
		t.Fatalf("target entry page = %d", page.Code)
	}
	if body := page.Body.String(); !strings.Contains(body, `<a href="/admin/entries/linking-note">Linking note</a>`) {
		t.Fatal("target entry page does not list the incoming link")
	}
}
