package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// A legacy index's rowids were unrelated to entries. Migration must rebuild
// it even if FTS was previously unavailable, and VACUUM must not break the
// association between a published entry and its search row.
func TestFTSMigrationAndVacuum(t *testing.T) {
	for _, oldIndex := range []bool{true, false} {
		t.Run(fmt.Sprintf("legacy-index-%t", oldIndex), func(t *testing.T) {
			ctx := context.Background()
			s := seedStore(t)
			if !s.FTS() {
				t.Fatal("test requires the bundled SQLite FTS5 implementation")
			}
			a := testEntry(testEntryID, "canary-entry", "Canary original")
			a.Tags = []string{"avifauna"}
			a.Keys = map[string][]string{"nessus.plugin_id": {"987654"}}
			b := testEntry(testEntry2ID, "falcon-entry", "Falcon removed")
			c := testEntry("kb_01arz3ndektsv4rrffq69g5fax", "otter-entry", "Otter remains")
			if _, err := s.Apply(ctx, testChange(testChangeID, addOp(a), addOp(b), addOp(c)), ApplyOptions{}); err != nil {
				t.Fatal(err)
			}
			removed, err := s.Entry(ctx, b.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Apply(ctx, testChange("chg_01arz3ndektsv4rrffq69g5faw", removeOp(removed)), ApplyOptions{}); err != nil {
				t.Fatal(err)
			}

			// Simulate a schema-3 store with sparse entry rowids and, when
			// present, unrelated FTS rowids as created by the old code.
			for _, statement := range []string{
				"UPDATE entries SET rowid = rowid * 11",
				"DROP TABLE entry_search_ids",
				"DROP TABLE definition_tombstones",
				"DROP TABLE oplog",
				"DROP TABLE lifecycle_answers",
				"DROP TABLE lifecycle_dataset",
				"DROP TABLE lifecycle_aliases",
				"DELETE FROM meta WHERE key = 'fts_rebuild_required'",
				"DELETE FROM entries_fts",
			} {
				if _, err := s.write.ExecContext(ctx, statement); err != nil {
					t.Fatal(err)
				}
			}
			if oldIndex {
				if _, err := s.write.ExecContext(ctx, `INSERT INTO entries_fts (rowid, entry_id, title, summary, body, tags, keys)
					SELECT rowid + 1000, id, title, summary, search_body, '', '' FROM entries WHERE status = 'published'`); err != nil {
					t.Fatal(err)
				}
			} else if _, err := s.write.ExecContext(ctx, "DROP TABLE entries_fts"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.write.ExecContext(ctx, "PRAGMA user_version = 3"); err != nil {
				t.Fatal(err)
			}
			var beforeVacuum int64
			if err := s.read.QueryRowContext(ctx, "SELECT rowid FROM entries WHERE id = ?", a.ID).Scan(&beforeVacuum); err != nil {
				t.Fatal(err)
			}
			path := s.Path()
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			pre := filepath.Join(t.TempDir(), "before.sqlite")
			migrated, err := OpenWith(path, OpenOptions{BeforeMigrate: func(ctx context.Context, m Migration) error {
				if m.From != 3 || m.To != SchemaVersion {
					return fmt.Errorf("migration = %d to %d", m.From, m.To)
				}
				return m.Snapshot(ctx, pre)
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer migrated.Close()
			if report, err := CheckFile(ctx, pre); err != nil || !report.OK() || report.Schema != 3 {
				t.Fatalf("pre-migration backup = %+v, %v", report, err)
			}
			assertSearch(t, migrated, "canary", a.ID)
			assertSearch(t, migrated, "avifauna", a.ID)
			assertSearch(t, migrated, "987654", a.ID)
			assertSearch(t, migrated, "otter", c.ID)
			assertSearch(t, migrated, "falcon", "")
			var mismatches int
			if err := migrated.read.QueryRowContext(ctx, `SELECT COUNT(*) FROM entries_fts f
				LEFT JOIN entry_search_ids i ON i.search_id = f.rowid AND i.entry_id = f.entry_id
				WHERE i.entry_id IS NULL`).Scan(&mismatches); err != nil || mismatches != 0 {
				t.Fatalf("index rowid mismatches = %d, %v", mismatches, err)
			}

			backup := filepath.Join(t.TempDir(), "backup.sqlite")
			if err := migrated.VacuumInto(ctx, backup); err != nil {
				t.Fatal(err)
			}
			restored, err := Open(backup)
			if err != nil {
				t.Fatal(err)
			}
			defer restored.Close()
			var afterVacuum int64
			if err := restored.read.QueryRowContext(ctx, "SELECT rowid FROM entries WHERE id = ?", a.ID).Scan(&afterVacuum); err != nil {
				t.Fatal(err)
			}
			if beforeVacuum == afterVacuum {
				// SQLite may preserve implicit rowids for this schema; force
				// the permitted renumbering to exercise the same hazard.
				if _, err := restored.write.ExecContext(ctx, "UPDATE entries SET rowid = rowid + 10000 WHERE id = ?", a.ID); err != nil {
					t.Fatal(err)
				}
			}
			assertSearch(t, restored, "canary", a.ID)
			stored, err := restored.Entry(ctx, a.ID)
			if err != nil {
				t.Fatal(err)
			}
			after := *stored
			after.Title = "Kingfisher revised"
			after.Tags = []string{"revisedtag"}
			after.Keys = map[string][]string{"nessus.plugin_id": {"999999"}}
			if _, err := restored.Apply(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fax", setOp(stored, &after)), ApplyOptions{}); err != nil {
				t.Fatal(err)
			}
			assertSearch(t, restored, "canary", "")
			assertSearch(t, restored, "avifauna", "")
			assertSearch(t, restored, "987654", "")
			assertSearch(t, restored, "kingfisher", a.ID)
			assertSearch(t, restored, "revisedtag", a.ID)
			assertSearch(t, restored, "999999", a.ID)
			assertSearch(t, restored, "otter", c.ID)
			stored, err = restored.Entry(ctx, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := restored.Apply(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fay", removeOp(stored)), ApplyOptions{}); err != nil {
				t.Fatal(err)
			}
			assertSearch(t, restored, "otter", "")
			assertSearch(t, restored, "kingfisher", a.ID)
		})
	}
}

func assertSearch(t *testing.T, s *Store, query, want string) {
	t.Helper()
	page, err := s.ListEntries(context.Background(), EntryFilter{Query: query})
	if err != nil {
		t.Fatal(err)
	}
	if want == "" {
		if page.Total != 0 {
			t.Fatalf("search %q returned %d entries, want none", query, page.Total)
		}
	} else if page.Total != 1 || len(page.Entries) != 1 || page.Entries[0].ID != want {
		t.Fatalf("search %q = %+v, want %s", query, page, want)
	}
}

func TestFTSRebuildFailureIsRetryable(t *testing.T) {
	ctx := context.Background()
	s := seedStore(t)
	if !s.FTS() {
		t.Fatal("test requires the bundled SQLite FTS5 implementation")
	}
	entry := testEntry(testEntryID, "canary-entry", "Canary original")
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(entry)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	var data string
	if err := s.read.QueryRowContext(ctx, "SELECT data FROM entries WHERE id = ?", entry.ID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if _, err := s.write.ExecContext(ctx, "UPDATE entries SET data = '{' WHERE id = ?", entry.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.write.ExecContext(ctx, "INSERT OR REPLACE INTO meta (key, value) VALUES ('fts_rebuild_required', '1')"); err != nil {
		t.Fatal(err)
	}
	path := s.Path()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if reopened, err := Open(path); err == nil {
		reopened.Close()
		t.Fatal("rebuild of a malformed entry unexpectedly succeeded")
	} else if !strings.Contains(err.Error(), "rebuild") {
		t.Fatalf("rebuild failure = %v", err)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	var marker string
	if err := db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = 'fts_rebuild_required'").Scan(&marker); err != nil || marker != "1" {
		t.Fatalf("rebuild marker = %q, %v", marker, err)
	}
	var indexed int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM entries_fts WHERE entries_fts MATCH 'canary'").Scan(&indexed); err != nil || indexed != 1 {
		t.Fatalf("failed rebuild damaged old index: %d, %v", indexed, err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE entries SET data = ? WHERE id = ?", data, entry.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	readOnly, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	if readOnly.FTS() {
		t.Fatal("read-only open used an index awaiting rebuild")
	}
	assertSearch(t, readOnly, "canary", entry.ID)
	readOnly.Close()

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if !reopened.FTS() {
		t.Fatal("successful rebuild did not enable FTS")
	}
	assertSearch(t, reopened, "canary", entry.ID)
	if err := reopened.read.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = 'fts_rebuild_required'").Scan(&marker); err != sql.ErrNoRows {
		t.Fatalf("successful rebuild did not clear marker: %q, %v", marker, err)
	}
}
