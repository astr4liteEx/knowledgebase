package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
)

// The SQLite primitives behind backups, restores and verification. The
// backup package owns files, names, retention and scheduling; this package
// owns every database connection (ADR 0006).

// VacuumInto writes a consistent snapshot of the database to dest with
// VACUUM INTO. dest must not exist or must be an empty file, so the caller can
// create it with mode 0600 first. It runs on the read pool: in WAL mode
// writers keep committing while the copy is made.
func (s *Store) VacuumInto(ctx context.Context, dest string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	conn, err := s.read.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if s.readOnly {
		// query_only refuses VACUUM INTO even though it writes another file;
		// lift it on this connection for the one statement.
		if _, err := conn.ExecContext(ctx, "PRAGMA query_only = 0"); err != nil {
			return err
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), "PRAGMA query_only = 1") }()
	}
	if _, err := conn.ExecContext(ctx, "VACUUM INTO ?", dest); err != nil {
		return fmt.Errorf("store: vacuum into %s: %w", dest, err)
	}
	return nil
}

// IntegrityCheck runs PRAGMA integrity_check on the live database. It returns
// nil when SQLite answers "ok", otherwise its messages (at most 100).
func (s *Store) IntegrityCheck(ctx context.Context) ([]string, error) {
	return integrityCheck(ctx, s.read)
}

func integrityCheck(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check(100)")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var messages []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, err
		}
		messages = append(messages, line)
	}
	if err := rows.Err(); err != nil {
		// A badly damaged file fails while the check reads it; that is a
		// verdict, not an infrastructure error.
		messages = append(messages, err.Error())
	}
	if len(messages) == 1 && messages[0] == "ok" {
		return nil, nil
	}
	if len(messages) == 0 {
		messages = []string{"integrity_check returned nothing"}
	}
	return messages, nil
}

// Counts summarises a database for verification and restore drills.
type Counts struct {
	Types      int   `json:"types"`
	Keys       int   `json:"keys"`
	Entries    int   `json:"entries"`
	Tombstones int   `json:"tombstones"`
	Changes    int   `json:"changes"`
	Audit      int   `json:"audit"`
	Cursor     int64 `json:"cursor"`
}

// Counts returns the record counts and the sync cursor.
func (s *Store) Counts(ctx context.Context) (Counts, error) { return countsOn(ctx, s.read) }

func countsOn(ctx context.Context, db dbtx) (Counts, error) {
	var c Counts
	for _, q := range []struct {
		target *int
		query  string
	}{
		{&c.Types, "SELECT COUNT(*) FROM types"},
		{&c.Keys, "SELECT COUNT(*) FROM key_defs"},
		{&c.Entries, "SELECT COUNT(*) FROM entries WHERE status = 'published'"},
		{&c.Tombstones, "SELECT COUNT(*) FROM entries WHERE status = 'deleted'"},
		{&c.Changes, "SELECT COUNT(*) FROM changes"},
		{&c.Audit, "SELECT COUNT(*) FROM audit"},
	} {
		if err := db.QueryRowContext(ctx, q.query).Scan(q.target); err != nil {
			return c, err
		}
	}
	var cursor string
	err := db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = 'cursor'").Scan(&cursor)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return c, err
	}
	if cursor != "" {
		n, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil {
			return c, fmt.Errorf("store: corrupt sync cursor %q", cursor)
		}
		c.Cursor = n
	}
	return c, nil
}

// FileReport is what CheckFile found in a database file.
type FileReport struct {
	// Schema is the file's user_version.
	Schema int `json:"schema"`
	// Problems holds PRAGMA integrity_check's messages; empty means ok.
	Problems []string `json:"problems,omitempty"`
	// Counts is read only when the integrity check passes.
	Counts *Counts `json:"counts,omitempty"`
}

// OK reports whether the integrity check passed.
func (r *FileReport) OK() bool { return r != nil && len(r.Problems) == 0 }

