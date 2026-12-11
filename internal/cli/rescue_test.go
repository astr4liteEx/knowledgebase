package cli

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func oldCacheForCLI(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cache.sqlite")
	schema, err := os.ReadFile(filepath.Join("..", "rescue", "testdata", "old-cache.sql"))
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

func addOldDraft(t *testing.T, path, id, status, updated string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	data := fmt.Sprintf(`{"kind":"kb-change","schema_version":1,"id":%q,"author":{"id":"tok_laptop","name":"laptop"},"message":"A pending draft","status":%q,"ops":[],"updated_at":%q,"x-team":{"keep":true}}`,
		id, status, updated)
	if _, err := db.Exec("INSERT INTO pending_changes (id, status, updated_at, data) VALUES (?, ?, ?, ?)",
		id, status, updated, data); err != nil {
		t.Fatal(err)
	}
}

func TestChangeRescueReadsOldDraftsReadOnly(t *testing.T) {
	path := oldCacheForCLI(t)
	first := "chg_01jd00000000000000000000a1"
	second := "chg_01jd00000000000000000000a2"
	addOldDraft(t, path, second, "ready", "2026-11-28T12:01:00Z")
	addOldDraft(t, path, first, "rejected", "2026-11-28T12:00:00Z")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	te := newTestEnv(t)
	recs := records(t, mustRun(t, te, ExitOK, "change", "rescue", "--from", path).stdout)
	if len(recs) != 2 {
		t.Fatalf("records = %v", recs)
	}
	if recs[0]["kind"] != "kb-change" || recs[0]["id"] != first || recs[0]["status"] != "rejected" {
		t.Fatalf("first draft = %v", recs[0])
	}
	if recs[1]["kind"] != "kb-change" || recs[1]["id"] != second || recs[1]["status"] != "ready" {
		t.Fatalf("second draft = %v", recs[1])
	}
	extra, ok := recs[1]["x-team"].(map[string]any)
	if !ok || extra["keep"] != true {
		t.Fatalf("unknown member dropped: %v", recs[1])
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("the rescue changed the old cache")
	}
	if _, err := os.Stat(filepath.Join(te.vars["XDG_DATA_HOME"], "knowledgebase", "knowledgebase.sqlite")); !os.IsNotExist(err) {
		t.Fatalf("the rescue created a local database: %v", err)
	}
}

func TestChangeRescueReportsBadRowsButKeepsGoodOnes(t *testing.T) {
	path := oldCacheForCLI(t)
	good := "chg_01jd00000000000000000000a1"
	addOldDraft(t, path, good, "checking", "2026-11-28T12:00:00Z")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO pending_changes (id, status, updated_at, data) VALUES (?, ?, ?, ?)",
		"chg_01jd00000000000000000000a2", "ready", "2026-11-28T12:01:00Z", "not json"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	te := newTestEnv(t)
	r := mustRun(t, te, ExitProblems, "change", "rescue", "--from", path)
	recs := records(t, r.stdout)
	if len(recs) != 2 || recs[0]["kind"] != "kb-change" || recs[0]["id"] != good || recs[1]["kind"] != "problem" {
		t.Fatalf("rescue = %v", recs)
	}
	if !strings.Contains(r.stderr, "pending change") {
		t.Fatalf("stderr = %s", r.stderr)
	}
}

func TestChangeRescueUsageAndMissingFile(t *testing.T) {
	te := newTestEnv(t)
	mustRun(t, te, ExitUsage, "change", "rescue")
	mustRun(t, te, ExitUsage, "change", "rescue", "extra", "--from", "x")
	mustRun(t, te, ExitFailed, "change", "rescue", "--from", filepath.Join(t.TempDir(), "missing.sqlite"))
}
