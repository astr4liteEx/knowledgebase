package cache

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// The client's own changes live in pending_changes and pending_ops until the
// server finishes with them. They are the one part of the cache that is not
// derived: knowledgebase submitted them, and a terminal rejection keeps its record so
// the author can read the reason. The overlay built from the open ones is a
// view only: it never changes a base revision and never writes an entry.
// See .design/11-client-cache-and-sync.md.

// PutPendingChange stores or replaces one of the client's changes and its
// ops, binding the cache to serverURL first if it is unbound.
func (c *Cache) PutPendingChange(ctx context.Context, serverURL string, change *domain.Change) error {
	if change == nil || change.ID == "" {
		return errors.New("cache: pending change has no id")
	}
	return c.write(ctx, func(tx *sql.Tx) error {
		if err := c.bind(ctx, tx, serverURL); err != nil {
			return err
		}
		if err := putPending(ctx, tx, change); err != nil {
			return err
		}
		return c.setMeta(ctx, tx, metaServerURL, serverURL)
	})
}

// ApplyPendingUpdate records what the server says about a change knowledgebase already
// holds locally. An applied change is done: its row goes, and the next sync
// brings the published entry. A rejected, withdrawn or stale one keeps its
// row (and the reason) but no longer overlays a read. A change the cache does
// not hold is left alone: it is not this client's.
func (c *Cache) ApplyPendingUpdate(ctx context.Context, change *domain.Change) error {
	if change == nil || change.ID == "" {
		return nil
	}
	// Most changes a reader sees are other authors' or already gone; a read
	// here keeps those out of a write transaction.
	var exists int
	err := c.db.QueryRowContext(ctx, "SELECT 1 FROM pending_changes WHERE id = ?", change.ID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return classify(c.path, err)
	}
	return c.write(ctx, func(tx *sql.Tx) error {
		var exists int
		err := tx.QueryRowContext(ctx, "SELECT 1 FROM pending_changes WHERE id = ?", change.ID).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if change.Status == domain.ChangeApplied {
			return deletePending(ctx, tx, change.ID)
		}
		return putPending(ctx, tx, change)
	})
}

// MarkPendingUnknown marks an open local change the server no longer lists.
// Its diff and reason stay for the author; it stops overlaying reads.
func (c *Cache) MarkPendingUnknown(ctx context.Context, id, updatedAt string) error {
	return c.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"UPDATE pending_changes SET status = ?, updated_at = ? WHERE id = ?",
			domain.ChangeUnknown, updatedAt, id)
		return err
	})
}

// DeletePendingChange forgets a local change, as knowledgebase cache clear does.
func (c *Cache) DeletePendingChange(ctx context.Context, id string) error {
	return c.write(ctx, func(tx *sql.Tx) error { return deletePending(ctx, tx, id) })
}

