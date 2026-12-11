package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// OplogEvent is one append-only local actor/time/action/diff record. It is
// the solo core's revision and configuration log and the source for undo.
type OplogEvent struct {
	ID            string          `json:"id"`
	Time          string          `json:"time"`
	ActorID       string          `json:"actor_id"`
	ActorName     string          `json:"actor_name"`
	ActorKind     string          `json:"actor_kind"`
	Action        string          `json:"action"`
	Target        string          `json:"target"`
	ChangeID      string          `json:"change_id,omitempty"`
	Ordinal       int             `json:"ordinal,omitempty"`
	BeforeRev     string          `json:"before_rev,omitempty"`
	AfterRev      string          `json:"after_rev,omitempty"`
	Before        json.RawMessage `json:"before,omitempty"`
	After         json.RawMessage `json:"after,omitempty"`
	Result        string          `json:"result"`
	SchemaVersion int             `json:"schema_version"`
	Source        string          `json:"source,omitempty"`
	RequestID     string          `json:"request_id,omitempty"`
}

func newOplogID(now time.Time) (string, error) {
	id, err := domain.NewULIDAt(now, rand.Reader)
	if err != nil {
		return "", err
	}
	return "op_" + id, nil
}

func appendOplog(ctx context.Context, conn *sql.Conn, event OplogEvent, now time.Time) error {
	if event.Time == "" {
		event.Time = now.UTC().Format(time.RFC3339)
	}
	if event.ID == "" {
		id, err := newOplogID(now)
		if err != nil {
			return err
		}
		event.ID = id
	}
	if event.ActorKind == "" {
		event.ActorKind = "local"
	}
	if event.SchemaVersion == 0 {
		event.SchemaVersion = domain.SchemaVersion
	}
	_, err := conn.ExecContext(ctx, `
		INSERT INTO oplog (id, time, actor_id, actor_name, actor_kind, action, target,
		                   change_id, ordinal, before_rev, after_rev, before, after,
		                   result, schema_version, source, request_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		event.ID, event.Time, event.ActorID, event.ActorName, event.ActorKind, event.Action,
		event.Target, event.ChangeID, event.Ordinal, event.BeforeRev, event.AfterRev,
		string(event.Before), string(event.After), event.Result, event.SchemaVersion,
		event.Source, event.RequestID)
	return err
}

// OplogForChange returns one applied change's oplog rows in operation order.
func (s *Store) OplogForChange(ctx context.Context, changeID string) ([]OplogEvent, error) {
	rows, err := s.read.QueryContext(ctx, `
		SELECT id, time, actor_id, actor_name, actor_kind, action, target, COALESCE(change_id, ''),
		       ordinal, COALESCE(before_rev, ''), COALESCE(after_rev, ''), COALESCE(before, ''),
		       COALESCE(after, ''), result, schema_version, COALESCE(source, ''), COALESCE(request_id, '')
		FROM oplog WHERE change_id = ? ORDER BY ordinal, id`, changeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanOplog(rows)
}

// latestOplog returns the newest event for one target and action prefix.
func (s *Store) latestOplog(ctx context.Context, target, prefix string) (*OplogEvent, error) {
	var data OplogEvent
	var before, after string
	err := s.read.QueryRowContext(ctx, `
		SELECT id, time, actor_id, actor_name, actor_kind, action, target, COALESCE(change_id, ''),
		       ordinal, COALESCE(before_rev, ''), COALESCE(after_rev, ''), COALESCE(before, ''),
		       COALESCE(after, ''), result, schema_version, COALESCE(source, ''), COALESCE(request_id, '')
		FROM oplog WHERE target = ? AND action LIKE ? ORDER BY rowid DESC LIMIT 1`,
		target, prefix+"%").Scan(&data.ID, &data.Time, &data.ActorID, &data.ActorName,
		&data.ActorKind, &data.Action, &data.Target, &data.ChangeID, &data.Ordinal,
		&data.BeforeRev, &data.AfterRev, &before, &after, &data.Result,
		&data.SchemaVersion, &data.Source, &data.RequestID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	data.Before, data.After = json.RawMessage(before), json.RawMessage(after)
	return &data, nil
}

func scanOplog(rows *sql.Rows) ([]OplogEvent, error) {
	var out []OplogEvent
	for rows.Next() {
		var event OplogEvent
		var before, after string
		if err := rows.Scan(&event.ID, &event.Time, &event.ActorID, &event.ActorName,
			&event.ActorKind, &event.Action, &event.Target, &event.ChangeID, &event.Ordinal,
			&event.BeforeRev, &event.AfterRev, &before, &after, &event.Result,
			&event.SchemaVersion, &event.Source, &event.RequestID); err != nil {
			return nil, err
		}
		event.Before, event.After = json.RawMessage(before), json.RawMessage(after)
		out = append(out, event)
	}
	return out, rows.Err()
}

// RestoreType restores the definition state recorded before the latest type
// change. A type that the change created is deleted again. The restore is
// itself an oplog event, so it can be undone.
func (s *Store) RestoreType(ctx context.Context, name string, actor Actor) (*domain.Type, error) {
	event, err := s.latestOplog(ctx, name, "type.")
	if err != nil {
		return nil, err
	}
	if len(event.Before) == 0 {
		if err := s.DeleteType(ctx, name, actor); err != nil {
			return nil, err
		}
		return nil, nil
	}
	var typ domain.Type
	if err := json.Unmarshal(event.Before, &typ); err != nil {
		return nil, err
	}
	current, err := s.Type(ctx, name)
	base := ""
	if err == nil {
		base = current.Rev
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return s.PutType(ctx, &typ, base, actor)
}

// RestoreKey restores the definition state recorded before the latest key
// change. A key that the change created is deleted again. The restore is
// itself an oplog event, so it can be undone.
func (s *Store) RestoreKey(ctx context.Context, name string, actor Actor) (*domain.KeyDef, error) {
	event, err := s.latestOplog(ctx, name, "key.")
	if err != nil {
		return nil, err
	}
	if len(event.Before) == 0 {
		if err := s.DeleteKey(ctx, name, actor); err != nil {
			return nil, err
		}
		return nil, nil
	}
	var key domain.KeyDef
	if err := json.Unmarshal(event.Before, &key); err != nil {
		return nil, err
	}
	current, err := s.Key(ctx, name)
	base := ""
	if err == nil {
		base = current.Rev
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return s.PutKey(ctx, &key, base, actor)
}

func definitionOplog(ctx context.Context, conn *sql.Conn, now time.Time, actor Actor, action, target, beforeRev, afterRev string, before, after []byte) error {
	event := OplogEvent{
		Time: now.UTC().Format(time.RFC3339), ActorID: actor.ID, ActorName: actor.Name,
		ActorKind: "local", Action: action, Target: target,
		BeforeRev: beforeRev, AfterRev: afterRev, Before: before, After: after,
		Result: "applied",
	}
	return appendOplog(ctx, conn, event, now)
}
