package cache

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

const (
	serverA = "https://kb.example.test"
	serverB = "https://other.example.test"
)

var ctx = context.Background()

func newCache(t *testing.T) *Cache {
	t.Helper()
	c, err := Open(filepath.Join(t.TempDir(), "knowledgebase", "cache.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// id is a valid entry ID ending in n.
func id(n int) string { return fmt.Sprintf("kb_01jd%022d", n) }

func entry(n int, typ, slug, title string, tags []string, keys map[string][]string, updated string) *domain.Entry {
	return &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: id(n), Type: typ, Slug: slug, Title: title, Summary: title + " summary.",
		Content: map[string]any{"body": "Body of " + title}, Tags: tags, Keys: keys,
		Links: []domain.Link{}, Rev: fmt.Sprintf("sha256:%d-%s", n, updated),
		CreatedAt: "2026-11-01T00:00:00Z", UpdatedAt: updated, Status: domain.StatusPublished,
	}
}

func typeRec(name, title string, seq int64) api.SyncType {
	return api.SyncType{Record: &domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion, Name: name, Title: title,
		Rev: "sha256:" + name, UpdatedAt: "2026-11-01T00:00:00Z",
		Renderers: map[string]domain.Renderer{"navi": {Template: "x"}},
		Emits:     []domain.Emit{{Name: "finding", Kind: "finding", Template: "{}"}},
	}, UpdatedSeq: seq}
}

func keyRec(name string, seq int64) api.SyncKey {
	return api.SyncKey{Record: &domain.KeyDef{
		Kind: domain.KindKey, SchemaVersion: domain.SchemaVersion, Name: name, Rev: "sha256:" + name,
	}, UpdatedSeq: seq}
}

// fixture is a small published world over two types.
func fixture() []*domain.Entry {
	return []*domain.Entry{
		entry(1, "report-finding", "reflected-xss", "Reflected cross-site scripting", []string{"web", "xss"},
			map[string][]string{"cve": {"CVE-2024-0001"}, "nessus.plugin_id": {"11219"}}, "2026-11-28T12:00:00Z"),
		entry(2, "report-finding", "smb-signing", "SMB signing not required", []string{"windows", "smb"},
			map[string][]string{"nessus.plugin_id": {"57608"}}, "2026-11-27T08:00:00Z"),
		entry(3, "command", "git-branch-show", "show the current branch", []string{"git"},
			map[string][]string{}, "2026-11-26T09:00:00Z"),
		entry(4, "command", "git-log-graph", "Show the log as a graph", []string{"git", "web"},
			map[string][]string{}, "2026-11-28T12:00:00Z"),
	}
}

func syncFixture(t *testing.T, c *Cache) {
	t.Helper()
	batch := &api.SyncResponse{Cursor: 10,
		Types: []api.SyncType{typeRec("command", "Command", 1), typeRec("report-finding", "Report finding", 2)},
		Keys:  []api.SyncKey{keyRec("cve", 3), keyRec("nessus.plugin_id", 4)},
	}
	for i, e := range fixture() {
		batch.Entries = append(batch.Entries, api.SyncEntry{Record: e, UpdatedSeq: int64(5 + i)})
	}
	counts, err := c.ApplyBatch(ctx, serverA, 0, batch, false)
	if err != nil {
		t.Fatal(err)
	}
	if counts != (Counts{Types: 2, Keys: 2, Entries: 4}) {
		t.Fatalf("counts = %+v", counts)
	}
}

func TestOpenCreatesAPrivateFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data", "knowledgebase")
	path := filepath.Join(dir, "cache.sqlite")
	if _, err := OpenExisting(path); !errors.Is(err, ErrNoCache) {
		t.Fatalf("open missing = %v", err)
	}
	if _, err := OpenReadOnly(path, time.Second); !errors.Is(err, ErrNoCache) {
		t.Fatalf("read-only missing = %v", err)
	}
	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	for p, want := range map[string]os.FileMode{path: 0o600, dir: 0o700} {
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s mode = %v %v, want %v", p, info.Mode().Perm(), err, want)
		}
	}
	// A cache readable by others is tightened.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	c, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode after reopen = %v", info.Mode().Perm())
	}
	ro, err := OpenReadOnly(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if err := ro.FinishSync(ctx, time.Now()); err == nil {
		t.Fatal("a read-only cache wrote")
	}
}

func TestCorruptAndNewerCachesAreRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.sqlite")
	if err := os.WriteFile(path, []byte(strings.Repeat("not a database ", 400)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("garbage = %v", err)
	}
	// A WAL left beside it moves with it, so the new cache never reads it.
	if err := os.WriteFile(path+"-wal", []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	aside, err := MoveAside(path, time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC))
	if err != nil || aside != path+".corrupt-20261130T090000Z" {
		t.Fatalf("moved to %q %v", aside, err)
	}
	if _, err := os.Stat(aside + "-wal"); err != nil {
		t.Fatalf("the WAL did not move with it: %v", err)
	}
	c, err := Open(path)
	if err != nil {
		t.Fatalf("rebuilt = %v", err)
	}
	if got, err := c.Verify(ctx); err != nil || got != "ok" {
		t.Fatalf("verify = %q %v", got, err)
	}
	if _, err := c.db.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	c.Close()
	if _, err := Open(path); !errors.Is(err, ErrSchemaAhead) {
		t.Fatalf("newer schema = %v", err)
	}
	if _, err := OpenReadOnly(path, time.Second); !errors.Is(err, ErrSchemaAhead) {
		t.Fatalf("newer schema read-only = %v", err)
	}
}

func TestBindingRefusesAnotherServer(t *testing.T) {
	c := newCache(t)
	if err := c.CheckServer(ctx, serverB); err != nil {
		t.Fatalf("an unbound cache refused: %v", err)
	}
	if err := c.PutEntries(ctx, serverA, fixture()[:1]); err != nil {
		t.Fatal(err)
	}
	var foreign *ForeignError
	if err := c.CheckServer(ctx, serverB); !errors.As(err, &foreign) || foreign.Bound != serverA || !strings.Contains(err.Error(), "knowledgebase cache clear") {
		t.Fatalf("check = %v", err)
	}
	if err := c.PutEntries(ctx, serverB, fixture()[1:2]); !errors.As(err, &foreign) {
		t.Fatalf("read-through for another server = %v", err)
	}
	if _, err := c.ApplyBatch(ctx, serverB, 0, &api.SyncResponse{Cursor: 3}, true); !errors.As(err, &foreign) {
		t.Fatalf("sync for another server = %v", err)
	}
	if _, err := c.Entry(ctx, id(2)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the refused write landed: %v", err)
	}
	if _, err := c.Clear(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := c.CheckServer(ctx, serverB); err != nil {
		t.Fatalf("a cleared cache is still bound: %v", err)
	}
}

func TestSyncBatchesTombstonesAndReset(t *testing.T) {
	c := newCache(t)
	syncFixture(t, c)
	state, err := c.State(ctx)
	if err != nil || state.Cursor != 10 || state.ServerURL != serverA || !state.LastSync.IsZero() {
		t.Fatalf("state = %+v %v", state, err)
	}
	if err := c.FinishSync(ctx, time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	// A second batch: one change, one tombstone.
	changed := *fixture()[1]
	changed.Title, changed.Rev, changed.UpdatedAt = "SMB signing disabled", "sha256:changed", "2026-11-29T00:00:00Z"
	counts, err := c.ApplyBatch(ctx, serverA, 0, &api.SyncResponse{Cursor: 12,
		Entries: []api.SyncEntry{{Record: &changed, UpdatedSeq: 11}},
		Deleted: []api.DeletedEntry{{ID: id(3), Seq: 12}}}, false)
	if err != nil || counts != (Counts{Entries: 1, Deleted: 1}) {
		t.Fatalf("delta = %+v %v", counts, err)
	}
	if got, _ := c.Entry(ctx, "smb-signing"); got == nil || got.Title != "SMB signing disabled" {
		t.Fatalf("changed entry = %+v", got)
	}
	if _, err := c.Entry(ctx, "git-branch-show"); !errors.Is(err, ErrDeleted) {
		t.Fatalf("tombstoned entry = %v", err)
	}
	all, _ := c.Entries(ctx, Filter{Tags: []string{"git"}})
	if len(all) != 1 || all[0].Slug != "git-log-graph" {
		t.Fatalf("a tombstone kept its tag rows: %v", slugs(all))
	}
	info, err := c.Info(ctx)
	if err != nil || info.Entries != 3 || info.Deleted != 1 || info.Types != 2 || info.Keys != 2 || info.Cursor != 12 || info.LastSync != "2026-11-30T09:00:00Z" {
		t.Fatalf("info = %+v %v", info, err)
	}
	// A record of a kind or version this knowledgebase does not know stops the batch,
	// and nothing of it lands.
	bad := *fixture()[0]
	bad.SchemaVersion = 2
	if _, err := c.ApplyBatch(ctx, serverA, 0, &api.SyncResponse{Cursor: 20, Entries: []api.SyncEntry{{Record: &bad, UpdatedSeq: 20}}}, false); err == nil {
		t.Fatal("schema_version 2 accepted")
	}
	if state, _ := c.State(ctx); state.Cursor != 12 {
		t.Fatalf("a failed batch moved the cursor to %d", state.Cursor)
	}
	// A full sync empties the synced tables and keeps pending changes.
	addPending(t, c, "chg_01jd0000000000000000000001")
	counts, err = c.ApplyBatch(ctx, serverA, 0, &api.SyncResponse{Cursor: 3, Types: []api.SyncType{typeRec("note", "Note", 3)}}, true)
	if err != nil || counts.Types != 1 {
		t.Fatalf("reset = %+v %v", counts, err)
	}
	info, _ = c.Info(ctx)
	if info.Entries != 0 || info.Deleted != 0 || info.Types != 1 || info.Keys != 0 || info.PendingChanges != 1 || info.Cursor != 3 || info.LastSync != "" {
		t.Fatalf("after reset = %+v", info)
	}
}

func addPending(t *testing.T, c *Cache, changeID string) {
	t.Helper()
	if _, err := c.db.Exec("INSERT INTO pending_changes (id, status, updated_at, data) VALUES (?, 'pending', '2026-11-30T09:00:00Z', '{}')", changeID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec("INSERT INTO pending_ops (change_id, ordinal, op, entry_id, data) VALUES (?, 0, 'add', ?, '{}')", changeID, id(9)); err != nil {
		t.Fatal(err)
	}
}

func TestNewerCopyWins(t *testing.T) {
	cached := func(rev string, seq int64, at string) *copyInfo {
		return &copyInfo{rev: rev, seq: seq, updatedAt: at}
	}
	for _, tc := range []struct {
		name     string
		cached   *copyInfo
		incoming copyInfo
		want     bool
	}{
		{"nothing cached", nil, copyInfo{rev: "a"}, true},
		{"same rev", cached("a", 0, "t1"), copyInfo{rev: "a", seq: 5, updatedAt: "t1"}, false},
		{"higher sequence", cached("a", 4, "t2"), copyInfo{rev: "b", seq: 5, updatedAt: "t1"}, true},
		{"lower sequence", cached("a", 6, "t1"), copyInfo{rev: "b", seq: 5, updatedAt: "t2"}, false},
		{"later read", cached("a", 4, "t1"), copyInfo{rev: "b", updatedAt: "t2"}, true},
		{"earlier read", cached("a", 4, "t2"), copyInfo{rev: "b", updatedAt: "t1"}, false},
		{"read ties a sync", cached("a", 4, "t1"), copyInfo{rev: "b", updatedAt: "t1"}, false},
		{"sync ties a read", cached("a", 0, "t1"), copyInfo{rev: "b", seq: 4, updatedAt: "t1"}, true},
		{"read ties a read", cached("a", 0, "t1"), copyInfo{rev: "b", updatedAt: "t1"}, true},
		{"sync older than a read", cached("a", 0, "t2"), copyInfo{rev: "b", seq: 4, updatedAt: "t1"}, false},
		{"read of a tombstone", &copyInfo{deleted: true, deletedSeq: 7}, copyInfo{rev: "b", updatedAt: "t9"}, false},
		{"revert after a tombstone", &copyInfo{deleted: true, deletedSeq: 7}, copyInfo{rev: "b", seq: 8}, true},
		{"sync before a tombstone", &copyInfo{deleted: true, deletedSeq: 7}, copyInfo{rev: "b", seq: 6}, false},
	} {
		if got := newer(tc.cached, tc.incoming); got != tc.want {
			t.Errorf("%s: newer = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestReadThroughMerges: online reads fill gaps and refresh what they can
// prove newer, never undo a sync and never revive a tombstone.
func TestReadThroughMerges(t *testing.T) {
	c := newCache(t)
	syncFixture(t, c)
	stale := *fixture()[0]
	stale.Title, stale.Rev = "An older read", "sha256:older"
	stale.UpdatedAt = "2026-11-28T12:00:00Z" // the synced copy's own time
	later := *fixture()[1]
	later.Title, later.Rev, later.UpdatedAt = "A newer read", "sha256:newer", "2026-11-29T00:00:00Z"
	fresh := entry(7, "command", "new-entry", "Only read online", nil, nil, "2026-11-29T00:00:00Z")
	if err := c.PutEntries(ctx, serverA, []*domain.Entry{&stale, &later, fresh}); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Entry(ctx, id(1)); got.Title != "Reflected cross-site scripting" {
		t.Fatalf("a read tying a sync replaced it: %q", got.Title)
	}
	if got, _ := c.Entry(ctx, id(2)); got.Title != "A newer read" {
		t.Fatalf("a newer read was dropped: %q", got.Title)
	}
	if got, _ := c.Entry(ctx, "new-entry"); got == nil {
		t.Fatal("a read did not fill a gap")
	}
	// The cursor stays: only sync moves it.
	if state, _ := c.State(ctx); state.Cursor != 10 {
		t.Fatalf("read-through moved the cursor to %d", state.Cursor)
	}
	// A tombstone, then a read that started before it.
	if _, err := c.ApplyBatch(ctx, serverA, 0, &api.SyncResponse{Cursor: 15, Deleted: []api.DeletedEntry{{ID: id(4), Seq: 15}, {ID: id(8), Seq: 14}}}, false); err != nil {
		t.Fatal(err)
	}
	revived := *fixture()[3]
	revived.Rev, revived.UpdatedAt = "sha256:other", "2026-12-01T00:00:00Z"
	never := entry(8, "command", "never-seen", "Deleted before it was read", nil, nil, "2026-11-01T00:00:00Z")
	if err := c.PutEntries(ctx, serverA, []*domain.Entry{&revived, never}); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{id(4), id(8)} {
		if _, err := c.Entry(ctx, ref); !errors.Is(err, ErrDeleted) {
			t.Fatalf("a read revived %s: %v", ref, err)
		}
	}
	// A sync of a later sequence does revive it (a revert).
	if _, err := c.ApplyBatch(ctx, serverA, 0, &api.SyncResponse{Cursor: 16, Entries: []api.SyncEntry{{Record: &revived, UpdatedSeq: 16}}}, false); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Entry(ctx, id(4)); err != nil || got.Rev != "sha256:other" {
		t.Fatalf("revert = %+v %v", got, err)
	}
	// Types and keys: a read never replaces a synced key that differs.
	key := keyRec("cve", 0).Record
	key.Rev, key.Title = "sha256:read", "Read online"
	if err := c.PutKeys(ctx, serverA, []*domain.KeyDef{key}); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Key(ctx, "cve"); got.Title != "" {
		t.Fatalf("a read replaced a synced key: %+v", got)
	}
	typ := typeRec("command", "Commands, read online", 0).Record
	typ.Rev, typ.UpdatedAt = "sha256:read", "2026-12-01T00:00:00Z"
	if err := c.PutTypes(ctx, serverA, []*domain.Type{typ}); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Type(ctx, "command"); got.Title != "Commands, read online" {
		t.Fatalf("a newer type read was dropped: %+v", got)
	}
}

func slugs(entries []*domain.Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Slug
	}
	return out
}

// TestFiltersMatchTheSharedSemantics: what the cache's SQL selects and how
// it orders it is what Filter.Match and Filter.Less say, which is what the
// online path applies to the server's pages.
func TestFiltersMatchTheSharedSemantics(t *testing.T) {
	c := newCache(t)
	syncFixture(t, c)
	filters := []Filter{
		{},
		{Types: []string{"command"}},
		{Types: []string{"command", "report-finding", "command"}},
		{Tags: []string{"web"}},
		{Tags: []string{"web", "git"}},
		{Tags: []string{"web", "git"}, AllTags: true},
		{Tags: []string{"web", "web"}, AllTags: true},
		{Keys: []domain.KeyValue{{Name: "nessus.plugin_id", Value: "11219"}}},
		{Keys: []domain.KeyValue{{Name: "nessus.plugin_id", Value: "11219"}, {Name: "nessus.plugin_id", Value: "57608"}}},
		{Keys: []domain.KeyValue{{Name: "nessus.plugin_id", Value: "11219"}, {Name: "cve", Value: "CVE-2024-0001"}}},
		{Keys: []domain.KeyValue{{Name: "nessus.plugin_id", Value: "57608"}, {Name: "cve", Value: "CVE-2024-0001"}}},
		{Sort: SortTitle},
		{Sort: SortUpdated},
		{Sort: SortUpdated, Types: []string{"command", "report-finding"}, Limit: 3},
		{Limit: 2},
	}
	all := fixture()
	for _, f := range filters {
		got, err := c.Entries(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var want []*domain.Entry
		for _, e := range all {
			if f.Match(e) {
				want = append(want, e)
			}
		}
		f.SortEntries(want)
		if f.Limit > 0 && len(want) > f.Limit {
			want = want[:f.Limit]
		}
		if !reflect.DeepEqual(slugs(got), slugs(want)) {
			t.Errorf("%+v: cache %v, shared semantics %v", f, slugs(got), slugs(want))
		}
	}
	// Titles sort as SQLite's NOCASE sorts them: "show the current" and
	// "Show the log" before "SMB".
	got, _ := c.Entries(ctx, Filter{Sort: SortTitle})
	if strings.Join(slugs(got), ",") != "reflected-xss,git-branch-show,git-log-graph,smb-signing" {
		t.Fatalf("title order = %v", slugs(got))
	}
}

func TestQuerySearchesFTSAndLike(t *testing.T) {
	for _, fts := range []bool{true, false} {
		t.Run(fmt.Sprintf("fts=%v", fts), func(t *testing.T) {
			c := newCache(t)
			c.fts = c.fts && fts
			if fts && !c.fts {
				t.Skip("this SQLite has no FTS5")
			}
			syncFixture(t, c)
			for query, want := range map[string]string{
				"cross-site":    "reflected-xss",
				"Body of SMB":   "smb-signing",
				"57608":         "smb-signing",
				"windows":       "smb-signing",
				"no such words": "",
			} {
				got, err := c.Entries(ctx, Filter{Query: query})
				if err != nil {
					t.Fatal(err)
				}
				if strings.Join(slugs(got), ",") != want {
					t.Errorf("%q = %v, want %s", query, slugs(got), want)
				}
			}
			info, _ := c.Info(ctx)
			if (info.Search == SearchFTS5) != c.fts {
				t.Fatalf("search = %s with fts %v", info.Search, c.fts)
			}
		})
	}
}

func TestClearKeepsPendingChangesUnlessAsked(t *testing.T) {
	c := newCache(t)
	syncFixture(t, c)
	addPending(t, c, "chg_01jd0000000000000000000001")
	var pendingErr *PendingError
	if _, err := c.Clear(ctx, false); !errors.As(err, &pendingErr) || pendingErr.Count != 1 {
		t.Fatalf("clear with pending = %v", err)
	}
	if info, _ := c.Info(ctx); info.Entries != 4 {
		t.Fatalf("a refused clear removed entries: %+v", info)
	}
	cleared, err := c.Clear(ctx, true)
	if err != nil || cleared != (Cleared{Types: 2, Keys: 2, Entries: 4, PendingChanges: 1}) {
		t.Fatalf("cleared = %+v %v", cleared, err)
	}
	info, _ := c.Info(ctx)
	if info.Entries+info.Types+info.Keys+info.PendingChanges+int(info.Cursor) != 0 || info.ServerURL != "" {
		t.Fatalf("after clear = %+v", info)
	}
	var n int
	if err := c.db.QueryRow("SELECT COUNT(*) FROM pending_ops").Scan(&n); err != nil || n != 0 {
		t.Fatalf("pending ops left: %d %v", n, err)
	}
}

func TestHistoryWorldAndCandidates(t *testing.T) {
	c := newCache(t)
	syncFixture(t, c)
	if _, err := c.History(ctx, "reflected-xss", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("history never read = %v", err)
	}
	revs := []domain.Revision{
		{Kind: domain.KindRevision, SchemaVersion: 1, EntryID: id(1), Rev: "sha256:a", ChangeID: "chg_1", Sequence: 1, Message: "Add"},
		{Kind: domain.KindRevision, SchemaVersion: 1, EntryID: id(1), Rev: "sha256:b", ChangeID: "chg_2", Sequence: 5, Message: "Fix"},
	}
	if err := c.PutHistory(ctx, serverA, revs); err != nil {
		t.Fatal(err)
	}
	if err := c.PutHistory(ctx, serverA, revs[1:]); err != nil {
		t.Fatal(err)
	}
	got, err := c.History(ctx, "reflected-xss", 0)
	if err != nil || len(got) != 2 || got[0].Sequence != 5 {
		t.Fatalf("history by slug = %+v %v", got, err)
	}
	if got, _ := c.History(ctx, id(1), 1); len(got) != 1 || got[0].Message != "Fix" {
		t.Fatalf("history by ID, limit 1 = %+v", got)
	}

	linked := *fixture()[2]
	linked.Links = []domain.Link{{Relation: "related", Target: id(1)}, {Relation: "related", Target: id(9)}}
	linked.Rev = "sha256:linked"
	if _, err := c.ApplyBatch(ctx, serverA, 0, &api.SyncResponse{Cursor: 11, Entries: []api.SyncEntry{{Record: &linked, UpdatedSeq: 11}}}, false); err != nil {
		t.Fatal(err)
	}
	w := c.World(ctx)
	if e, ok := w.Entry(id(1)); !ok || e.Slug != "reflected-xss" {
		t.Fatalf("world entry = %+v %v", e, ok)
	}
	if _, ok := w.Entry(id(9)); ok {
		t.Fatal("world found an entry the cache never held")
	}
	if e, ok := w.EntryBySlug("smb-signing"); !ok || e.ID != id(2) {
		t.Fatalf("world slug = %+v %v", e, ok)
	}
	if typ, ok := w.Type("command"); !ok || typ.Title != "Command" {
		t.Fatalf("world type = %+v", typ)
	}
	if refs := w.IncomingLinks(id(1)); len(refs) != 1 || refs[0].FromID != id(3) {
		t.Fatalf("incoming = %+v", refs)
	}

	names := func(cands []Candidate, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, cand := range cands {
			out = append(out, cand.Name)
		}
		return strings.Join(out, ",")
	}
	if got := names(c.TypeCandidates(ctx)); got != "command,report-finding" {
		t.Errorf("types = %s", got)
	}
	if got := names(c.TagCandidates(ctx)); got != "git,smb,web,windows,xss" {
		t.Errorf("tags = %s", got)
	}
	if got := names(c.EntryCandidates(ctx, false)); got != "git-branch-show,git-log-graph,reflected-xss,smb-signing" {
		t.Errorf("slugs = %s", got)
	}
	if got := names(c.EntryCandidates(ctx, true)); !strings.HasPrefix(got, id(1)+",") {
		t.Errorf("ids = %s", got)
	}
	if got := names(c.FormatCandidates(ctx)); got != "json,markdown,navi,text" {
		t.Errorf("formats = %s", got)
	}
	if got := names(c.EmitCandidates(ctx)); got != "finding,kb-entry" {
		t.Errorf("emits = %s", got)
	}
}

// TestBusyCacheFailsFast: a write waits for another writer only as long as
// its context allows, then reports ErrBusy.
func TestBusyCacheFailsFast(t *testing.T) {
	c := newCache(t)
	other, err := Open(c.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	tx, err := other.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO meta (key, value) VALUES ('held', '1')"); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = c.PutEntries(short, serverA, fixture()[:1])
	if !errors.Is(err, ErrBusy) || time.Since(start) > 3*time.Second {
		t.Fatalf("busy write = %v after %s", err, time.Since(start))
	}
}

func TestLookupAndKeyCandidates(t *testing.T) {
	c := newCache(t)
	syncFixture(t, c)
	matches, err := c.Lookup(ctx, "nessus.plugin_id", []string{"11219", "57608", "nope", "11219"}, "report-finding")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 2 {
		t.Fatalf("matches = %v", matches)
	}
	if got := matches["11219"]; len(got) != 1 || got[0].Slug != "reflected-xss" {
		t.Fatalf("11219 = %v", got)
	}
	if got := matches["57608"]; len(got) != 1 || got[0].Slug != "smb-signing" {
		t.Fatalf("57608 = %v", got)
	}
	if _, ok := matches["nope"]; ok {
		t.Fatal("an unknown value is in the map")
	}
	// The type filter excludes another type carrying the same value.
	if got, err := c.Lookup(ctx, "cve", []string{"CVE-2024-0001"}, "command"); err != nil || len(got) != 0 {
		t.Fatalf("type filter = %v, %v", got, err)
	}
	// A full 10,000-value query fits one SQLite statement and still finds
	// the entry.
	many := make([]string, 10000)
	for i := range many {
		many[i] = fmt.Sprintf("v%d", i)
	}
	many[0] = "11219"
	matches, err = c.Lookup(ctx, "nessus.plugin_id", many, "report-finding")
	if err != nil {
		t.Fatal(err)
	}
	if got := matches["11219"]; len(got) != 1 || got[0].Slug != "reflected-xss" {
		t.Fatalf("10,000-value lookup = %v", got)
	}
	// A small batch runs several queries and still returns every value.
	old := LookupBatch
	LookupBatch = 1
	t.Cleanup(func() { LookupBatch = old })
	matches, err = c.Lookup(ctx, "nessus.plugin_id", []string{"11219", "57608"}, "report-finding")
	if err != nil || len(matches) != 2 {
		t.Fatalf("batched lookup = %v, %v", matches, err)
	}

	candidates, err := c.KeyCandidates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, candidate := range candidates {
		if candidate.Name == "nessus.plugin_id" {
			found = true
		}
	}
	if !found {
		t.Fatalf("key candidates = %v", candidates)
	}
}

// Two syncs may share a cache. Its cursor only moves forward, and only past
// a batch that continues from it, so everything at or below the cursor is
// always in the cache.
func TestApplyBatchCursorOnlyMovesForward(t *testing.T) {
	c := newCache(t)
	cursor := func() int64 {
		t.Helper()
		state, err := c.State(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return state.Cursor
	}
	apply := func(since, to int64, reset bool) {
		t.Helper()
		if _, err := c.ApplyBatch(ctx, serverA, since, &api.SyncResponse{Cursor: to}, reset); err != nil {
			t.Fatal(err)
		}
	}
	apply(0, 10, false)
	if got := cursor(); got != 10 {
		t.Fatalf("first batch cursor = %d", got)
	}
	// Another sync's older batch commits late: the cursor stays.
	apply(5, 8, false)
	if got := cursor(); got != 10 {
		t.Fatalf("an older batch moved the cursor to %d", got)
	}
	// A batch from past the cursor would skip rows: the cursor stays.
	apply(12, 20, false)
	if got := cursor(); got != 10 {
		t.Fatalf("a batch past a gap moved the cursor to %d", got)
	}
	apply(10, 15, false)
	if got := cursor(); got != 15 {
		t.Fatalf("a continuing batch = %d", got)
	}
	// A full sync's first batch empties the cache and starts the cursor again.
	apply(0, 3, true)
	if got := cursor(); got != 3 {
		t.Fatalf("a reset batch = %d", got)
	}
}

// Several knowledgebase processes may open a new cache at the same moment, as two knowledgebase
// sync --watch started together do; it is migrated once and every open
// works.
func TestConcurrentOpensMigrateOnce(t *testing.T) {
	// The race is in a new file's first moments, so try many new files.
	const files, opens = 25, 8
	for f := 0; f < files; f++ {
		path := filepath.Join(t.TempDir(), "knowledgebase", "cache.sqlite")
		errs := make(chan error, opens)
		var wg sync.WaitGroup
		for i := 0; i < opens; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				c, err := Open(path)
				if err == nil {
					err = c.Close()
				}
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("file %d: %v", f, err)
			}
		}
	}
}