// CheckFile opens a database file that nothing writes, such as a backup or a
// restore source, with SQLite's immutable flag: read-only, no locks and no
// journal or WAL files beside it. It runs PRAGMA integrity_check and reads
// the schema version and counts. A file that is not a knowledgebase database is an
// error.
func CheckFile(ctx context.Context, path string) (*FileReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("store: %s is not a regular file", path)
	}
	values := url.Values{}
	values.Set("mode", "ro")
	values.Set("immutable", "1")
	db, err := sql.Open("sqlite", fileURI(path, values))
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	report := &FileReport{}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&report.Schema); err != nil {
		return nil, fmt.Errorf("store: %s is not a readable SQLite database: %w", path, err)
	}
	problems, err := integrityCheck(ctx, db)
	if err != nil {
		return nil, fmt.Errorf("store: integrity check %s: %w", path, err)
	}
	report.Problems = problems
	if len(problems) > 0 {
		return report, nil
	}
	var meta int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'meta'").Scan(&meta); err != nil {
		return nil, err
	}
	if meta == 0 || report.Schema == 0 {
		return nil, fmt.Errorf("store: %s is a SQLite database but not a knowledgebase database", path)
	}
	counts, err := countsOn(ctx, db)
	if err != nil {
		return nil, fmt.Errorf("store: read counts from %s: %w", path, err)
	}
	report.Counts = &counts
	return report, nil
}

// BackupRun is the stored result of one backup attempt. The last attempt and
// the last success are kept in meta for the dashboard, the settings page and
// the scheduler; the backup files themselves are the list of backups.
type BackupRun struct {
	Trigger    string   `json:"trigger"`
	Status     string   `json:"status"`
	Name       string   `json:"name,omitempty"`
	Dir        string   `json:"dir,omitempty"`
	Bytes      int64    `json:"bytes,omitempty"`
	SHA256     string   `json:"sha256,omitempty"`
	Error      string   `json:"error,omitempty"`
	Pruned     []string `json:"pruned,omitempty"`
	Hook       string   `json:"hook,omitempty"`
	HookOutput string   `json:"hook_output,omitempty"`
	HookError  string   `json:"hook_error,omitempty"`
	StartedAt  string   `json:"started_at"`
	FinishedAt string   `json:"finished_at,omitempty"`
}

// Backup run statuses and hook states.
const (
	BackupOK      = "ok"
	BackupFailed  = "failed"
	HookRunning   = "running"
	HookOK        = "ok"
	HookFailed    = "failed"
	metaLastRun   = "backup.last"
	metaLastOKRun = "backup.last_ok"
)

// RecordBackup stores a backup attempt as the last run (and the last
// success when it succeeded) and appends an audit record, in one
// transaction. audit may be nil when the attempt was already audited, as
// when a run is updated with its hook result.
func (s *Store) RecordBackup(ctx context.Context, run BackupRun, audit *AuditEntry) error {
	data, err := json.Marshal(run)
	if err != nil {
		return err
	}
	now := s.nowString()
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		if err := setMeta(ctx, conn, metaLastRun, string(data)); err != nil {
			return err
		}
		if run.Status == BackupOK {
			if err := setMeta(ctx, conn, metaLastOKRun, string(data)); err != nil {
				return err
			}
		}
		if audit != nil {
			return appendAudit(ctx, conn, *audit, now)
		}
		return nil
	})
}

// BackupRuns returns the last backup attempt and the last successful one.
// Either is nil when there has been none.
func (s *Store) BackupRuns(ctx context.Context) (last, lastOK *BackupRun, err error) {
	read := func(key string) (*BackupRun, error) {
		var data string
		err := s.read.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = ?", key).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var run BackupRun
		if err := json.Unmarshal([]byte(data), &run); err != nil {
			return nil, fmt.Errorf("store: decode %s: %w", key, err)
		}
		return &run, nil
	}
	if last, err = read(metaLastRun); err != nil {
		return nil, nil, err
	}
	if lastOK, err = read(metaLastOKRun); err != nil {
		return nil, nil, err
	}
	return last, lastOK, nil
}

// Writable reports whether the database accepts writes, by opening and
// rolling back an immediate transaction. It is how the UI notices a database
// or volume that has become read-only.
func (s *Store) Writable(ctx context.Context) error {
	if s.readOnly {
		return ErrReadOnly
	}
	// A write in progress proves the database is writable, and a page load
	// must not wait behind a long write such as an import.
	if !s.writeMu.TryLock() {
		return nil
	}
	defer s.writeMu.Unlock()
	conn, err := s.write.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, "ROLLBACK")
	return err
}
