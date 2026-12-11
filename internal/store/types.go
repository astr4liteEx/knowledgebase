package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// PutType creates or replaces a type. A create needs an empty baseRev; an
// update needs the current revision. The store validates against the domain
// and writes an audit row.
func (s *Store) PutType(ctx context.Context, typ *domain.Type, baseRev string, actor Actor) (*domain.Type, error) {
	if typ == nil {
		return nil, fmt.Errorf("%w: null type", ErrInvalid)
	}
	now := s.nowString()
	err := s.withWrite(ctx, func(conn *sql.Conn) error {
		var oldRev, oldData string
		rowErr := conn.QueryRowContext(ctx, "SELECT rev, data FROM types WHERE name = ?", typ.Name).Scan(&oldRev, &oldData)
		exists := rowErr == nil
		if rowErr != nil && !errors.Is(rowErr, sql.ErrNoRows) {
			return rowErr
		}
		switch {
		case exists && baseRev == "":
			return fmt.Errorf("%w: type %q", ErrExists, typ.Name)
		case exists && baseRev != oldRev:
			return &StaleError{Target: "type " + typ.Name, Want: baseRev, Have: oldRev}
		case !exists && baseRev != "":
			return fmt.Errorf("%w: type %q", ErrNotFound, typ.Name)
		}

		typ.UpdatedAt = now
		typ.Rev = ""
		world, err := snapshot(ctx, conn)
		if err != nil {
			return err
		}
		world.AddType(typ)
		if p := domain.ValidateType(typ, world); p.HasErrors() {
			return validationError(p)
		}
		// A type edit must not invalidate published data.
		ids := make([]string, 0, len(world.Entries))
		for id := range world.Entries {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		var entryProblems domain.Problems
		for _, id := range ids {
			entry := world.Entries[id]
			if entry.Type != typ.Name || entry.Status != domain.StatusPublished {
				continue
			}
			entryProblems = append(entryProblems, domain.ValidateEntry(entry, world)...)
		}
		if entryProblems.HasErrors() {
			return validationError(entryProblems)
		}
		return storeTypeTx(ctx, conn, typ, exists, oldRev, oldData, actor, now)
	})
	if err != nil {
		return nil, err
	}
	return typ, nil
}

// storeTypeTx computes a validated type's revision and writes its row, key
// bindings, sync sequence and audit record inside the caller's transaction.
// typ.UpdatedAt must already be set.
func storeTypeTx(ctx context.Context, conn *sql.Conn, typ *domain.Type, exists bool, oldRev, oldData string, actor Actor, now string) error {
	typ.Rev = ""
	rev, err := domain.ComputeTypeRev(typ)
	if err != nil {
		return err
	}
	typ.Rev = rev
	data, err := json.Marshal(typ)
	if err != nil {
		return err
	}
	seq, err := nextSeq(ctx, conn)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `
		INSERT INTO types (name, rev, updated_seq, updated_at, data)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			rev = excluded.rev,
			updated_seq = excluded.updated_seq,
			updated_at = excluded.updated_at,
			data = excluded.data`,
		typ.Name, typ.Rev, seq, typ.UpdatedAt, string(data))
	if err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM definition_tombstones WHERE kind = 'type' AND name = ?", typ.Name); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM type_keys WHERE type_name = ?", typ.Name); err != nil {
		return err
	}
	for _, binding := range typ.Keys {
		if _, err := conn.ExecContext(ctx,
			"INSERT INTO type_keys (type_name, key_name) VALUES (?, ?)",
			typ.Name, binding.Name); err != nil {
			return err
		}
	}
	action := "type.create"
	if exists {
		action = "type.update"
	}
	nowTime, _ := time.Parse(time.RFC3339, now)
	before := []byte(nil)
	if exists {
		before = []byte(oldData)
	}
	if err := definitionOplog(ctx, conn, nowTime, actor, "type.set", typ.Name, oldRev, typ.Rev, before, data); err != nil {
		return err
	}
	detail, _ := json.Marshal(map[string]string{"before": oldData, "after": string(data)})
	return appendAudit(ctx, conn, AuditEntry{
		Time: now, ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
		Action: action, Target: typ.Name, Detail: string(detail),
	}, now)
}

