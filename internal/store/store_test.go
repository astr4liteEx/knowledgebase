package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/seed"
)

var storeFixed = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func testStore(t testing.TB) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	s.WithClock(func() time.Time { return storeFixed })
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func seedStore(t testing.TB) *Store {
	t.Helper()
	s := testStore(t)
	keys, err := seed.Keys()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if _, err := s.PutKey(context.Background(), key, "", Actor{ID: "test", Name: "test"}); err != nil {
			t.Fatalf("put key %s: %v", key.Name, err)
		}
	}
	types, err := seed.Types()
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range types {
		if _, err := s.PutType(context.Background(), typ, "", Actor{ID: "test", Name: "test"}); err != nil {
			t.Fatalf("put type %s: %v", typ.Name, err)
		}
	}
	return s
}

func testEntry(id, slug, title string) *domain.Entry {
	return &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: id, Type: "report-finding", Slug: slug, Title: title,
		Summary: "A test entry.",
		Content: map[string]any{
			"severity": "high", "description": "Description.",
			"remediation": "Remediation.",
		},
		Tags: []string{"web", "xss"},
		Keys: map[string][]string{"nessus.plugin_id": {"12345"}, "cve": {"CVE-2024-1234"}},
	}
}

func testChange(id string, ops ...domain.Op) *domain.Change {
	return &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: id, Author: domain.Author{ID: "tok_test", Name: "tester"},
		Message: "Test change", Status: domain.ChangePending, Ops: ops,
		CreatedAt: storeFixed.Format(time.RFC3339), UpdatedAt: storeFixed.Format(time.RFC3339),
	}
}

func addOp(entry *domain.Entry) domain.Op {
	return domain.Op{Op: domain.OpAdd, EntryID: entry.ID, After: entry}
}

func setOp(before, after *domain.Entry) domain.Op {
	return domain.Op{Op: domain.OpSet, EntryID: before.ID, BaseRev: before.Rev, Before: before, After: after}
}

func removeOp(before *domain.Entry) domain.Op {
	return domain.Op{Op: domain.OpRemove, EntryID: before.ID, BaseRev: before.Rev, Before: before}
}

const (
	testEntryID  = "kb_01arz3ndektsv4rrffq69g5fav"
	testEntry2ID = "kb_01arz3ndektsv4rrffq69g5faw"
	testChangeID = "chg_01arz3ndektsv4rrffq69g5fav"
)

