package cache

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/search"
)

// Two copies of one object meet when a sync or an online read writes what
// the cache already holds. The newer one stays:
//
//   - the same rev is the same content: keep it, and learn its sequence;
//   - when both sequences are known, the higher wins;
//   - otherwise the later updated_at wins, and on a tie a synced copy beats
//     a read, so a read never replaces what a sync wrote in the same second;
//   - a read never brings back an entry the cache holds a tombstone for;
//     only a sync of a later sequence does (a revert).
//
// A read (sequence 0) cannot tell its age, so these rules keep any mistake
// in the direction the next sync repairs: the change it missed has a
// sequence above the cursor and arrives then.
type copyInfo struct {
	rev        string
	seq        int64
	updatedAt  string
	deleted    bool
	deletedSeq int64
}

func newer(cached *copyInfo, incoming copyInfo) bool {
	switch {
	case cached == nil:
		return true
	case cached.deleted:
		return incoming.seq > 0 && incoming.seq > cached.deletedSeq
	case cached.rev == incoming.rev:
		return false
	case cached.seq > 0 && incoming.seq > 0:
		return incoming.seq > cached.seq
	case incoming.updatedAt > cached.updatedAt:
		return true
	case incoming.updatedAt < cached.updatedAt:
		return false
	}
	return !(cached.seq > 0 && incoming.seq == 0)
}

// Counts is what one sync batch brought.
type Counts struct {
	Types, Keys, Entries, Deleted int
}

// ApplyBatch writes one sync batch, which was fetched with since, in one
// transaction and moves the cursor to the batch's, so an interrupted sync
// resumes from the last batch that committed. reset empties the synced
// tables first, in the same transaction, for knowledgebase sync --full: until the first
// batch commits, the old cache stays as it was, and then the cursor is the
// batch's. Pending changes are never touched.
//
// Several knowledgebase processes may sync one cache at once, such as two knowledgebase sync
// --watch. Rows are already kept by sequence; the cursor only moves forward,
// and only when since is at or below the stored cursor, so it never claims
// rows the cache missed: everything at or below it is always in the cache.
func (c *Cache) ApplyBatch(ctx context.Context, serverURL string, since int64, batch *api.SyncResponse, reset bool) (Counts, error) {
	var counts Counts
	err := c.write(ctx, func(tx *sql.Tx) error {
		if err := c.bind(ctx, tx, serverURL); err != nil {
			return err
		}
		if reset {
			if err := c.clearSynced(ctx, tx); err != nil {
				return err
			}
		} else {
			needsFull, err := c.meta(ctx, tx, metaDefinitionsNeedFullSync)
			if err != nil {
				return err
			}
			if needsFull == "1" {
				return ErrDefinitionsNeedFullSync
			}
		}
		w := c.writer(tx)
		defer w.close()
		for _, t := range batch.Types {
			if t.Record == nil {
				return errNullRecord
			}
			if err := checkRecord(t.Record.Kind, t.Record.SchemaVersion, domain.KindType); err != nil {
				return err
			}
			if err := w.putType(ctx, t.Record, t.UpdatedSeq); err != nil {
				return err
			}
			counts.Types++
		}
		for _, k := range batch.Keys {
			if k.Record == nil {
				return errNullRecord
			}
			if err := checkRecord(k.Record.Kind, k.Record.SchemaVersion, domain.KindKey); err != nil {
				return err
			}
			if err := w.putKey(ctx, k.Record, k.UpdatedSeq); err != nil {
				return err
			}
			counts.Keys++
		}
		for _, d := range batch.DeletedTypes {
			if !domain.IsSlug(d.Name) || d.Seq <= 0 || d.Seq > batch.Cursor {
				return fmt.Errorf("invalid type tombstone %q at sequence %d", d.Name, d.Seq)
			}
			if err := w.deleteDefinition(ctx, "type", d.Name, d.Seq); err != nil {
				return err
			}
		}
		for _, d := range batch.DeletedKeys {
			key := &domain.KeyDef{Kind: domain.KindKey, SchemaVersion: domain.SchemaVersion, Name: d.Name}
			if domain.ValidateKeyDef(key).HasErrors() || d.Seq <= 0 || d.Seq > batch.Cursor {
				return fmt.Errorf("invalid key tombstone %q at sequence %d", d.Name, d.Seq)
			}
			if err := w.deleteDefinition(ctx, "key", d.Name, d.Seq); err != nil {
				return err
			}
		}
		for _, e := range batch.Entries {
			if e.Record == nil {
				return errNullRecord
			}
			if err := checkRecord(e.Record.Kind, e.Record.SchemaVersion, domain.KindEntry); err != nil {
				return err
			}
			if err := w.putEntry(ctx, e.Record, e.UpdatedSeq); err != nil {
				return err
			}
			counts.Entries++
		}
		for _, d := range batch.Deleted {
			if !domain.IsEntryID(d.ID) {
				return fmt.Errorf("sync tombstone %q is not an entry ID", d.ID)
			}
			if err := w.deleteEntry(ctx, d.ID, d.Seq); err != nil {
				return err
			}
			counts.Deleted++
		}
		if !reset {
			value, err := c.meta(ctx, tx, metaCursor)
			if err != nil {
				return err
			}
			stored, _ := strconv.ParseInt(value, 10, 64)
			if since > stored || batch.Cursor <= stored {
				// Another sync moved the cursor meanwhile: it already covers
				// this batch, or this batch does not continue from it.
				return nil
			}
		}
		return c.setMeta(ctx, tx, metaCursor, strconv.FormatInt(batch.Cursor, 10))
	})
	return counts, err
}

