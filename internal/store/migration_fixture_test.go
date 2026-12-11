package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMigrationFromOldFixture opens a schema-8 fixture database with an entry
// that predates the x-kb-used extension and the oplog table. Open must take
// the pre-migration backup, add the oplog, drop the lifecycle tables and
// leave the stored entry byte-for-byte intact.
func TestMigrationFromOldFixture(t *testing.T) {
	ctx := context.Background()
	fixture, err := os.ReadFile(filepath.Join("testdata", "old-schema-08.sql"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "knowledgebase.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(fixture)); err != nil {
		db.Close()
		t.Fatal(err)
	}
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 8 {
		db.Close()
		t.Fatalf("fixture schema = %d, %v", version, err)
	}
	db.Close()

	pre := filepath.Join(t.TempDir(), "before.sqlite")
	migrated, err := OpenWith(path, OpenOptions{BeforeMigrate: func(ctx context.Context, m Migration) error {
		if m.From != 8 || m.To != SchemaVersion {
			return &migrationMismatch{want: "8 to 10", got: m}
		}
		return m.Snapshot(ctx, pre)
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer migrated.Close()
	if SchemaVersion < 10 {
		t.Fatalf("schema version = %d, want at least 10", SchemaVersion)
	}
	if report, err := CheckFile(ctx, pre); err != nil || !report.OK() || report.Schema != 8 {
		t.Fatalf("pre-migration backup = %+v, %v", report, err)
	}
	for _, table := range []string{"lifecycle_answers", "lifecycle_dataset", "lifecycle_aliases"} {
		var count int
		if err := migrated.read.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE name = ?", table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s after migration = %d, %v", table, count, err)
		}
	}
	var oplog int
	if err := migrated.read.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE name = 'oplog'").Scan(&oplog); err != nil || oplog != 1 {
		t.Fatalf("oplog table = %d, %v", oplog, err)
	}
	entry, err := migrated.Entry(ctx, "kb_01jd0000000000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Title != "Canary original" || entry.Content["body"] != "The canary survives migration." {
		t.Fatalf("stored entry after migration = %+v", entry)
	}
	var data string
	if err := migrated.read.QueryRowContext(ctx, "SELECT data FROM entries WHERE id = ?", entry.ID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(data, "x-kb-used") {
		t.Fatalf("migration invented a used marker: %s", data)
	}
	assertSearch(t, migrated, "canary", entry.ID)
}

type migrationMismatch struct {
	want string
	got  Migration
}

func (e *migrationMismatch) Error() string {
	return fmt.Sprintf("migration is %s but got %d to %d", e.want, e.got.From, e.got.To)
}
