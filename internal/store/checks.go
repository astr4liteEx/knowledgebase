package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// PutCheck stores a check definition's JSON by name.
func (s *Store) PutCheck(ctx context.Context, name, data string, actor Actor) error {
	now := s.nowString()
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `
			INSERT INTO checks (name, updated_at, data) VALUES (?, ?, ?)
			ON CONFLICT(name) DO UPDATE SET updated_at = excluded.updated_at, data = excluded.data`,
			name, now, data)
		if err != nil {
			return err
		}
		return appendAudit(ctx, conn, AuditEntry{
			Time: now, ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
			Action: "check.put", Target: name,
		}, now)
	})
}

// Check returns one check definition's JSON.
func (s *Store) Check(ctx context.Context, name string) ([]byte, error) {
	var data string
	err := s.read.QueryRowContext(ctx, "SELECT data FROM checks WHERE name = ?", name).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return []byte(data), nil
}

// Checks returns every check definition by name.
func (s *Store) Checks(ctx context.Context) (map[string][]byte, error) {
	rows, err := s.read.QueryContext(ctx, "SELECT name, data FROM checks ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]byte)
	for rows.Next() {
		var name, data string
		if err := rows.Scan(&name, &data); err != nil {
			return nil, err
		}
		out[name] = []byte(data)
	}
	return out, rows.Err()
}

// DeleteCheck removes a check definition.
func (s *Store) DeleteCheck(ctx context.Context, name string, actor Actor) error {
	now := s.nowString()
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		res, err := conn.ExecContext(ctx, "DELETE FROM checks WHERE name = ?", name)
		if err != nil {
			return err
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return fmt.Errorf("%w: check %q", ErrNotFound, name)
		}
		return appendAudit(ctx, conn, AuditEntry{
			Time: now, ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
			Action: "check.delete", Target: name,
		}, now)
	})
}

// PutCheckSet stores a check set's JSON by name.
func (s *Store) PutCheckSet(ctx context.Context, name, data string, actor Actor) error {
	now := s.nowString()
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `
			INSERT INTO check_sets (name, updated_at, data) VALUES (?, ?, ?)
			ON CONFLICT(name) DO UPDATE SET updated_at = excluded.updated_at, data = excluded.data`,
			name, now, data)
		if err != nil {
			return err
		}
		return appendAudit(ctx, conn, AuditEntry{
			Time: now, ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
			Action: "check-set.put", Target: name,
		}, now)
	})
}

// CheckSet returns one check set's JSON.
func (s *Store) CheckSet(ctx context.Context, name string) ([]byte, error) {
	var data string
	err := s.read.QueryRowContext(ctx, "SELECT data FROM check_sets WHERE name = ?", name).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return []byte(data), nil
}

// CheckSets returns every check set by name.
func (s *Store) CheckSets(ctx context.Context) (map[string][]byte, error) {
	rows, err := s.read.QueryContext(ctx, "SELECT name, data FROM check_sets ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]byte)
	for rows.Next() {
		var name, data string
		if err := rows.Scan(&name, &data); err != nil {
			return nil, err
		}
		out[name] = []byte(data)
	}
	return out, rows.Err()
}

// DeleteCheckSet removes a check set.
func (s *Store) DeleteCheckSet(ctx context.Context, name string, actor Actor) error {
	now := s.nowString()
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		res, err := conn.ExecContext(ctx, "DELETE FROM check_sets WHERE name = ?", name)
		if err != nil {
			return err
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return fmt.Errorf("%w: check set %q", ErrNotFound, name)
		}
		return appendAudit(ctx, conn, AuditEntry{
			Time: now, ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
			Action: "check-set.delete", Target: name,
		}, now)
	})
}
