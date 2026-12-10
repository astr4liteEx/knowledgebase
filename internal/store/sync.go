package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strconv"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// SyncType is one changed type and its sync sequence.
type SyncType struct {
	Type       *domain.Type
	UpdatedSeq int64
}

// SyncKey is one changed key definition and its sync sequence.
type SyncKey struct {
	Key        *domain.KeyDef
	UpdatedSeq int64
}

// SyncEntry is one published entry and its sync sequence.
type SyncEntry struct {
	Entry      *domain.Entry
	UpdatedSeq int64
}

// SyncDeleted is one tombstone the client must remove.
type SyncDeleted struct {
	ID  string
	Seq int64
}

// SyncDeletedDefinition is a deleted type or key name and its sequence.
type SyncDeletedDefinition struct {
	Name string
	Seq  int64
}

// SyncBatch is one delta or full-snapshot batch. More says to call again with
// Cursor. A sequence boundary is returned whole, so a batch may exceed limit
// by at most the ops in one change.
type SyncBatch struct {
	Cursor       int64
	More         bool
	Types        []SyncType
	Keys         []SyncKey
	Entries      []SyncEntry
	Deleted      []SyncDeleted
	DeletedTypes []SyncDeletedDefinition
	DeletedKeys  []SyncDeletedDefinition
}

type syncItem struct {
	seq  int64
	kind int // 0 type, 1 key, 2 entry, 3 deleted entry, 4 deleted type, 5 deleted key
	id   string
}