// checkRecord refuses a record of another kind or schema version: the
// server is newer than this knowledgebase, which must not guess what it means.
func checkRecord(kind string, version int, want string) error {
	if kind != want {
		return fmt.Errorf("sync sent a %q record where a %s belongs", kind, want)
	}
	return domain.CheckSchemaVersion(kind, version)
}

var errNullRecord = errors.New("sync sent a null record")

// FinishSync records that a sync reached the server's cursor at now.
func (c *Cache) FinishSync(ctx context.Context, now time.Time) error {
	return c.write(ctx, func(tx *sql.Tx) error {
		return c.setMeta(ctx, tx, metaLastSync, now.UTC().Format(time.RFC3339))
	})
}

// PutEntries writes entries an online read returned, binding the cache to
// serverURL first if it is unbound. It never moves the cursor.
func (c *Cache) PutEntries(ctx context.Context, serverURL string, entries []*domain.Entry) error {
	if len(entries) == 0 {
		return nil
	}
	return c.write(ctx, func(tx *sql.Tx) error {
		if err := c.bind(ctx, tx, serverURL); err != nil {
			return err
		}
		w := c.writer(tx)
		defer w.close()
		for _, e := range entries {
			if e == nil {
				continue
			}
			if err := w.putEntry(ctx, e, 0); err != nil {
				return err
			}
		}
		return nil
	})
}

// PutTypes writes types an online read returned.
func (c *Cache) PutTypes(ctx context.Context, serverURL string, types []*domain.Type) error {
	if len(types) == 0 {
		return nil
	}
	return c.write(ctx, func(tx *sql.Tx) error {
		if err := c.bind(ctx, tx, serverURL); err != nil {
			return err
		}
		w := c.writer(tx)
		defer w.close()
		for _, t := range types {
			if t == nil {
				continue
			}
			if err := w.putType(ctx, t, 0); err != nil {
				return err
			}
		}
		return nil
	})
}

// PutKeys writes key definitions an online read returned.
func (c *Cache) PutKeys(ctx context.Context, serverURL string, keys []*domain.KeyDef) error {
	if len(keys) == 0 {
		return nil
	}
	return c.write(ctx, func(tx *sql.Tx) error {
		if err := c.bind(ctx, tx, serverURL); err != nil {
			return err
		}
		w := c.writer(tx)
		defer w.close()
		for _, k := range keys {
			if k == nil {
				continue
			}
			if err := w.putKey(ctx, k, 0); err != nil {
				return err
			}
		}
		return nil
	})
}

