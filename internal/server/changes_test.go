package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/render"
	"github.com/astr4liteEx/knowledgebase/internal/seedstore"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func testChangeService(t *testing.T, ts *testServer) *change.Service {
	t.Helper()
	ctx := context.Background()
	if err := seedstore.Ensure(ctx, ts.store, store.Actor{ID: "test", Name: "test"}); err != nil {
		t.Fatal(err)
	}
	if err := ts.store.SetSetting(ctx, "checks.global_set", "none", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	service := change.NewService(ts.store, check.NewRunner(ts.store, render.New())).WithClock(func() time.Time { return testClock })
	ts.server.WithChanges(service)
	return service
}

func TestChangeAPI(t *testing.T) {
	ts := newTestServer(t)
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "existing", "Existing", "12345")
	service := testChangeService(t, ts)
	ctx := context.Background()
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5faw", "api-note", "API note", []string{"web"})
	body := map[string]any{
		"id": "chg_01arz3ndektsv4rrffq69g5fav", "message": "add api note",
		"ops": []any{map[string]any{"op": "add", "entry_id": entry.ID, "entry": entry}},
	}
	rec := ts.call(t, "POST", "/api/v1/changes", ts.client, body)
	if rec.Code != 201 {
		t.Fatalf("create change = %d: %s", rec.Code, rec.Body.String())
	}
	var created domain.Change
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Status != domain.ChangePending {
		t.Fatalf("status = %s", created.Status)
	}
	if err := service.Process(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	rec = ts.call(t, "GET", "/api/v1/changes/"+created.ID, ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("get change = %d: %s", rec.Code, rec.Body.String())
	}
	var detail api.ChangeDetailResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Change.Status != domain.ChangeReady {
		t.Fatalf("ready status = %s: %#v", detail.Change.Status, detail.Change.Checks)
	}
	rec = ts.call(t, "POST", "/api/v1/changes/"+created.ID+"/approve", ts.admin, map[string]any{"note": "ok"})
	if rec.Code != 200 {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := ts.store.Entry(ctx, entry.ID); err != nil {
		t.Fatalf("approved change did not publish: %v", err)
	}

	// Stale base at creation is 409 and writes nothing.
	stored, err := ts.store.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	after := *stored
	after.Title = "Changed"
	stale := map[string]any{
		"id": "chg_01arz3ndektsv4rrffq69g5faz", "message": "stale",
		"ops": []any{map[string]any{"op": "set", "entry_id": entry.ID, "base_rev": "sha256:bad", "entry": &after}},
	}
	rec = ts.call(t, "POST", "/api/v1/changes", ts.client, stale)
	if rec.Code != 409 {
		t.Fatalf("stale create = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := ts.store.Change(ctx, "chg_01arz3ndektsv4rrffq69g5faz"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stale change written: %v", err)
	}

	// Own change list.
	rec = ts.call(t, "GET", "/api/v1/changes", ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("list changes = %d", rec.Code)
	}
	var list api.ChangesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Changes) != 1 {
		t.Fatalf("changes = %#v", list.Changes)
	}
	if rec := ts.call(t, "GET", "/api/v1/changes", ts.admin, nil); rec.Code != 200 {
		t.Fatalf("admin list = %d", rec.Code)
	}
	if rec := ts.call(t, "GET", "/api/v1/checks", ts.admin, nil); rec.Code != 200 {
		t.Fatalf("checks = %d", rec.Code)
	}
	if rec := ts.call(t, "GET", "/api/v1/check-sets", ts.admin, nil); rec.Code != 200 {
		t.Fatalf("check sets = %d", rec.Code)
	}
	if rec := ts.call(t, "GET", "/api/v1/checks/required-tags", ts.admin, nil); rec.Code != 200 {
		t.Fatalf("check = %d", rec.Code)
	}
}

func TestChangeAPILargeNessusKeyList(t *testing.T) {
	ts := newTestServer(t)
	service := testChangeService(t, ts)
	ctx := context.Background()
	typ, err := ts.store.Type(ctx, "report-finding")
	if err != nil {
		t.Fatal(err)
	}
	typ.Checks.Set = "minimal"
	if _, err := ts.store.PutType(ctx, typ, typ.Rev, store.Actor{ID: "test", Name: "test"}); err != nil {
		t.Fatal(err)
	}
	values := make([]string, domain.MaxKeyValues+1)
	for i := range values {
		values[i] = fmt.Sprint(100000 + i)
	}
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: "kb_01arz3ndektsv4rrffq69g5fav", Type: "report-finding",
		Slug: "outdated-software", Title: "Outdated software",
		Content: map[string]any{"severity": "medium", "description": "Software is outdated.", "remediation": "Update the software."},
		Tags:    []string{"software"},
		Keys:    map[string][]string{"nessus.plugin_id": values[:domain.MaxKeyValues]},
	}
	body := map[string]any{
		"id": "chg_01arz3ndektsv4rrffq69g5fav", "message": "Add outdated software finding",
		"ops": []any{map[string]any{"op": "add", "entry_id": entry.ID, "entry": entry}},
	}
	rec := ts.call(t, "POST", "/api/v1/changes", ts.client, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create at limit = %d: %s", rec.Code, rec.Body.String())
	}
	if err := service.Process(ctx, body["id"].(string)); err != nil {
		t.Fatal(err)
	}
	rec = ts.call(t, "POST", "/api/v1/changes/"+body["id"].(string)+"/approve", ts.admin, map[string]any{"note": "ok"})
	if rec.Code != http.StatusOK {
		t.Fatalf("approve at limit = %d: %s", rec.Code, rec.Body.String())
	}
	stored, err := ts.store.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(stored.Keys["nessus.plugin_id"]); got != domain.MaxKeyValues {
		t.Fatalf("stored %d key values, want %d", got, domain.MaxKeyValues)
	}
	rec = ts.call(t, "POST", "/api/v1/lookup", ts.client, api.LookupRequest{
		Key: "nessus.plugin_id", Type: "report-finding",
		Values: []string{values[0], values[500], values[domain.MaxKeyValues-1]},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("lookup = %d: %s", rec.Code, rec.Body.String())
	}
	lookup := decode[api.LookupResponse](t, rec)
	for _, match := range lookup.Matches {
		if len(match.Entries) != 1 || match.Entries[0].ID != entry.ID {
			t.Fatalf("lookup %q did not find the entry", match.Value)
		}
	}
	if len(lookup.Matches) != 3 {
		t.Fatalf("lookup returned %d values", len(lookup.Matches))
	}

	// A change above the limit is refused at submission, before it can be
	// reviewed or forced, and does not write an entry.
	entry.ID = "kb_01arz3ndektsv4rrffq69g5faw"
	entry.Slug = "too-many-plugins"
	entry.Keys["nessus.plugin_id"] = values
	body["id"] = "chg_01arz3ndektsv4rrffq69g5faw"
	body["ops"] = []any{map[string]any{"op": "add", "entry_id": entry.ID, "entry": entry}}
	rec = ts.call(t, "POST", "/api/v1/changes", ts.admin, body)
	if rec.Code < 400 || !strings.Contains(rec.Body.String(), `"rule":"limit"`) {
		t.Fatalf("over-limit change = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := ts.store.Change(ctx, body["id"].(string)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("over-limit change was stored: %v", err)
	}
	if _, err := ts.store.Entry(ctx, entry.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("over-limit entry was stored: %v", err)
	}
}

func noteEntry(id, slug, title string, tags []string) *domain.Entry {
	return &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: id, Type: "note", Slug: slug, Title: title,
		Content: map[string]any{"body": "Body."}, Tags: tags,
	}
}

func TestChangeAPIRejectWithdraw(t *testing.T) {
	ts := newTestServer(t)
	service := testChangeService(t, ts)
	ctx := context.Background()
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "reject-note", "Reject note", []string{"web"})
	body := map[string]any{
		"id": "chg_01arz3ndektsv4rrffq69g5fav", "message": "add",
		"ops": []any{map[string]any{"op": "add", "entry_id": entry.ID, "entry": entry}},
	}
	rec := ts.call(t, "POST", "/api/v1/changes", ts.client, body)
	if rec.Code != 201 {
		t.Fatalf("create = %d", rec.Code)
	}
	if err := service.Process(ctx, "chg_01arz3ndektsv4rrffq69g5fav"); err != nil {
		t.Fatal(err)
	}
	rec = ts.call(t, "POST", "/api/v1/changes/chg_01arz3ndektsv4rrffq69g5fav/reject", ts.admin, map[string]any{"reason": "no"})
	if rec.Code != 200 {
		t.Fatalf("reject = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := ts.store.Entry(ctx, entry.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("rejected change published")
	}
	// Withdraw a second pending change.
	entry2 := noteEntry("kb_01arz3ndektsv4rrffq69g5faw", "withdraw-note", "Withdraw note", []string{"web"})
	body["id"] = "chg_01arz3ndektsv4rrffq69g5faw"
	body["ops"] = []any{map[string]any{"op": "add", "entry_id": entry2.ID, "entry": entry2}}
	rec = ts.call(t, "POST", "/api/v1/changes", ts.client, body)
	if rec.Code != 201 {
		t.Fatalf("create withdraw = %d", rec.Code)
	}
	rec = ts.call(t, "POST", "/api/v1/changes/chg_01arz3ndektsv4rrffq69g5faw/withdraw", ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("withdraw = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCheckAPICRUD(t *testing.T) {
	ts := newTestServer(t)
	if err := seedstore.Ensure(context.Background(), ts.store, store.Actor{ID: "test", Name: "test"}); err != nil {
		t.Fatal(err)
	}
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "check-target", "Check target", "12345")
	definition := check.Definition{Name: "extra-check", Title: "Extra", Kind: check.KindCommand, Enabled: true, Config: map[string]any{"command": "true", "format": "none"}}
	rec := ts.call(t, "POST", "/api/v1/checks", ts.admin, definition)
	if rec.Code != 201 {
		t.Fatalf("create check = %d: %s", rec.Code, rec.Body.String())
	}
	definition.Title = "Changed"
	rec = ts.call(t, "PUT", "/api/v1/checks/extra-check", ts.admin, definition)
	if rec.Code != 200 {
		t.Fatalf("update check = %d: %s", rec.Code, rec.Body.String())
	}
	set := check.Set{Name: "extra-set", Stages: [][]string{{"extra-check"}}}
	rec = ts.call(t, "POST", "/api/v1/check-sets", ts.admin, set)
	if rec.Code != 201 {
		t.Fatalf("create set = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := ts.call(t, "DELETE", "/api/v1/checks/extra-check", ts.admin, nil); rec.Code != 409 {
		t.Fatalf("delete used check = %d", rec.Code)
	}
	if rec := ts.call(t, "DELETE", "/api/v1/check-sets/extra-set", ts.admin, nil); rec.Code != 204 {
		t.Fatalf("delete set = %d", rec.Code)
	}
	if rec := ts.call(t, "DELETE", "/api/v1/checks/extra-check", ts.admin, nil); rec.Code != 204 {
		t.Fatalf("delete check = %d", rec.Code)
	}
	rec = ts.call(t, "POST", "/api/v1/checks/required-tags/test", ts.admin, map[string]any{"entry_id": "kb_01arz3ndektsv4rrffq69g5fav"})
	if rec.Code != 200 {
		t.Fatalf("test check = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRevisionSnapshotAPI(t *testing.T) {
	ts := newTestServer(t)
	ts.addEntry(t, "kb_01jd0000000000000000000020", "revisioned", "Revisioned", "12345")
	ctx := context.Background()
	before, err := ts.store.Entry(ctx, "revisioned")
	if err != nil {
		t.Fatal(err)
	}
	after := *before
	after.Content = map[string]any{
		"severity": "high", "description": "The second description.", "remediation": "The remediation.",
	}
	update := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: "chg_01jd0000000000000000000020", Author: domain.Author{ID: "tok_test", Name: "test"},
		Message: "Second", Status: domain.ChangePending,
		Ops: []domain.Op{{Op: domain.OpSet, EntryID: before.ID, BaseRev: before.Rev, Before: before, After: &after}},
	}
	if _, err := ts.store.Apply(ctx, update, store.ApplyOptions{Now: testClock}); err != nil {
		t.Fatal(err)
	}

	rec := ts.call(t, "GET", "/api/v1/entries/revisioned/history", ts.client, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("history = %d: %s", rec.Code, rec.Body.String())
	}
	var history api.HistoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &history); err != nil {
		t.Fatal(err)
	}
	if len(history.Revisions) != 2 {
		t.Fatalf("revisions = %v", history.Revisions)
	}
	first := history.Revisions[len(history.Revisions)-1].Rev

	rec = ts.call(t, "GET", "/api/v1/entries/revisioned/history/"+url.PathEscape(first), ts.client, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("revision = %d: %s", rec.Code, rec.Body.String())
	}
	var revision domain.Entry
	if err := json.Unmarshal(rec.Body.Bytes(), &revision); err != nil {
		t.Fatal(err)
	}
	if revision.Rev != first || revision.Content["description"] != "Revisioned description." {
		t.Fatalf("revision snapshot = %+v", revision)
	}
	// The current entry is the second revision, not this one.
	current, err := ts.store.Entry(ctx, "revisioned")
	if err != nil {
		t.Fatal(err)
	}
	if current.Rev == revision.Rev || current.Content["description"] != "The second description." {
		t.Fatalf("current entry = %+v", current)
	}

	for _, path := range []string{
		"/api/v1/entries/revisioned/history/sha256:nope",
		"/api/v1/entries/no-such-entry/history/" + url.PathEscape(first),
	} {
		if rec := ts.call(t, "GET", path, ts.client, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("%s = %d", path, rec.Code)
		}
	}
}
