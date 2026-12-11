package rescue

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func oldCache(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "cache.sqlite")
	schema, err := os.ReadFile(filepath.Join("testdata", "old-cache.sql"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	return path
}

func insertRow(t *testing.T, path, id, status, updated, data string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO pending_changes (id, status, updated_at, data) VALUES (?, ?, ?, ?)",
		id, status, updated, data); err != nil {
		t.Fatal(err)
	}
}

func changeJSON(id, status, updated string) string {
	return fmt.Sprintf(`{"kind":"kb-change","schema_version":1,"id":%q,"author":{"id":"tok_laptop","name":"laptop"},"message":"A pending draft","status":%q,"ops":[],"updated_at":%q,"x-team":{"keep":true}}`,
		id, status, updated)
}

func TestPendingChangesReadsEveryDraftWithoutWriting(t *testing.T) {
	path := oldCache(t)
	first := "chg_01jd00000000000000000000a1"
	second := "chg_01jd00000000000000000000a2"
	insertRow(t, path, second, "ready", "2026-11-28T12:01:00Z", changeJSON(second, "ready", "2026-11-28T12:01:00Z"))
	insertRow(t, path, first, "rejected", "2026-11-28T12:00:00Z", changeJSON(first, "rejected", "2026-11-28T12:00:00Z"))
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	drafts, problems, err := PendingChanges(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Fatalf("problems = %v", problems)
	}
	if len(drafts) != 2 {
		t.Fatalf("drafts = %d, want 2", len(drafts))
	}
	if drafts[0].ID != first || drafts[1].ID != second {
		t.Fatalf("draft order = %s, %s", drafts[0].ID, drafts[1].ID)
	}
	if drafts[0].Status != "rejected" || drafts[1].Status != "ready" {
		t.Fatalf("draft statuses = %s, %s", drafts[0].Status, drafts[1].Status)
	}
	if !strings.Contains(string(drafts[1].Raw), `"x-team":{"keep":true}`) {
		t.Fatalf("unknown member dropped: %s", drafts[1].Raw)
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("the rescue changed the old cache")
	}
}

func TestPendingChangesReportsBadRowsAndKeepsGoodOnes(t *testing.T) {
	path := oldCache(t)
	good := "chg_01jd00000000000000000000a1"
	bad := "chg_01jd00000000000000000000a2"
	insertRow(t, path, good, "checking", "2026-11-28T12:00:00Z", changeJSON(good, "checking", "2026-11-28T12:00:00Z"))
	insertRow(t, path, bad, "ready", "2026-11-28T12:01:00Z", changeJSON("chg_01jd00000000000000000000a9", "ready", "2026-11-28T12:01:00Z"))
	insertRow(t, path, "chg_01jd00000000000000000000a3", "ready", "2026-11-28T12:02:00Z", `not json`)

	drafts, problems, err := PendingChanges(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(drafts) != 1 || drafts[0].ID != good {
		t.Fatalf("drafts = %+v", drafts)
	}
	if len(problems) != 2 {
		t.Fatalf("problems = %v, want 2", problems)
	}
	for _, p := range problems {
		if p.Path != path || p.Level != "error" || p.Rule != "schema" {
			t.Fatalf("problem = %+v", p)
		}
	}
}

func TestPendingChangesRefusesWhatIsNotAnOldCache(t *testing.T) {
	if _, _, err := PendingChanges(context.Background(), filepath.Join(t.TempDir(), "missing.sqlite")); err == nil {
		t.Fatal("a missing cache was accepted")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "knowledgebase.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE entries (id TEXT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, _, err := PendingChanges(context.Background(), path); err == nil || !strings.Contains(err.Error(), "pending_changes") {
		t.Fatalf("a database with no pending table: %v", err)
	}
}