func putPending(ctx context.Context, tx *sql.Tx, change *domain.Change) error {
	data, err := json.Marshal(change)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO pending_changes (id, status, updated_at, data) VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET status = excluded.status, updated_at = excluded.updated_at, data = excluded.data`,
		change.ID, change.Status, change.UpdatedAt, string(data)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM pending_ops WHERE change_id = ?", change.ID); err != nil {
		return err
	}
	for ordinal, op := range change.Ops {
		opData, err := json.Marshal(op)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO pending_ops (change_id, ordinal, op, entry_id, data) VALUES (?, ?, ?, ?, ?)",
			change.ID, ordinal, op.Op, op.EntryID, string(opData)); err != nil {
			return err
		}
	}
	return nil
}

func deletePending(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM pending_ops WHERE change_id = ?", id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM pending_changes WHERE id = ?", id)
	return err
}

// PendingChanges returns every local change newest first, including the
// rejected and withdrawn records kept for the author.
func (c *Cache) PendingChanges(ctx context.Context) ([]*domain.Change, error) {
	return c.pending(ctx, "SELECT data FROM pending_changes ORDER BY updated_at DESC, id DESC")
}

// PendingChange returns one local change, or ErrNotFound.
func (c *Cache) PendingChange(ctx context.Context, id string) (*domain.Change, error) {
	var data string
	err := c.db.QueryRowContext(ctx, "SELECT data FROM pending_changes WHERE id = ?", id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, classify(c.path, err)
	}
	var change domain.Change
	if err := json.Unmarshal([]byte(data), &change); err != nil {
		return nil, fmt.Errorf("%w: %s: pending change %s: %v", ErrCorrupt, c.path, id, err)
	}
	return &change, nil
}

// OpenPending returns the local changes whose overlay still applies, in the
// order they were last updated: a later change's op wins over an earlier
// one's for the same entry.
func (c *Cache) OpenPending(ctx context.Context) ([]*domain.Change, error) {
	open := make([]string, 0, 6)
	for _, status := range []domain.ChangeStatus{
		domain.ChangePending, domain.ChangeChecking, domain.ChangeReady,
		domain.ChangeBlocked, domain.ChangeFailed, domain.ChangeApproved,
	} {
		open = append(open, string(status))
	}
	return c.pending(ctx, "SELECT data FROM pending_changes WHERE status IN ("+
		placeholders(len(open))+") ORDER BY updated_at, id", stringsToAny(open)...)
}

func (c *Cache) pending(ctx context.Context, query string, args ...any) ([]*domain.Change, error) {
	datas, err := c.strings(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Change, 0, len(datas))
	for _, data := range datas {
		var change domain.Change
		if err := json.Unmarshal([]byte(data), &change); err != nil {
			return nil, fmt.Errorf("%w: %s: a pending change row: %v", ErrCorrupt, c.path, err)
		}
		out = append(out, &change)
	}
	return out, nil
}

func stringsToAny(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

// LocalChangeCount is every local change row, open or finished; knowledgebase cache
// clear uses it so no record is deleted without asking.
func (c *Cache) LocalChangeCount(ctx context.Context) (int, error) {
	var n int
	err := c.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM pending_changes").Scan(&n)
	return n, classify(c.path, err)
}

// ChangeCandidates are the open local change IDs, newest first, with the
// entry slug they touch, for shell completion.
func (c *Cache) ChangeCandidates(ctx context.Context) ([]Candidate, error) {
	changes, err := c.OpenPending(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(changes))
	for i := len(changes) - 1; i >= 0; i-- {
		change := changes[i]
		help := string(change.Status)
		if len(change.Ops) > 0 {
			if change.Ops[0].After != nil {
				help += " " + change.Ops[0].After.Slug
			} else if change.Ops[0].Before != nil {
				help += " " + change.Ops[0].Before.Slug
			}
		}
		out = append(out, Candidate{Name: change.ID, Help: help})
	}
	return out, nil
}

// Overlay is the client's own open changes applied to reads. It holds views,
// not entries: nothing here is written to the entries table or sent to the
// server.
type Overlay struct {
	// views is each touched entry's pending view, by entry ID.
	views map[string]*domain.Entry
	// removed is an entry a pending remove hides, with its change ID.
	removed map[string]string
	// kinds is the last op that touched each entry.
	kinds map[string]domain.OpKind
	// changes is the change that last touched each entry.
	changes map[string]string
	// slugs finds a pending add by slug.
	slugs map[string]string
	// added keeps pending adds in application order.
	added []string
}

// Overlay builds the view of the client's open changes.
func (c *Cache) Overlay(ctx context.Context) (*Overlay, error) {
	changes, err := c.OpenPending(ctx)
	if err != nil {
		return nil, err
	}
	o := &Overlay{
		views: map[string]*domain.Entry{}, removed: map[string]string{},
		kinds: map[string]domain.OpKind{}, changes: map[string]string{},
		slugs: map[string]string{},
	}
	for _, change := range changes {
		for _, op := range change.Ops {
			switch op.Op {
			case domain.OpAdd:
				if op.After == nil {
					continue
				}
				view := pendingView(op.After, change.ID)
				o.views[view.ID] = view
				o.kinds[view.ID] = domain.OpAdd
				o.changes[view.ID] = change.ID
				o.slugs[view.Slug] = view.ID
				o.added = append(o.added, view.ID)
				delete(o.removed, view.ID)
			case domain.OpSet:
				if op.After == nil {
					continue
				}
				view := pendingView(op.After, change.ID)
				o.views[view.ID] = view
				o.kinds[view.ID] = domain.OpSet
				o.changes[view.ID] = change.ID
				delete(o.removed, view.ID)
			case domain.OpRemove:
				if view := o.views[op.EntryID]; view != nil {
					delete(o.slugs, view.Slug)
				}
				delete(o.views, op.EntryID)
				delete(o.changes, op.EntryID)
				o.kinds[op.EntryID] = domain.OpRemove
				o.removed[op.EntryID] = change.ID
			}
		}
	}
	return o, nil
}

// pendingView marks a copy of an entry as the overlay's.
func pendingView(e *domain.Entry, changeID string) *domain.Entry {
	out := *e
	out.Status = domain.StatusPending
	out.Extra = make(map[string]json.RawMessage, len(e.Extra)+1)
	for name, value := range e.Extra {
		out.Extra[name] = value
	}
	out.Extra["pending_change"] = json.RawMessage(`"` + changeID + `"`)
	return &out
}

// Apply returns the view of e and whether it is visible. The view keeps the
// published revision: an overlay is a view, never a new base. A pending
// remove hides the entry; its change is still named, for --status pending.
func (o *Overlay) Apply(e *domain.Entry) (*domain.Entry, bool) {
	if o == nil || e == nil {
		return e, true
	}
	if change, hidden := o.removed[e.ID]; hidden {
		view := pendingView(e, change)
		return view, false
	}
	if view, ok := o.views[e.ID]; ok {
		view.Rev = e.Rev
		if view.CreatedAt == "" {
			view.CreatedAt = e.CreatedAt
		}
		if view.UpdatedAt == "" {
			view.UpdatedAt = e.UpdatedAt
		}
		return view, true
	}
	return e, true
}

// Has reports whether the overlay touches an entry at all, including a
// pending remove.
func (o *Overlay) Has(id string) bool {
	if o == nil {
		return false
	}
	if _, ok := o.views[id]; ok {
		return true
	}
	_, ok := o.removed[id]
	return ok
}

// Kind is the last op the overlay applied to an entry: add, set or remove.
func (o *Overlay) Kind(id string) domain.OpKind {
	if o == nil {
		return ""
	}
	return o.kinds[id]
}

// Change is the change that last touched an entry.
func (o *Overlay) Change(id string) string {
	if o == nil {
		return ""
	}
	if change, ok := o.changes[id]; ok {
		return change
	}
	return o.removed[id]
}

// Add returns a pending add by ID or slug.
func (o *Overlay) Add(idOrSlug string) (*domain.Entry, bool) {
	if o == nil {
		return nil, false
	}
	if view, ok := o.views[idOrSlug]; ok {
		return view, true
	}
	if id, ok := o.slugs[idOrSlug]; ok {
		if view, ok := o.views[id]; ok {
			return view, true
		}
	}
	return nil, false
}

// Adds is every pending add still visible, in application order. The caller
// sorts and filters them as the read does.
func (o *Overlay) Adds() []*domain.Entry {
	if o == nil {
		return nil
	}
	out := make([]*domain.Entry, 0, len(o.added))
	seen := map[string]bool{}
	for _, id := range o.added {
		if seen[id] {
			continue
		}
		seen[id] = true
		if _, removed := o.removed[id]; removed {
			continue
		}
		if view, ok := o.views[id]; ok {
			out = append(out, view)
		}
	}
	return out
}

// PendingIDs is every entry the overlay touches, sorted.
func (o *Overlay) PendingIDs() []string {
	if o == nil {
		return nil
	}
	seen := map[string]bool{}
	for id := range o.views {
		seen[id] = true
	}
	for id := range o.removed {
		seen[id] = true
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
