package store

import (
	"context"
	"testing"
)

func TestPagedFullSyncMayIncludeEntryTombstones(t *testing.T) {
	ctx := context.Background()
	s := seedStore(t)
	entry := testEntry(testEntryID, "probe-entry", "Probe entry")
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(entry)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	stored, err := s.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, testChange("chg_01arz3ndektsv4rrffq69g5faw", removeOp(stored)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	// An unpaged first request excludes historical entry tombstones.
	one, err := s.Sync(ctx, 0, 5000)
	if err != nil || one.More || len(one.Deleted) != 0 {
		t.Fatalf("unpaged full sync = %+v, %v", one, err)
	}
	// Continuations use the ordinary delta contract and may include one.
	var cursor int64
	var deleted []SyncDeleted
	for {
		batch, err := s.Sync(ctx, cursor, 1)
		if err != nil {
			t.Fatal(err)
		}
		deleted = append(deleted, batch.Deleted...)
		cursor = batch.Cursor
		if !batch.More {
			break
		}
	}
	if len(deleted) != 1 || deleted[0].ID != entry.ID {
		t.Fatalf("paged full sync tombstones = %+v", deleted)
	}
	again, err := s.Sync(ctx, cursor, 5000)
	if err != nil || len(again.Deleted) != 0 || again.Cursor != cursor {
		t.Fatalf("delta after full sync = %+v, %v", again, err)
	}
}

func TestPagedFullSyncSeesDeletionBetweenBatches(t *testing.T) {
	ctx := context.Background()
	s := seedStore(t)
	seeded, err := s.Sync(ctx, 0, 5000)
	if err != nil {
		t.Fatal(err)
	}
	firstEntry := testEntry(testEntryID, "first-entry", "First entry")
	secondEntry := testEntry(testEntry2ID, "second-entry", "Second entry")
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(firstEntry)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, testChange("chg_01arz3ndektsv4rrffq69g5faw", addOp(secondEntry)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	first, err := s.Sync(ctx, 0, len(seeded.Types)+len(seeded.Keys)+1)
	if err != nil || !first.More || len(first.Entries) != 1 || first.Entries[0].Entry.ID != firstEntry.ID {
		t.Fatalf("first full batch = %+v, %v", first, err)
	}
	stored, err := s.Entry(ctx, firstEntry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fax", removeOp(stored)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	continued, err := s.Sync(ctx, first.Cursor, 5000)
	if err != nil || continued.More || len(continued.Entries) != 1 || continued.Entries[0].Entry.ID != secondEntry.ID ||
		len(continued.Deleted) != 1 || continued.Deleted[0].ID != firstEntry.ID {
		t.Fatalf("continuation after deletion = %+v, %v", continued, err)
	}
	again, err := s.Sync(ctx, continued.Cursor, 5000)
	if err != nil || len(again.Deleted)+len(again.Entries) != 0 {
		t.Fatalf("deletion arrived twice: %+v, %v", again, err)
	}
}
