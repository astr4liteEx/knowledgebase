package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// MaxLifecycleAnswers bounds the lifecycle cache. Saving an answer past it
// drops the ones fetched longest ago.
const MaxLifecycleAnswers = 5000

// LifecycleAnswer is the lifecycle source's answer to one query, as cached.
// An answer without records is kept too: the source had none.
type LifecycleAnswer struct {
	// Query and Vendor are the cache key; the caller normalises them. Vendor
	// is empty for a query over every vendor.
	Query     string
	Vendor    string
	Records   []domain.Lifecycle
	Total     int
	FetchedAt time.Time
}

// LifecycleAnswer returns the cached answer to a query, whatever its age, or
// ErrNotFound.
func (s *Store) LifecycleAnswer(ctx context.Context, query, vendor string) (*LifecycleAnswer, error) {
	answer := LifecycleAnswer{Query: query, Vendor: vendor}
	var records, fetched string
	err := s.read.QueryRowContext(ctx, `SELECT records_json, total, fetched_at
		FROM lifecycle_answers WHERE query = ? AND vendor = ?`, query, vendor).Scan(&records, &answer.Total, &fetched)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(records), &answer.Records); err != nil {
		return nil, fmt.Errorf("store: lifecycle answer: %w", err)
	}
	if answer.FetchedAt, err = time.Parse(time.RFC3339, fetched); err != nil {
		return nil, fmt.Errorf("store: lifecycle answer: %w", err)
	}
	return &answer, nil
}

// SaveLifecycleAnswer caches an answer over an earlier one to the same query.
func (s *Store) SaveLifecycleAnswer(ctx context.Context, answer LifecycleAnswer) error {
	return s.saveLifecycleAnswer(ctx, answer, MaxLifecycleAnswers)
}

func (s *Store) saveLifecycleAnswer(ctx context.Context, answer LifecycleAnswer, keep int) error {
	if answer.Query == "" || answer.FetchedAt.IsZero() {
		return fmt.Errorf("%w: lifecycle answer needs a query and a time", ErrInvalid)
	}
	if answer.Records == nil {
		answer.Records = []domain.Lifecycle{}
	}
	records, err := json.Marshal(answer.Records)
	if err != nil {
		return err
	}
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx, `INSERT INTO lifecycle_answers (query, vendor, records_json, total, fetched_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(query, vendor) DO UPDATE SET records_json = excluded.records_json,
			total = excluded.total, fetched_at = excluded.fetched_at`,
			answer.Query, answer.Vendor, string(records), answer.Total,
			answer.FetchedAt.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
		_, err := conn.ExecContext(ctx, `DELETE FROM lifecycle_answers WHERE rowid IN (
			SELECT rowid FROM lifecycle_answers ORDER BY fetched_at DESC, rowid DESC LIMIT -1 OFFSET ?)`, keep)
		return err
	})
}
