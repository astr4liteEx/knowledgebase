package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestDefinitionDeletionSyncAndRecreation(t *testing.T) {
	ctx := context.Background()
	s := seedStore(t)
	note, err := s.Type(ctx, "note")
	if err != nil {
		t.Fatal(err)
	}
	key, err := s.Key(ctx, "mitre.attack_id")
	if err != nil {
		t.Fatal(err)
	}
	start, err := s.Cursor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var commits []int64
	s.OnCommit(func(c Commit) { commits = append(commits, c.Cursor) })
	if err := s.DeleteType(ctx, "note", Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteKey(ctx, "mitre.attack_id", Actor{}); err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 || commits[0] != start+1 || commits[1] != start+2 {
		t.Fatalf("deletion commit cursors = %v, start %d", commits, start)
	}
	if err := s.DeleteKey(ctx, "cve", Actor{}); !errors.Is(err, ErrInUse) {
		t.Fatalf("delete bound key = %v", err)
	}
	if len(commits) != 2 {
		t.Fatal("refused deletion emitted a commit")
	}
	// The limit splits the two sequences without losing either deletion.
	first, err := s.Sync(ctx, start, 1)
	if err != nil || !first.More || len(first.DeletedTypes) != 1 || first.DeletedTypes[0].Name != "note" || first.Cursor != start+1 {
		t.Fatalf("first delta = %+v, %v", first, err)
	}
	second, err := s.Sync(ctx, first.Cursor, 1)
	if err != nil || second.More || len(second.DeletedKeys) != 1 || second.DeletedKeys[0].Name != "mitre.attack_id" || second.Cursor != start+2 {
		t.Fatalf("second delta = %+v, %v", second, err)
	}
	full, err := s.Sync(ctx, 0, 5000)
	if err != nil || len(full.DeletedTypes) != 1 || len(full.DeletedKeys) != 1 {
		t.Fatalf("full snapshot does not include definition tombstones: %+v, %v", full, err)
	}
	if _, err := s.PutType(ctx, note, "", Actor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutKey(ctx, key, "", Actor{}); err != nil {
		t.Fatal(err)
	}
	recreated, err := s.Sync(ctx, second.Cursor, 5000)
	if err != nil || len(recreated.Types) != 1 || recreated.Types[0].Type.Name != "note" ||
		len(recreated.Keys) != 1 || recreated.Keys[0].Key.Name != "mitre.attack_id" ||
		len(recreated.DeletedTypes)+len(recreated.DeletedKeys) != 0 {
		t.Fatalf("recreated definitions = %+v, %v", recreated, err)
	}
	fromBefore, err := s.Sync(ctx, start, 5000)
	if err != nil || len(fromBefore.DeletedTypes)+len(fromBefore.DeletedKeys) != 0 {
		t.Fatalf("superseded tombstone survived: %+v, %v", fromBefore, err)
	}
}

func TestDefinitionDeletionMigrationBackfillsAudit(t *testing.T) {
	ctx := context.Background()
	s := seedStore(t)
	command, err := s.Type(ctx, "command")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteType(ctx, "note", Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteKey(ctx, "mitre.attack_id", Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteType(ctx, "command", Actor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutType(ctx, command, "", Actor{}); err != nil {
		t.Fatal(err)
	}
	previous, err := s.Cursor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate schema 4: the historical delete audits exist but no
	// definition tombstone table or sequenced deletion notifications do.
	for _, table := range []string{"definition_tombstones", "lifecycle_answers", "lifecycle_dataset", "lifecycle_aliases"} {
		if _, err := s.write.ExecContext(ctx, "DROP TABLE "+table); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.write.ExecContext(ctx, "PRAGMA user_version = 4"); err != nil {
		t.Fatal(err)
	}
	path := s.Path()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "pre-migration.sqlite")
	migrated, err := OpenWith(path, OpenOptions{BeforeMigrate: func(ctx context.Context, m Migration) error {
		if m.From != 4 || m.To != SchemaVersion {
			t.Errorf("migration %d to %d", m.From, m.To)
		}
		return m.Snapshot(ctx, backup)
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer migrated.Close()
	if report, err := CheckFile(ctx, backup); err != nil || !report.OK() || report.Schema != 4 {
		t.Fatalf("backup = %+v, %v", report, err)
	}
	batch, err := migrated.Sync(ctx, previous, 5000)
	if err != nil || len(batch.DeletedTypes) != 1 || batch.DeletedTypes[0].Name != "note" ||
		len(batch.DeletedKeys) != 1 || batch.DeletedKeys[0].Name != "mitre.attack_id" || batch.Cursor != previous+2 {
		t.Fatalf("backfilled delta = %+v, %v", batch, err)
	}
	if _, err := migrated.Type(ctx, "command"); err != nil {
		t.Fatalf("recreated type was lost: %v", err)
	}
}
