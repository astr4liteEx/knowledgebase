package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// Snapshot loads the current published state into a domain world for
// validation. It is also the implementation of the World interface used by
// the service layer.
func (s *Store) Snapshot(ctx context.Context) (*domain.MapWorld, error) {
	return snapshot(ctx, s.read)
}

func snapshot(ctx context.Context, db dbtx) (*domain.MapWorld, error) {
	world, err := snapshotTypes(ctx, db)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "SELECT data FROM entries")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var entry domain.Entry
		if err := json.Unmarshal([]byte(data), &entry); err != nil {
			return nil, fmt.Errorf("store: decode entry: %w", err)
		}
		world.AddEntry(&entry)
	}
	return world, rows.Err()
}

func snapshotTypes(ctx context.Context, db dbtx) (*domain.MapWorld, error) {
	world := domain.NewMapWorld()
	rows, err := db.QueryContext(ctx, "SELECT data FROM types")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			rows.Close()
			return nil, err
		}
		var typ domain.Type
		if err := json.Unmarshal([]byte(data), &typ); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: decode type: %w", err)
		}
		world.AddType(&typ)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.QueryContext(ctx, "SELECT data FROM key_defs")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var key domain.KeyDef
		if err := json.Unmarshal([]byte(data), &key); err != nil {
			return nil, fmt.Errorf("store: decode key: %w", err)
		}
		world.AddKey(&key)
	}
	return world, rows.Err()
}
