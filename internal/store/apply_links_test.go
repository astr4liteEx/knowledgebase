package store

import (
	"context"
	"errors"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func TestApplyLinksAcrossAdds(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	a := testEntry(testEntryID, "first-entry", "First")
	b := testEntry(testEntry2ID, "second-entry", "Second")
	a.Links = []domain.Link{{Relation: "related", Target: b.ID}}
	change := testChange(testChangeID, addOp(a), addOp(b))
	if _, err := s.Apply(ctx, change, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Entry(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Links) != 1 || got.Links[0].Target != b.ID {
		t.Fatalf("links = %#v", got.Links)
	}
	var count int
	if err := s.read.QueryRowContext(ctx, "SELECT COUNT(*) FROM entry_links WHERE from_id = ? AND to_id = ?", a.ID, b.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("entry_links count = %d", count)
	}
}

func TestApplyRemoveReferencedRejectedAndCleaned(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	a := testEntry(testEntryID, "first-entry", "First")
	b := testEntry(testEntry2ID, "second-entry", "Second")
	b.Links = []domain.Link{{Relation: "related", Target: a.ID}}
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(a), addOp(b)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	storedA, err := s.Entry(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, testChange("chg_01arz3ndektsv4rrffq69g5faw", removeOp(storedA)), ApplyOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("referenced removal error = %v", err)
	}
	if _, err := s.Entry(ctx, a.ID); err != nil {
		t.Fatalf("referenced removal changed the entry: %v", err)
	}

	storedB, err := s.Entry(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	bAfter := *storedB
	bAfter.Links = nil
	cleanup := testChange("chg_01arz3ndektsv4rrffq69g5fax",
		setOp(storedB, &bAfter), removeOp(storedA))
	if _, err := s.Apply(ctx, cleanup, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Entry(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed entry still readable: %v", err)
	}
	gotB, err := s.Entry(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotB.Links) != 0 {
		t.Fatalf("cleanup left links: %#v", gotB.Links)
	}
}

func TestApplyRejectsMissingLinkAndDuplicateSlug(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	a := testEntry(testEntryID, "first-entry", "First")
	a.Links = []domain.Link{{Relation: "related", Target: testEntry2ID}}
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(a)), ApplyOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing link target error = %v", err)
	}
	if _, err := s.Entry(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("invalid change wrote an entry: %v", err)
	}

	b := testEntry(testEntry2ID, "first-entry", "Second")
	if _, err := s.Apply(ctx, testChange("chg_01arz3ndektsv4rrffq69g5faw", addOp(a), addOp(b)), ApplyOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate slug error = %v", err)
	}
	if _, err := s.Entry(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("duplicate slug wrote an entry: %v", err)
	}
}

func TestApplyIsIdempotent(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	entry := testEntry(testEntryID, "reflected-xss", "Reflected XSS")
	change := testChange(testChangeID, addOp(entry))
	first, err := s.Apply(ctx, change, ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Apply(ctx, change, ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if second.Sequence != first.Sequence {
		t.Fatalf("idempotent sequence %d != %d", second.Sequence, first.Sequence)
	}
	history, err := s.History(ctx, entry.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 {
		t.Fatalf("idempotent apply wrote %d versions", len(history))
	}
	var changes, logs int
	if err := s.read.QueryRowContext(ctx, "SELECT COUNT(*) FROM changes WHERE id = ?", testChangeID).Scan(&changes); err != nil {
		t.Fatal(err)
	}
	if err := s.read.QueryRowContext(ctx, "SELECT COUNT(*) FROM changelog WHERE change_id = ?", testChangeID).Scan(&logs); err != nil {
		t.Fatal(err)
	}
	if changes != 1 || logs != 1 {
		t.Fatalf("idempotent apply changes=%d logs=%d", changes, logs)
	}

	other := testChange(testChangeID, addOp(entry))
	other.Author = domain.Author{ID: "tok_other", Name: "other"}
	if _, err := s.Apply(ctx, other, ApplyOptions{}); !errors.Is(err, ErrExists) {
		t.Fatalf("change ID reuse error = %v", err)
	}
}

func TestApplyNormalizesAddThenSet(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	entry := testEntry(testEntryID, "reflected-xss", "Original")
	final := *entry
	final.Title = "Final"
	change := testChange(testChangeID, addOp(entry), domain.Op{
		Op: domain.OpSet, EntryID: entry.ID, Before: entry, After: &final,
	})
	if _, err := s.Apply(ctx, change, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Final" {
		t.Fatalf("normalized add title = %q", got.Title)
	}
	history, err := s.History(ctx, entry.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 {
		t.Fatalf("normalized change wrote %d versions", len(history))
	}
}