func TestOpenMigrateAndHealth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "knowledgebase.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("database mode = %v, %v", info, err)
	}
	var journal string
	var foreignKeys, syncMode, busy int
	if err := s.read.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil {
		t.Fatal(err)
	}
	if err := s.read.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if err := s.read.QueryRow("PRAGMA synchronous").Scan(&syncMode); err != nil {
		t.Fatal(err)
	}
	if err := s.read.QueryRow("PRAGMA busy_timeout").Scan(&busy); err != nil {
		t.Fatal(err)
	}
	if strings.ToLower(journal) != "wal" || foreignKeys != 1 || syncMode != 1 || busy < 1000 {
		t.Fatalf("pragmas journal=%q foreign_keys=%d synchronous=%d busy=%d", journal, foreignKeys, syncMode, busy)
	}
	if _, err := s.Cursor(context.Background()); err != nil {
		t.Fatal(err)
	}
	// FTS5 is expected in modernc/sqlite; either branch must be reported.
	if s.FTS() {
		if got := s.Capabilities()["fts5"]; !got {
			t.Fatal("FTS capability not reported")
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestApplyAddSetRemove(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	entry := testEntry(testEntryID, "reflected-xss", "Reflected XSS")
	res, err := s.Apply(ctx, testChange(testChangeID, addOp(entry)), ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Sequence == 0 {
		t.Fatal("apply did not allocate a sequence")
	}
	got, err := s.Entry(ctx, testEntryID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != entry.Title || got.Status != domain.StatusPublished || got.Rev == "" {
		t.Fatalf("stored entry = %#v", got)
	}
	if got.CreatedAt == "" || got.UpdatedAt == "" {
		t.Fatal("timestamps not set")
	}
	history, err := s.History(ctx, testEntryID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].ChangeID != testChangeID {
		t.Fatalf("history = %#v", history)
	}

	// Set title.
	after := *got
	after.Title = "Reflected XSS, revised"
	after.Rev = got.Rev
	after.Status = domain.StatusPublished
	setChange := testChange("chg_01arz3ndektsv4rrffq69g5faw", setOp(got, &after))
	res2, err := s.Apply(ctx, setChange, ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Sequence <= res.Sequence {
		t.Fatalf("sequence did not advance: %d -> %d", res.Sequence, res2.Sequence)
	}
	got2, err := s.Entry(ctx, testEntryID)
	if err != nil {
		t.Fatal(err)
	}
	if got2.Title != after.Title || got2.Rev == got.Rev {
		t.Fatalf("set did not change entry: %#v", got2)
	}
	if got2.CreatedAt != got.CreatedAt {
		t.Fatal("created_at changed on set")
	}

	// Remove.
	removeChange := testChange("chg_01arz3ndektsv4rrffq69g5fax", removeOp(got2))
	if _, err := s.Apply(ctx, removeChange, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Entry(ctx, testEntryID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed entry still readable: %v", err)
	}
	tombstone, err := s.EntryAny(ctx, testEntryID)
	if err != nil {
		t.Fatal(err)
	}
	if tombstone.Status != domain.StatusDeleted {
		t.Fatalf("tombstone status = %q", tombstone.Status)
	}
	history, err = s.History(ctx, testEntryID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 3 {
		t.Fatalf("history after remove = %d, want 3", len(history))
	}
	if len(tombstone.Tags) != 0 || len(tombstone.Keys) != 0 {
		t.Fatal("tombstone kept tags or keys")
	}
}

func TestApplyIsAtomicOnFailure(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	first := testEntry(testEntryID, "reflected-xss", "Original")
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(first)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	cursor, err := s.Cursor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.Entry(ctx, testEntryID)
	if err != nil {
		t.Fatal(err)
	}
	after := *stored
	after.Title = "Changed"
	after.Rev = stored.Rev
	second := testEntry(testEntry2ID, "second-entry", "Second")
	var hookCalls int
	s.applyHook = func(index int) error {
		hookCalls++
		if index == 1 {
			return errors.New("injected apply failure")
		}
		return nil
	}
	change := testChange("chg_01arz3ndektsv4rrffq69g5faw", setOp(stored, &after), addOp(second))
	if _, err := s.Apply(ctx, change, ApplyOptions{}); err == nil {
		t.Fatal("injected failure did not return an error")
	}
	s.applyHook = nil
	if hookCalls < 2 {
		t.Fatalf("hook called %d times", hookCalls)
	}
	got, err := s.Entry(ctx, testEntryID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != stored.Title {
		t.Fatalf("partial set survived: %q", got.Title)
	}
	if _, err := s.Entry(ctx, testEntry2ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("partial add survived: %v", err)
	}
	nowCursor, err := s.Cursor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if nowCursor != cursor {
		t.Fatalf("cursor changed on rollback: %d -> %d", cursor, nowCursor)
	}
	if _, err := s.Change(ctx, change.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rolled-back change is stored: %v", err)
	}
}

func TestApplyStaleBase(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	entry := testEntry(testEntryID, "reflected-xss", "Original")
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(entry)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	stored, err := s.Entry(ctx, testEntryID)
	if err != nil {
		t.Fatal(err)
	}
	after := *stored
	after.Title = "Changed"
	after.Rev = stored.Rev
	change := testChange("chg_01arz3ndektsv4rrffq69g5faw", setOp(stored, &after))
	change.Ops[0].BaseRev = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	_, err = s.Apply(ctx, change, ApplyOptions{})
	if !errors.Is(err, ErrStale) {
		t.Fatalf("stale apply error = %v", err)
	}
	got, err := s.Entry(ctx, testEntryID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != stored.Title {
		t.Fatalf("stale apply changed entry: %q", got.Title)
	}
}

func TestEntryListFiltersLookupAndTags(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	a := testEntry(testEntryID, "reflected-xss", "Reflected XSS")
	b := testEntry(testEntry2ID, "smb-signing", "SMB signing")
	b.Tags = []string{"smb"}
	b.Keys = map[string][]string{"nessus.plugin_id": {"67890"}, "cve": {"CVE-2024-5678"}}
	b.Content["description"] = "SMB signing is not required."
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(a), addOp(b)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	page, err := s.ListEntries(ctx, EntryFilter{Type: "report-finding"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Entries) != 2 {
		t.Fatalf("list = %#v", page)
	}
	page, err = s.ListEntries(ctx, EntryFilter{Tags: []string{"smb"}})
	if err != nil || page.Total != 1 || page.Entries[0].ID != testEntry2ID {
		t.Fatalf("tag filter = %#v, %v", page, err)
	}
	page, err = s.ListEntries(ctx, EntryFilter{AllTags: []string{"web", "xss"}})
	if err != nil || page.Total != 1 || page.Entries[0].ID != testEntryID {
		t.Fatalf("all-tags filter = %#v, %v", page, err)
	}
	page, err = s.ListEntries(ctx, EntryFilter{KeyName: "nessus.plugin_id", KeyValue: "67890"})
	if err != nil || page.Total != 1 || page.Entries[0].ID != testEntry2ID {
		t.Fatalf("key filter = %#v, %v", page, err)
	}
	page, err = s.ListEntries(ctx, EntryFilter{Query: "SMB"})
	if err != nil || page.Total != 1 || page.Entries[0].ID != testEntry2ID {
		t.Fatalf("query filter = %#v, %v (fts=%v)", page, err, s.FTS())
	}
	page, err = s.ListEntries(ctx, EntryFilter{Limit: 1, Offset: 1})
	if err != nil || page.Total != 2 || len(page.Entries) != 1 {
		t.Fatalf("pagination = %#v, %v", page, err)
	}
	tags, err := s.TagCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 3 {
		t.Fatalf("tag counts = %#v", tags)
	}
	matches, err := s.Lookup(ctx, "nessus.plugin_id", []string{"67890", "nope"}, "report-finding")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 2 || len(matches[0].Entries) != 1 || len(matches[1].Entries) != 0 {
		t.Fatalf("lookup = %#v", matches)
	}
}

func TestSyncFullDeltaAndTombstone(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	full, err := s.Sync(ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Types) != 4 || len(full.Keys) != 6 {
		t.Fatalf("full sync types=%d keys=%d", len(full.Types), len(full.Keys))
	}
	since := full.Cursor
	entry := testEntry(testEntryID, "reflected-xss", "Reflected XSS")
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(entry)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	delta, err := s.Sync(ctx, since, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(delta.Entries) != 1 || delta.Entries[0].Entry.ID != testEntryID {
		t.Fatalf("delta entries = %#v", delta.Entries)
	}
	if delta.Cursor <= since || delta.More {
		t.Fatalf("delta cursor=%d since=%d more=%v", delta.Cursor, since, delta.More)
	}
	stored, err := s.Entry(ctx, testEntryID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, testChange("chg_01arz3ndektsv4rrffq69g5faw", removeOp(stored)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	removed, err := s.Sync(ctx, delta.Cursor, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed.Deleted) != 1 || removed.Deleted[0].ID != testEntryID {
		t.Fatalf("tombstone delta = %#v", removed.Deleted)
	}
	// A small batch must report more and still move the cursor. Add a second
	// entry so the delta contains more than one sequence.
	second := testEntry(testEntry2ID, "second-entry", "Second")
	if _, err := s.Apply(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fb0", addOp(second)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	page, err := s.Sync(ctx, since, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !page.More || page.Cursor <= since {
		t.Fatalf("small batch cursor=%d more=%v", page.Cursor, page.More)
	}
}

// TestSyncEndsAtTheStoreCursor: a full snapshot leaves tombstones out, yet
// its last batch ends at the store's cursor, so the next delta does not send
// the removal again.
func TestSyncEndsAtTheStoreCursor(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(testEntry(testEntryID, "first-entry", "First"))), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	stored, err := s.Entry(ctx, testEntryID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, testChange("chg_01arz3ndektsv4rrffq69g5faw", removeOp(stored)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	current, err := s.Cursor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	full, err := s.Sync(ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if full.More || full.Cursor != current || len(full.Deleted) != 0 || len(full.Entries) != 0 {
		t.Fatalf("full snapshot: cursor %d (store %d), more %v, %d entries, %d tombstones",
			full.Cursor, current, full.More, len(full.Entries), len(full.Deleted))
	}
	delta, err := s.Sync(ctx, full.Cursor, 1000)
	if err != nil || delta.Cursor != current || len(delta.Deleted)+len(delta.Entries)+len(delta.Types)+len(delta.Keys) != 0 {
		t.Fatalf("delta after the snapshot = %+v %v", delta, err)
	}
}

func TestChangelog(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	a := testEntry(testEntryID, "first-entry", "First")
	b := testEntry(testEntry2ID, "second-entry", "Second")
	res, err := s.Apply(ctx, testChange(testChangeID, addOp(a), addOp(b)), ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.Changelog(ctx, ChangelogFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("changelog rows = %d", len(rows))
	}
	rows, err = s.Changelog(ctx, ChangelogFilter{SinceSeq: res.Sequence, Limit: 10})
	if err != nil || len(rows) != 2 {
		t.Fatalf("changelog since seq = %#v, %v", rows, err)
	}
	rows, err = s.Changelog(ctx, ChangelogFilter{SinceSeq: res.Sequence + 1, Limit: 10})
	if err != nil || len(rows) != 0 {
		t.Fatalf("changelog after seq = %#v, %v", rows, err)
	}
	// The time bounds are inclusive; entry matches an ID or a slug.
	when := rows0Time(t, s)
	for _, tc := range []struct {
		name   string
		filter ChangelogFilter
		want   int
	}{
		{"since the time", ChangelogFilter{SinceTime: when}, 2},
		{"until the time", ChangelogFilter{UntilTime: when}, 2},
		{"after the time", ChangelogFilter{SinceTime: "2999-01-01T00:00:00Z"}, 0},
		{"before the time", ChangelogFilter{UntilTime: "2000-01-01T00:00:00Z"}, 0},
		{"entry by id", ChangelogFilter{Entry: testEntryID}, 1},
		{"entry by slug", ChangelogFilter{Entry: "second-entry"}, 1},
		{"type", ChangelogFilter{Type: a.Type}, 2},
		{"other type", ChangelogFilter{Type: "no-such-type"}, 0},
		{"limit", ChangelogFilter{Limit: 1}, 1},
	} {
		rows, err := s.Changelog(ctx, tc.filter)
		if err != nil || len(rows) != tc.want {
			t.Errorf("%s: %d rows (%v), want %d", tc.name, len(rows), err, tc.want)
		}
	}
}

// rows0Time is the time of the newest changelog row.
func rows0Time(t *testing.T, s *Store) string {
	t.Helper()
	rows, err := s.Changelog(context.Background(), ChangelogFilter{Limit: 1})
	if err != nil || len(rows) != 1 {
		t.Fatalf("newest row = %v %v", rows, err)
	}
	return rows[0].Time
}

func TestSettingsAndAudit(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	if err := s.SetSetting(ctx, "site_name", "knowledgebase", Actor{ID: "admin", Name: "Admin"}); err != nil {
		t.Fatal(err)
	}
	value, ok, err := s.Setting(ctx, "site_name")
	if err != nil || !ok || value != "knowledgebase" {
		t.Fatalf("setting = %q %v %v", value, ok, err)
	}
	settings, err := s.Settings(ctx)
	if err != nil || settings["site_name"] != "knowledgebase" {
		t.Fatalf("settings = %#v %v", settings, err)
	}
	audit, err := s.AuditList(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range audit {
		if entry.Action == "setting.set" {
			found = true
		}
	}
	if !found {
		t.Fatal("setting change not audited")
	}
}