// PutHistory keeps revisions an online knowledgebase entry history returned.
// Revisions never change, so each is written as it came.
func (c *Cache) PutHistory(ctx context.Context, serverURL string, revisions []domain.Revision) error {
	if len(revisions) == 0 {
		return nil
	}
	return c.write(ctx, func(tx *sql.Tx) error {
		if err := c.bind(ctx, tx, serverURL); err != nil {
			return err
		}
		for _, r := range revisions {
			data, err := json.Marshal(r)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO revisions (entry_id, sequence, rev, data) VALUES (?, ?, ?, ?)
				 ON CONFLICT(entry_id, sequence, rev) DO UPDATE SET data = excluded.data`,
				r.EntryID, r.Sequence, r.Rev, string(data)); err != nil {
				return err
			}
		}
		return nil
	})
}

// writer holds a transaction's prepared statements: a full sync writes
// thousands of rows, and preparing each statement once keeps it fast.
type writer struct {
	c     *Cache
	tx    *sql.Tx
	stmts map[string]*sql.Stmt
}

func (c *Cache) writer(tx *sql.Tx) *writer {
	return &writer{c: c, tx: tx, stmts: map[string]*sql.Stmt{}}
}

func (w *writer) close() {
	for _, s := range w.stmts {
		s.Close()
	}
}

func (w *writer) exec(ctx context.Context, query string, args ...any) error {
	stmt, ok := w.stmts[query]
	if !ok {
		var err error
		if stmt, err = w.tx.PrepareContext(ctx, query); err != nil {
			return err
		}
		w.stmts[query] = stmt
	}
	_, err := stmt.ExecContext(ctx, args...)
	return err
}

func (w *writer) queryRow(ctx context.Context, query string, args ...any) *sql.Row {
	stmt, ok := w.stmts[query]
	if !ok {
		var err error
		if stmt, err = w.tx.PrepareContext(ctx, query); err != nil {
			// The row carries no error of its own; QueryRowContext on the
			// transaction reports the same failure when scanned.
			return w.tx.QueryRowContext(ctx, query, args...)
		}
		w.stmts[query] = stmt
	}
	return stmt.QueryRowContext(ctx, args...)
}

func (w *writer) cachedEntry(ctx context.Context, id string) (*copyInfo, error) {
	var info copyInfo
	var status string
	var deletedSeq sql.NullInt64
	err := w.queryRow(ctx, "SELECT rev, updated_seq, updated_at, status, deleted_seq FROM entries WHERE id = ?", id).
		Scan(&info.rev, &info.seq, &info.updatedAt, &status, &deletedSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	info.deleted = status == string(domain.StatusDeleted)
	info.deletedSeq = deletedSeq.Int64
	return &info, nil
}

// putEntry writes one published entry and its tag, key, link and search
// rows, when it is newer than the cached copy. seq is 0 for a read.
func (w *writer) putEntry(ctx context.Context, e *domain.Entry, seq int64) error {
	if e.Status == domain.StatusDeleted {
		return w.deleteEntry(ctx, e.ID, seq)
	}
	cached, err := w.cachedEntry(ctx, e.ID)
	if err != nil {
		return err
	}
	incoming := copyInfo{rev: e.Rev, seq: seq, updatedAt: e.UpdatedAt}
	if !newer(cached, incoming) {
		if cached != nil && !cached.deleted && cached.rev == e.Rev && seq > cached.seq {
			return w.exec(ctx, "UPDATE entries SET updated_seq = ? WHERE id = ?", seq, e.ID)
		}
		return nil
	}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	body := search.Body(e)
	if err := w.exec(ctx, `
		INSERT INTO entries (id, type, slug, status, rev, updated_seq, deleted_seq, title, summary, search_body, updated_at, data)
		VALUES (?, ?, ?, 'published', ?, ?, NULL, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			type = excluded.type, slug = excluded.slug, status = excluded.status,
			rev = excluded.rev, updated_seq = excluded.updated_seq, deleted_seq = NULL,
			title = excluded.title, summary = excluded.summary,
			search_body = excluded.search_body, updated_at = excluded.updated_at,
			data = excluded.data`,
		e.ID, e.Type, e.Slug, e.Rev, seq, e.Title, e.Summary, body, e.UpdatedAt, string(data)); err != nil {
		return err
	}
	// Only a published copy has tag, key, link and search rows to replace;
	// a full sync writes into empty tables and skips this.
	if cached != nil && !cached.deleted {
		if err := w.dropIndexRows(ctx, e.ID); err != nil {
			return err
		}
	}
	for _, tag := range e.Tags {
		if err := w.exec(ctx, "INSERT OR IGNORE INTO entry_tags (tag, entry_id) VALUES (?, ?)", tag, e.ID); err != nil {
			return err
		}
	}
	for _, kv := range e.KeyValues() {
		if err := w.exec(ctx, "INSERT OR IGNORE INTO entry_keys (key_name, value, entry_id) VALUES (?, ?, ?)", kv.Name, kv.Value, e.ID); err != nil {
			return err
		}
	}
	for _, link := range e.Links {
		if err := w.exec(ctx, "INSERT OR IGNORE INTO entry_links (from_id, relation, to_id) VALUES (?, ?, ?)", e.ID, link.Relation, link.Target); err != nil {
			return err
		}
	}
	if w.c.fts {
		// The search row shares the entry row's rowid, so it is found and
		// replaced by key; entry_id is UNINDEXED and would mean a scan.
		return w.exec(ctx, `INSERT INTO entries_fts (rowid, entry_id, title, summary, body, tags, keys)
			SELECT rowid, ?, ?, ?, ?, ?, ? FROM entries WHERE id = ?`,
			e.ID, e.Title, e.Summary, body, search.Tags(e), search.Keys(e), e.ID)
	}
	return nil
}

func (w *writer) dropIndexRows(ctx context.Context, id string) error {
	for _, query := range []string{
		"DELETE FROM entry_tags WHERE entry_id = ?",
		"DELETE FROM entry_keys WHERE entry_id = ?",
		"DELETE FROM entry_links WHERE from_id = ?",
	} {
		if err := w.exec(ctx, query, id); err != nil {
			return err
		}
	}
	if w.c.fts {
		return w.exec(ctx, "DELETE FROM entries_fts WHERE rowid = (SELECT rowid FROM entries WHERE id = ?)", id)
	}
	return nil
}

// deleteEntry applies a tombstone. The row stays, marked deleted, so a read
// that started before the deletion cannot bring the entry back; an entry
// the cache never held gets a bare tombstone for the same reason.
func (w *writer) deleteEntry(ctx context.Context, id string, seq int64) error {
	cached, err := w.cachedEntry(ctx, id)
	if err != nil {
		return err
	}
	switch {
	case cached == nil:
		data, _ := json.Marshal(map[string]any{"id": id, "status": domain.StatusDeleted})
		return w.exec(ctx, `
			INSERT INTO entries (id, type, slug, status, rev, updated_seq, deleted_seq, title, summary, search_body, updated_at, data)
			VALUES (?, '', '', 'deleted', '', ?, ?, '', '', '', '', ?)`, id, seq, seq, string(data))
	case cached.deleted:
		if seq > cached.deletedSeq {
			return w.exec(ctx, "UPDATE entries SET deleted_seq = ?, updated_seq = ? WHERE id = ?", seq, seq, id)
		}
		return nil
	case cached.seq > 0 && cached.seq > seq:
		// Published again after this deletion (a revert the cache already
		// holds).
		return nil
	}
	if err := w.exec(ctx, "UPDATE entries SET status = 'deleted', deleted_seq = ?, updated_seq = ? WHERE id = ?", seq, seq, id); err != nil {
		return err
	}
	return w.dropIndexRows(ctx, id)
}

func (w *writer) putType(ctx context.Context, t *domain.Type, seq int64) error {
	allowed, err := w.definitionAfterTombstone(ctx, "type", t.Name, seq)
	if err != nil || !allowed {
		return err
	}
	cached, err := w.cachedConfig(ctx, "SELECT rev, updated_seq, updated_at FROM types WHERE name = ?", t.Name)
	if err != nil {
		return err
	}
	incoming := copyInfo{rev: t.Rev, seq: seq, updatedAt: t.UpdatedAt}
	if !newer(cached, incoming) {
		if cached != nil && cached.rev == t.Rev && seq > cached.seq {
			return w.exec(ctx, "UPDATE types SET updated_seq = ? WHERE name = ?", seq, t.Name)
		}
		return nil
	}
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return w.exec(ctx, `
		INSERT INTO types (name, rev, updated_seq, updated_at, data) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET rev = excluded.rev, updated_seq = excluded.updated_seq,
			updated_at = excluded.updated_at, data = excluded.data`,
		t.Name, t.Rev, seq, t.UpdatedAt, string(data))
}

// putKey writes a key definition. Key definitions carry no time, so a read
// never replaces a synced copy that differs; the next sync brings the
// change it saw.
func (w *writer) putKey(ctx context.Context, k *domain.KeyDef, seq int64) error {
	allowed, err := w.definitionAfterTombstone(ctx, "key", k.Name, seq)
	if err != nil || !allowed {
		return err
	}
	cached, err := w.cachedConfig(ctx, "SELECT rev, updated_seq, '' FROM keys WHERE name = ?", k.Name)
	if err != nil {
		return err
	}
	incoming := copyInfo{rev: k.Rev, seq: seq}
	if !newer(cached, incoming) {
		if cached != nil && cached.rev == k.Rev && seq > cached.seq {
			return w.exec(ctx, "UPDATE keys SET updated_seq = ? WHERE name = ?", seq, k.Name)
		}
		return nil
	}
	data, err := json.Marshal(k)
	if err != nil {
		return err
	}
	return w.exec(ctx, `
		INSERT INTO keys (name, rev, updated_seq, data) VALUES (?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET rev = excluded.rev, updated_seq = excluded.updated_seq, data = excluded.data`,
		k.Name, k.Rev, seq, string(data))
}

// definitionAfterTombstone allows only a later sync, never a read-through,
// to recreate a definition after a known deletion.
func (w *writer) definitionAfterTombstone(ctx context.Context, kind, name string, seq int64) (bool, error) {
	var deletedSeq int64
	err := w.queryRow(ctx, "SELECT seq FROM definition_tombstones WHERE kind = ? AND name = ?", kind, name).Scan(&deletedSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if seq <= deletedSeq {
		return false, nil
	}
	return true, w.exec(ctx, "DELETE FROM definition_tombstones WHERE kind = ? AND name = ?", kind, name)
}

// deleteDefinition keeps the newest version when batches or reads overlap.
func (w *writer) deleteDefinition(ctx context.Context, kind, name string, seq int64) error {
	table := "types"
	if kind == "key" {
		table = "keys"
	}
	var current int64
	err := w.queryRow(ctx, "SELECT updated_seq FROM "+table+" WHERE name = ?", name).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && current > seq {
		return nil
	}
	var deletedSeq int64
	err = w.queryRow(ctx, "SELECT seq FROM definition_tombstones WHERE kind = ? AND name = ?", kind, name).Scan(&deletedSeq)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && deletedSeq >= seq {
		return nil
	}
	if err := w.exec(ctx, "DELETE FROM "+table+" WHERE name = ?", name); err != nil {
		return err
	}
	return w.exec(ctx, `INSERT INTO definition_tombstones (kind, name, seq) VALUES (?, ?, ?)
		ON CONFLICT(kind, name) DO UPDATE SET seq = excluded.seq`, kind, name, seq)
}

func (w *writer) cachedConfig(ctx context.Context, query, name string) (*copyInfo, error) {
	var info copyInfo
	err := w.queryRow(ctx, query, name).Scan(&info.rev, &info.seq, &info.updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &info, nil
}
