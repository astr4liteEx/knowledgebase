package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// LifecycleDataset reads the last successfully validated software dataset.
func (s *Store) LifecycleDataset(ctx context.Context) ([]byte, time.Time, error) {
	var data []byte
	var fetched string
	err := s.read.QueryRowContext(ctx, `SELECT data, fetched_at FROM lifecycle_dataset WHERE id = 1`).Scan(&data, &fetched)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, ErrNotFound
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	at, err := time.Parse(time.RFC3339, fetched)
	return data, at, err
}

// SaveLifecycleDataset atomically replaces the dataset after validation.
func (s *Store) SaveLifecycleDataset(ctx context.Context, data []byte, fetched time.Time) error {
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `INSERT INTO lifecycle_dataset (id, data, fetched_at) VALUES (1, ?, ?)
			ON CONFLICT(id) DO UPDATE SET data = excluded.data, fetched_at = excluded.fetched_at`,
			data, fetched.UTC().Format(time.RFC3339))
		return err
	})
}
