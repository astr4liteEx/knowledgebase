package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Actor is the token or admin who caused an audited write.
type Actor struct {
	ID   string
	Name string
}

// AuditEntry is one append-only security or configuration event.
type AuditEntry struct {
	ID        int64
	Time      string
	ActorID   string
	ActorName string
	Action    string
	Target    string
	Detail    string
	RequestID string
}

// AuditList returns audit rows newest first.
func (s *Store) AuditList(ctx context.Context, limit, offset int) ([]AuditEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.read.QueryContext(ctx, `
		SELECT id, time, actor_id, actor_name, action, target, detail, request_id
		FROM audit ORDER BY id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var entry AuditEntry
		if err := rows.Scan(&entry.ID, &entry.Time, &entry.ActorID, &entry.ActorName,
			&entry.Action, &entry.Target, &entry.Detail, &entry.RequestID); err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

// AppendAudit writes one audit row. It is exposed for settings and service
// events; configuration writes in this package also call it in their
// transaction.
func (s *Store) AppendAudit(ctx context.Context, entry AuditEntry) error {
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		return appendAudit(ctx, conn, entry, s.nowString())
	})
}

func appendAudit(ctx context.Context, db dbtx, entry AuditEntry, now string) error {
	if entry.Time == "" {
		entry.Time = now
	}
	_, err := db.ExecContext(ctx, `
		INSERT INTO audit (time, actor_id, actor_name, action, target, detail, request_id)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		entry.Time, entry.ActorID, entry.ActorName, entry.Action, entry.Target, entry.Detail, entry.RequestID)
	return err
}

// Setting returns one application setting.
func (s *Store) Setting(ctx context.Context, key string) (string, bool, error) {
	var value string
	err := s.read.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// Settings returns every application setting.
func (s *Store) Settings(ctx context.Context) (map[string]string, error) {
	rows, err := s.read.QueryContext(ctx, "SELECT key, value FROM settings ORDER BY key")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		out[key] = value
	}
	return out, rows.Err()
}

// SetSetting writes one setting and audits it.
func (s *Store) SetSetting(ctx context.Context, key, value string, actor Actor) error {
	if key == "" {
		return fmt.Errorf("%w: empty setting key", ErrInvalid)
	}
	now := s.nowString()
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `
			INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			key, value, now)
		if err != nil {
			return err
		}
		return appendAudit(ctx, conn, AuditEntry{
			Time: now, ActorID: actor.ID, ActorName: actor.Name,
			Action: "setting.set", Target: key, Detail: value,
		}, now)
	})
}
