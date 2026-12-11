package backup

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/seedstore"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func prepareRestored(ctx context.Context, path string) error {
	st, err := store.Open(path)
	if err != nil {
		return err
	}
	return st.Close()
}

func TestRestoreReplacesAndPreservesTheOldDatabase(t *testing.T) {
	ctx := context.Background()
	source := seededStore(t)
	addNote(t, source, 10)
	addNote(t, source, 11)
	backups := t.TempDir()
	snap, err := Snapshot(ctx, source, backups, SnapshotName(fixed))
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	target, err := store.Open(filepath.Join(dir, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err := seedstore.Ensure(ctx, target, store.Actor{ID: "test", Name: "test"}); err != nil {
		t.Fatal(err)
	}
	addNote(t, target, 100)
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
	result, err := Restore(ctx, snap.Path, dir, "knowledgebase.sqlite", fixed, prepareRestored)
	if err != nil {
		t.Fatal(err)
	}
	if result.Counts == nil || result.Counts.Entries != 2 {
		t.Fatalf("restored counts = %+v", result.Counts)
	}
	if len(result.Preserved) == 0 {
		t.Fatal("the previous database was not preserved")
	}
	restored, err := store.Open(filepath.Join(dir, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if _, err := restored.Entry(ctx, "kb_01jd0000000000000000000010"); err != nil {
		t.Fatalf("restored note: %v", err)
	}
	if _, err := restored.Entry(ctx, "kb_01jd0000000000000000000100"); err == nil {
		t.Fatal("an entry written after the snapshot survived")
	}
}

func TestRestoreRefusesCorruptSnapshotWithoutTouchingTheDatabase(t *testing.T) {
	ctx := context.Background()
	source := seededStore(t)
	addNote(t, source, 10)
	backups := t.TempDir()
	snap, err := Snapshot(ctx, source, backups, SnapshotName(fixed))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(snap.Path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 4096; i < 4096+800 && i < len(data); i++ {
		data[i] ^= 0xFF
	}
	if err := os.WriteFile(snap.Path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	target, err := store.Open(filepath.Join(dir, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err := seedstore.Ensure(ctx, target, store.Actor{ID: "test", Name: "test"}); err != nil {
		t.Fatal(err)
	}
	addNote(t, target, 100)
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, snap.Path, dir, "knowledgebase.sqlite", fixed, prepareRestored); err == nil {
		t.Fatal("restore accepted a corrupt snapshot")
	}
	kept, err := store.Open(filepath.Join(dir, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer kept.Close()
	if _, err := kept.Entry(ctx, "kb_01jd0000000000000000000100"); err != nil {
		t.Fatalf("the current database changed: %v", err)
	}
}
