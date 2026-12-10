package cache

import (
	"errors"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func pending(id string, status domain.ChangeStatus, updated string, ops ...domain.Op) *domain.Change {
	return &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion, ID: id,
		Author: domain.Author{ID: "tok_laptop", Name: "laptop"}, Message: "A change",
		Status: status, UpdatedAt: updated, Ops: ops,
	}
}

func setOp(before, after *domain.Entry) domain.Op {
	return domain.Op{Op: domain.OpSet, EntryID: before.ID, BaseRev: before.Rev, Before: before, After: after}
}

func TestPendingOverlay(t *testing.T) {
	c := newCache(t)
	if err := c.PutEntries(ctx, serverA, fixture()); err != nil {
		t.Fatal(err)
	}
	one := fixture()[0]
	two := fixture()[1]

	edited := *one
	edited.Content = map[string]any{"body": "A pending body"}
	first := pending("chg_01jd00000000000000000000a1", domain.ChangeReady, "2026-11-28T12:00:00Z", setOp(one, &edited))
	if err := c.PutPendingChange(ctx, serverA, first); err != nil {
		t.Fatal(err)
	}
	// A later change wins for the same entry.
	second := *one
	second.Title = "A pending title"
	later := pending("chg_01jd00000000000000000000a2", domain.ChangeChecking, "2026-11-28T12:01:00Z", setOp(one, &second))
	if err := c.PutPendingChange(ctx, serverA, later); err != nil {
		t.Fatal(err)
	}
	added := entry(9, "command", "pending-command", "A pending command", nil, map[string][]string{}, "")
	add := pending("chg_01jd00000000000000000000a3", domain.ChangeBlocked, "2026-11-28T12:02:00Z",
		domain.Op{Op: domain.OpAdd, EntryID: added.ID, After: added})
	if err := c.PutPendingChange(ctx, serverA, add); err != nil {
		t.Fatal(err)
	}
	removed := pending("chg_01jd00000000000000000000a4", domain.ChangeReady, "2026-11-28T12:03:00Z",
		domain.Op{Op: domain.OpRemove, EntryID: two.ID, BaseRev: two.Rev, Before: two})
	if err := c.PutPendingChange(ctx, serverA, removed); err != nil {
		t.Fatal(err)
	}
	old := pending("chg_01jd00000000000000000000a5", domain.ChangeRejected, "2026-11-28T11:00:00Z", setOp(one, &edited))
	if err := c.PutPendingChange(ctx, serverA, old); err != nil {
		t.Fatal(err)
	}

	overlay, err := c.Overlay(ctx)
	if err != nil {
		t.Fatal(err)
	}
	view, visible := overlay.Apply(one)
	if !visible || view.Status != domain.StatusPending || view.Title != "A pending title" ||
		overlay.Change(one.ID) != later.ID {
		t.Fatalf("pending set view = %+v", view)
	}
	// The overlay keeps the published revision.
	if view.Rev != one.Rev {
		t.Fatalf("pending rev = %q, want the published %q", view.Rev, one.Rev)
	}
	if got := pendingChangeOf(view); got != later.ID {
		t.Fatalf("pending_change = %q, want %q", got, later.ID)
	}
	if view.Content["body"] != "Body of Reflected cross-site scripting" {
		t.Fatalf("the later change did not win: %v", view.Content)
	}
	if got, ok := overlay.Add("pending-command"); !ok || got.ID != added.ID {
		t.Fatalf("pending add by slug = %v, %v", got, ok)
	}
	if got := overlay.Adds(); len(got) != 1 || got[0].ID != added.ID {
		t.Fatalf("pending adds = %v", got)
	}
	hidden, visible := overlay.Apply(two)
	if visible || hidden.Status != domain.StatusPending || pendingChangeOf(hidden) != removed.ID {
		t.Fatalf("pending remove = %v, %v", hidden, visible)
	}

	// A rejected change stops overlaying; the row and its reason stay.
	if got, err := c.PendingCount(ctx); err != nil || got != 4 {
		t.Fatalf("open changes = %d, %v", got, err)
	}
	if got, err := c.LocalChangeCount(ctx); err != nil || got != 5 {
		t.Fatalf("local changes = %d, %v", got, err)
	}
	if err := c.ApplyPendingUpdate(ctx, &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion, ID: later.ID,
		Status: domain.ChangeRejected, ReviewNote: "not now", UpdatedAt: "2026-11-28T13:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	overlay, err = c.Overlay(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if view, visible := overlay.Apply(one); !visible || view.Status != domain.StatusPending || pendingChangeOf(view) != first.ID {
		t.Fatalf("after rejection the earlier change should show: %v", view)
	}
	if rec, err := c.PendingChange(ctx, later.ID); err != nil || rec.ReviewNote != "not now" {
		t.Fatalf("rejected row = %+v, %v", rec, err)
	}

	// Applied removes the local change.
	if err := c.ApplyPendingUpdate(ctx, &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion, ID: first.ID,
		Status: domain.ChangeApplied, UpdatedAt: "2026-11-28T14:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PendingChange(ctx, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("applied change is still local: %v", err)
	}
	candidates, err := c.ChangeCandidates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, candidate := range candidates {
		ids = append(ids, candidate.Name)
	}
	if strings.Join(ids, ",") != removed.ID+","+add.ID {
		t.Fatalf("change candidates = %v", ids)
	}
}

func pendingChangeOf(e *domain.Entry) string {
	raw, ok := e.Extra["pending_change"]
	if !ok {
		return ""
	}
	return strings.Trim(string(raw), `"`)
}