// Type returns one type by name.
func (s *Store) Type(ctx context.Context, name string) (*domain.Type, error) {
	var data string
	if err := s.read.QueryRowContext(ctx, "SELECT data FROM types WHERE name = ?", name).Scan(&data); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var typ domain.Type
	if err := json.Unmarshal([]byte(data), &typ); err != nil {
		return nil, err
	}
	return &typ, nil
}

// Types returns every type ordered by name.
func (s *Store) Types(ctx context.Context) ([]*domain.Type, error) {
	rows, err := s.read.QueryContext(ctx, "SELECT data FROM types ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Type
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var typ domain.Type
		if err := json.Unmarshal([]byte(data), &typ); err != nil {
			return nil, err
		}
		out = append(out, &typ)
	}
	return out, rows.Err()
}

// DeleteType removes an unused type. Tombstones do not block deletion: their
// history keeps the type name.
func (s *Store) DeleteType(ctx context.Context, name string, actor Actor) error {
	now := s.nowString()
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		var exists int
		var oldRev, oldData string
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM types WHERE name = ?", name).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return fmt.Errorf("%w: type %q", ErrNotFound, name)
		}
		if err := conn.QueryRowContext(ctx, "SELECT rev, data FROM types WHERE name = ?", name).Scan(&oldRev, &oldData); err != nil {
			return err
		}
		var live int
		if err := conn.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM entries WHERE type = ? AND status = 'published'", name).Scan(&live); err != nil {
			return err
		}
		if live > 0 {
			return fmt.Errorf("%w: type %q has %d published entries", ErrInUse, name, live)
		}
		seq, err := nextSeq(ctx, conn)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "DELETE FROM types WHERE name = ?", name); err != nil {
			return err
		}
		if err := putDefinitionTombstone(ctx, conn, "type", name, seq); err != nil {
			return err
		}
		nowTime, _ := time.Parse(time.RFC3339, now)
		if err := definitionOplog(ctx, conn, nowTime, actor, "type.delete", name, oldRev, "", []byte(oldData), nil); err != nil {
			return err
		}
		return appendAudit(ctx, conn, AuditEntry{
			Time: now, ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
			Action: "type.delete", Target: name,
		}, now)
	})
}

// PutKey creates or replaces a key definition.
func (s *Store) PutKey(ctx context.Context, key *domain.KeyDef, baseRev string, actor Actor) (*domain.KeyDef, error) {
	if key == nil {
		return nil, fmt.Errorf("%w: null key", ErrInvalid)
	}
	now := s.nowString()
	err := s.withWrite(ctx, func(conn *sql.Conn) error {
		var oldRev, oldData string
		rowErr := conn.QueryRowContext(ctx, "SELECT rev, data FROM key_defs WHERE name = ?", key.Name).Scan(&oldRev, &oldData)
		exists := rowErr == nil
		if rowErr != nil && !errors.Is(rowErr, sql.ErrNoRows) {
			return rowErr
		}
		switch {
		case exists && baseRev == "":
			return fmt.Errorf("%w: key %q", ErrExists, key.Name)
		case exists && baseRev != oldRev:
			return &StaleError{Target: "key " + key.Name, Want: baseRev, Have: oldRev}
		case !exists && baseRev != "":
			return fmt.Errorf("%w: key %q", ErrNotFound, key.Name)
		}
		key.Rev = ""
		if p := domain.ValidateKeyDef(key); p.HasErrors() {
			return validationError(p)
		}
		world, err := snapshot(ctx, conn)
		if err != nil {
			return err
		}
		world.AddKey(key)
		ids := make([]string, 0, len(world.Entries))
		for id := range world.Entries {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		var entryProblems domain.Problems
		for _, id := range ids {
			entry := world.Entries[id]
			if _, ok := entry.Keys[key.Name]; !ok || entry.Status != domain.StatusPublished {
				continue
			}
			entryProblems = append(entryProblems, domain.ValidateEntry(entry, world)...)
		}
		if entryProblems.HasErrors() {
			return validationError(entryProblems)
		}
		return storeKeyTx(ctx, conn, key, exists, oldRev, oldData, actor, now)
	})
	if err != nil {
		return nil, err
	}
	return key, nil
}

// storeKeyTx computes a validated key definition's revision and writes its
// row, sync sequence and audit record inside the caller's transaction.
func storeKeyTx(ctx context.Context, conn *sql.Conn, key *domain.KeyDef, exists bool, oldRev, oldData string, actor Actor, now string) error {
	key.Rev = ""
	rev, err := domain.ComputeKeyRev(key)
	if err != nil {
		return err
	}
	key.Rev = rev
	data, err := json.Marshal(key)
	if err != nil {
		return err
	}
	seq, err := nextSeq(ctx, conn)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `
		INSERT INTO key_defs (name, rev, updated_seq, data)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			rev = excluded.rev,
			updated_seq = excluded.updated_seq,
			data = excluded.data`,
		key.Name, key.Rev, seq, string(data))
	if err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM definition_tombstones WHERE kind = 'key' AND name = ?", key.Name); err != nil {
		return err
	}
	action := "key.create"
	if exists {
		action = "key.update"
	}
	nowTime, _ := time.Parse(time.RFC3339, now)
	before := []byte(nil)
	if exists {
		before = []byte(oldData)
	}
	if err := definitionOplog(ctx, conn, nowTime, actor, "key.set", key.Name, oldRev, key.Rev, before, data); err != nil {
		return err
	}
	return appendAudit(ctx, conn, AuditEntry{
		Time: now, ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
		Action: action, Target: key.Name, Detail: string(data),
	}, now)
}

