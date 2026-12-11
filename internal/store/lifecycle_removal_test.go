package store

import (
	"context"
	"testing"
)

// Migration 0010 removes the lifecycle cache and reference tables. Content
// survives: a stored entry must still be there after the migration, and no
// lifecycle table may remain.
func TestLifecycleTablesRemovedAndContentKept(t *testing.T) {
	ctx := context.Background()
	s := seedStore(t)
	entry := testEntry(testEntryID, "kept-entry", "Kept entry")
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(entry)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	// Rebuild the pre-0010 lifecycle tables, then claim schema 9 so the
	// migration cannot be a no-op.
	for _, statement := range []string{
		`CREATE TABLE lifecycle_answers (query TEXT NOT NULL, vendor TEXT NOT NULL, records_json TEXT NOT NULL,
			total INTEGER NOT NULL, fetched_at TEXT NOT NULL, PRIMARY KEY (query, vendor)) STRICT`,
		`INSERT INTO lifecycle_answers VALUES ('sw-100', '', '[]', 0, '2026-01-01T00:00:00Z')`,
		`CREATE TABLE lifecycle_dataset (id INTEGER PRIMARY KEY CHECK (id = 1), data BLOB NOT NULL, fetched_at TEXT NOT NULL)`,
		`INSERT INTO lifecycle_dataset VALUES (1, x'00', '2026-01-01T00:00:00Z')`,
		`CREATE TABLE lifecycle_aliases (kind TEXT NOT NULL, alias TEXT NOT NULL, target TEXT NOT NULL, PRIMARY KEY (kind, alias)) STRICT`,
		`INSERT INTO lifecycle_aliases VALUES ('product', 'example reader', 'example-reader')`,
		`PRAGMA user_version = 9`,
	} {
		if _, err := s.write.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	path := s.Path()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer migrated.Close()
	var schema int
	if err := migrated.read.QueryRowContext(ctx, "PRAGMA user_version").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	if schema != SchemaVersion {
		t.Fatalf("schema = %d, want %d", schema, SchemaVersion)
	}
	for _, table := range []string{"lifecycle_answers", "lifecycle_dataset", "lifecycle_aliases"} {
		var count int
		if err := migrated.read.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Errorf("table %s remains after migration", table)
		}
	}
	got, err := migrated.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatalf("stored entry after migration: %v", err)
	}
	if got.ID != entry.ID || got.Title != entry.Title {
		t.Fatalf("entry = %#v", got)
	}
}