// Sync returns rows changed after since, in sequence order. since=0 starts a
// full sync of types, keys and published entries. rowLimit defaults to 2000 and
// is capped at 5000.
//
// One read transaction holds the batch, so a change committing meanwhile is
// either wholly in it or wholly after its cursor; with separate reads a
// change touching a type and an entry could be half seen, and the half
// missed would never come. The last batch (More false) ends at the store's
// cursor, not the newest row it returned. Only the first since=0 batch omits
// entry tombstones: continuation batches are deltas and can include them,
// including a deletion committed between pages. Definition tombstones are
// included even in the first batch to repair read-throughs.
func (s *Store) Sync(ctx context.Context, since int64, rowLimit int) (*SyncBatch, error) {
	if since < 0 {
		since = 0
	}
	if rowLimit <= 0 {
		rowLimit = 2000
	}
	if rowLimit > 5000 {
		rowLimit = 5000
	}
	full := since == 0
	batch := &SyncBatch{Cursor: since, Types: []SyncType{}, Keys: []SyncKey{}, Entries: []SyncEntry{}, Deleted: []SyncDeleted{},
		DeletedTypes: []SyncDeletedDefinition{}, DeletedKeys: []SyncDeletedDefinition{}}

	tx, err := s.read.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	typeRows, err := tx.QueryContext(ctx, "SELECT name, updated_seq, data FROM types WHERE updated_seq > ?", since)
	if err != nil {
		return nil, err
	}
	typeData := make(map[string]string)
	var items []syncItem
	for typeRows.Next() {
		var name, data string
		var seq int64
		if err := typeRows.Scan(&name, &seq, &data); err != nil {
			typeRows.Close()
			return nil, err
		}
		typeData[name] = data
		items = append(items, syncItem{seq: seq, kind: 0, id: name})
	}
	if err := typeRows.Err(); err != nil {
		typeRows.Close()
		return nil, err
	}
	typeRows.Close()

	keyRows, err := tx.QueryContext(ctx, "SELECT name, updated_seq, data FROM key_defs WHERE updated_seq > ?", since)
	if err != nil {
		return nil, err
	}
	keyData := make(map[string]string)
	for keyRows.Next() {
		var name, data string
		var seq int64
		if err := keyRows.Scan(&name, &seq, &data); err != nil {
			keyRows.Close()
			return nil, err
		}
		keyData[name] = data
		items = append(items, syncItem{seq: seq, kind: 1, id: name})
	}
	if err := keyRows.Err(); err != nil {
		keyRows.Close()
		return nil, err
	}
	keyRows.Close()

	entryRows, err := tx.QueryContext(ctx, "SELECT id, status, updated_seq, data FROM entries WHERE updated_seq > ?", since)
	if err != nil {
		return nil, err
	}
	entryData := make(map[string]string)
	entryStatus := make(map[string]string)
	for entryRows.Next() {
		var id, status, data string
		var seq int64
		if err := entryRows.Scan(&id, &status, &seq, &data); err != nil {
			entryRows.Close()
			return nil, err
		}
		entryData[id] = data
		entryStatus[id] = status
		if full && status == string(domain.StatusDeleted) {
			continue
		}
		kind := 2
		if status == string(domain.StatusDeleted) {
			kind = 3
		}
		items = append(items, syncItem{seq: seq, kind: kind, id: id})
	}
	if err := entryRows.Err(); err != nil {
		entryRows.Close()
		return nil, err
	}
	entryRows.Close()

	deletedRows, err := tx.QueryContext(ctx, "SELECT kind, name, seq FROM definition_tombstones WHERE seq > ?", since)
	if err != nil {
		return nil, err
	}
	for deletedRows.Next() {
		var kind, name string
		var seq int64
		if err := deletedRows.Scan(&kind, &name, &seq); err != nil {
			deletedRows.Close()
			return nil, err
		}
		itemKind := 4
		if kind == "key" {
			itemKind = 5
		}
		items = append(items, syncItem{seq: seq, kind: itemKind, id: name})
	}
	if err := deletedRows.Err(); err != nil {
		deletedRows.Close()
		return nil, err
	}
	deletedRows.Close()

	sort.Slice(items, func(i, j int) bool {
		if items[i].seq != items[j].seq {
			return items[i].seq < items[j].seq
		}
		if items[i].kind != items[j].kind {
			return items[i].kind < items[j].kind
		}
		return items[i].id < items[j].id
	})
	more := false
	if len(items) > rowLimit {
		original := len(items)
		cut := rowLimit
		for cut < len(items) && items[cut].seq == items[cut-1].seq {
			cut++
		}
		items = items[:cut]
		more = cut < original
	}
	for _, item := range items {
		batch.Cursor = item.seq
		switch item.kind {
		case 0:
			var typ domain.Type
			if err := json.Unmarshal([]byte(typeData[item.id]), &typ); err != nil {
				return nil, err
			}
			batch.Types = append(batch.Types, SyncType{Type: &typ, UpdatedSeq: item.seq})
		case 1:
			var key domain.KeyDef
			if err := json.Unmarshal([]byte(keyData[item.id]), &key); err != nil {
				return nil, err
			}
			batch.Keys = append(batch.Keys, SyncKey{Key: &key, UpdatedSeq: item.seq})
		case 2:
			var entry domain.Entry
			if err := json.Unmarshal([]byte(entryData[item.id]), &entry); err != nil {
				return nil, err
			}
			batch.Entries = append(batch.Entries, SyncEntry{Entry: &entry, UpdatedSeq: item.seq})
		case 3:
			batch.Deleted = append(batch.Deleted, SyncDeleted{ID: item.id, Seq: item.seq})
		case 4:
			batch.DeletedTypes = append(batch.DeletedTypes, SyncDeletedDefinition{Name: item.id, Seq: item.seq})
		case 5:
			batch.DeletedKeys = append(batch.DeletedKeys, SyncDeletedDefinition{Name: item.id, Seq: item.seq})
		}
	}
	batch.More = more
	if !more {
		current, err := nextCursor(ctx, tx)
		if err != nil {
			return nil, err
		}
		batch.Cursor = max(batch.Cursor, current)
	}
	return batch, nil
}

// nextCursor reads the store's sync cursor inside a transaction.
func nextCursor(ctx context.Context, tx *sql.Tx) (int64, error) {
	var value string
	err := tx.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = 'cursor'").Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(value, 10, 64)
}