// Key returns one key definition by name.
func (s *Store) Key(ctx context.Context, name string) (*domain.KeyDef, error) {
	var data string
	if err := s.read.QueryRowContext(ctx, "SELECT data FROM key_defs WHERE name = ?", name).Scan(&data); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var key domain.KeyDef
	if err := json.Unmarshal([]byte(data), &key); err != nil {
		return nil, err
	}
	return &key, nil
}

// Keys returns every key definition ordered by name.
func (s *Store) Keys(ctx context.Context) ([]*domain.KeyDef, error) {
	rows, err := s.read.QueryContext(ctx, "SELECT data FROM key_defs ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.KeyDef
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var key domain.KeyDef
		if err := json.Unmarshal([]byte(data), &key); err != nil {
			return nil, err
		}
		out = append(out, &key)
	}
	return out, rows.Err()
}

// DeleteKey removes a key unused by types and entries.
func (s *Store) DeleteKey(ctx context.Context, name string, actor Actor) error {
	now := s.nowString()
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		var exists int
		var oldRev, oldData string
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM key_defs WHERE name = ?", name).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return fmt.Errorf("%w: key %q", ErrNotFound, name)
		}
		if err := conn.QueryRowContext(ctx, "SELECT rev, data FROM key_defs WHERE name = ?", name).Scan(&oldRev, &oldData); err != nil {
			return err
		}
		var used int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM type_keys WHERE key_name = ?", name).Scan(&used); err != nil {
			return err
		}
		if used == 0 {
			if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM entry_keys WHERE key_name = ?", name).Scan(&used); err != nil {
				return err
			}
		}
		if used > 0 {
			return fmt.Errorf("%w: key %q is still used", ErrInUse, name)
		}
		seq, err := nextSeq(ctx, conn)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "DELETE FROM key_defs WHERE name = ?", name); err != nil {
			return err
		}
		if err := putDefinitionTombstone(ctx, conn, "key", name, seq); err != nil {
			return err
		}
		nowTime, _ := time.Parse(time.RFC3339, now)
		if err := definitionOplog(ctx, conn, nowTime, actor, "key.delete", name, oldRev, "", []byte(oldData), nil); err != nil {
			return err
		}
		return appendAudit(ctx, conn, AuditEntry{
			Time: now, ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
			Action: "key.delete", Target: name,
		}, now)
	})
}

func putDefinitionTombstone(ctx context.Context, conn *sql.Conn, kind, name string, seq int64) error {
	_, err := conn.ExecContext(ctx, `INSERT INTO definition_tombstones (kind, name, seq) VALUES (?, ?, ?)
		ON CONFLICT(kind, name) DO UPDATE SET seq = excluded.seq`, kind, name, seq)
	return err
}
