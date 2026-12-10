package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// ExportSink receives one export in order: the cursor and counts, then every
// type by name, every key definition by name and every published entry by
// type then slug. Store.Export calls it inside one read transaction, so the
// records are one consistent snapshot even while writers commit.
type ExportSink interface {
	Begin(cursor int64, counts domain.ExportCounts) error
	Type(*domain.Type) error
	Key(*domain.KeyDef) error
	Entry(*domain.Entry) error
}

// Export streams the published state to sink. Entries are read row by row,
// so memory stays flat whatever the database size. Tombstones, history,
// changes, check runs, audit, settings, sessions and tokens are never part of
// an export.
func (s *Store) Export(ctx context.Context, sink ExportSink) error {
	conn, err := s.read.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// A deferred transaction pins one WAL snapshot from its first read until
	// it ends, which makes the counts and the records agree.
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		return err
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "ROLLBACK") }()

	var counts domain.ExportCounts
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM types").Scan(&counts.Types); err != nil {
		return err
	}
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM key_defs").Scan(&counts.Keys); err != nil {
		return err
	}
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM entries WHERE status = 'published'").Scan(&counts.Entries); err != nil {
		return err
	}
	cursor, err := countsCursor(ctx, conn)
	if err != nil {
		return err
	}
	if err := sink.Begin(cursor, counts); err != nil {
		return err
	}

	rows, err := conn.QueryContext(ctx, "SELECT data FROM types ORDER BY name")
	if err != nil {
		return err
	}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			rows.Close()
			return err
		}
		var typ domain.Type
		if err := json.Unmarshal([]byte(data), &typ); err != nil {
			rows.Close()
			return fmt.Errorf("store: decode type: %w", err)
		}
		if err := sink.Type(&typ); err != nil {
			rows.Close()
			return err
		}
	}
	if err := closeRows(rows); err != nil {
		return err
	}

	rows, err = conn.QueryContext(ctx, "SELECT data FROM key_defs ORDER BY name")
	if err != nil {
		return err
	}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			rows.Close()
			return err
		}
		var key domain.KeyDef
		if err := json.Unmarshal([]byte(data), &key); err != nil {
			rows.Close()
			return fmt.Errorf("store: decode key: %w", err)
		}
		if err := sink.Key(&key); err != nil {
			rows.Close()
			return err
		}
	}
	if err := closeRows(rows); err != nil {
		return err
	}

	rows, err = conn.QueryContext(ctx, "SELECT data FROM entries WHERE status = 'published' ORDER BY type, slug")
	if err != nil {
		return err
	}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			rows.Close()
			return err
		}
		var entry domain.Entry
		if err := json.Unmarshal([]byte(data), &entry); err != nil {
			rows.Close()
			return fmt.Errorf("store: decode entry: %w", err)
		}
		if err := sink.Entry(&entry); err != nil {
			rows.Close()
			return err
		}
	}
	return closeRows(rows)
}

type rowsCloser interface {
	Err() error
	Close() error
}

func closeRows(rows rowsCloser) error {
	err := rows.Err()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	return err
}

func countsCursor(ctx context.Context, db dbtx) (int64, error) {
	var cursor string
	err := db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = 'cursor'").Scan(&cursor)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(cursor, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("store: corrupt sync cursor %q", cursor)
	}
	return n, nil
}
