package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/search"
)

const ftsRebuildKey = "fts_rebuild_required"

// ensureFTS prepares the optional search index before the store is served.
// A migration or a period without FTS leaves a durable rebuild marker. The
// index and marker are changed in one transaction so a failed rebuild can be
// retried and a read-only opener never relies on a partly rebuilt index.
func (s *Store) ensureFTS() error {
	ctx := context.Background()
	var existed int
	if err := s.write.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE name = 'entries_fts'").Scan(&existed); err != nil {
		return err
	}
	if existed == 0 {
		// Persist the intent before creating an empty index. A crash between
		// creation and population must not make that index look current.
		if err := s.withWrite(ctx, func(conn *sql.Conn) error {
			return setMeta(ctx, conn, ftsRebuildKey, "1")
		}); err != nil {
			return err
		}
	}
	_, err := s.write.ExecContext(ctx, `CREATE VIRTUAL TABLE IF NOT EXISTS entries_fts USING fts5(
		entry_id UNINDEXED,
		title,
		summary,
		body,
		tags,
		keys
	)`)
	if err == nil {
		// CREATE IF NOT EXISTS can be a no-op for a table whose virtual
		// module is unavailable in this binary. Probe it before using it.
		var rowID int64
		err = s.write.QueryRowContext(ctx, "SELECT rowid FROM entries_fts WHERE rowid = 0").Scan(&rowID)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
	}
	if err != nil {
		if !strings.Contains(err.Error(), "no such module: fts5") {
			return fmt.Errorf("store: prepare FTS: %w", err)
		}
		s.fts = false
		// Entries can change while FTS is unavailable. Rebuild them all if
		// a later binary supports it again.
		return s.withWrite(ctx, func(conn *sql.Conn) error {
			if err := setMeta(ctx, conn, ftsRebuildKey, "1"); err != nil {
				return err
			}
			return setMeta(ctx, conn, "fts", "like")
		})
	}
	if err := s.withWrite(ctx, func(conn *sql.Conn) error {
		var marker string
		err := conn.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = ?", ftsRebuildKey).Scan(&marker)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if existed == 0 || marker == "1" {
			if err := rebuildFTS(ctx, conn); err != nil {
				return fmt.Errorf("store: rebuild FTS: %w", err)
			}
			if _, err := conn.ExecContext(ctx, "DELETE FROM meta WHERE key = ?", ftsRebuildKey); err != nil {
				return err
			}
		}
		return setMeta(ctx, conn, "fts", "fts5")
	}); err != nil {
		return err
	}
	s.fts = true
	return nil
}

func rebuildFTS(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, "DELETE FROM entries_fts"); err != nil {
		return err
	}
	rows, err := conn.QueryContext(ctx, `SELECT i.search_id, e.id, e.data FROM entries e
		LEFT JOIN entry_search_ids i ON i.entry_id = e.id WHERE e.status = 'published' ORDER BY i.search_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id sql.NullInt64
		var entryID, data string
		if err := rows.Scan(&id, &entryID, &data); err != nil {
			return err
		}
		if !id.Valid {
			return fmt.Errorf("entry %s has no search ID", entryID)
		}
		var entry domain.Entry
		if err := json.Unmarshal([]byte(data), &entry); err != nil {
			return fmt.Errorf("entry %s: %w", entryID, err)
		}
		if entry.ID != entryID {
			return fmt.Errorf("entry %s has a different ID in its record", entryID)
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO entries_fts (rowid, entry_id, title, summary, body, tags, keys)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, id.Int64, entry.ID, entry.Title, entry.Summary,
			search.Body(&entry), search.Tags(&entry), search.Keys(&entry)); err != nil {
			return err
		}
	}
	return rows.Err()
}
