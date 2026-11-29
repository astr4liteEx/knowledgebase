// Package store is the kb-server SQLite store: migrations, entries, types,
// keys, changes, history, sync, tokens, sessions, audit and settings. It is
// the only package that opens the database; handlers and the CLI never do.
// See .design/03-domain-model.md and ADR 0006.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Sentinel errors used by the service and API layers.
var (
	ErrNotFound = errors.New("store: not found")
	ErrExists   = errors.New("store: already exists")
	ErrStale    = errors.New("store: revision changed")
	ErrInUse    = errors.New("store: in use")
	ErrInvalid  = errors.New("store: invalid")
	ErrAuth     = errors.New("store: authentication failed")
)

// Store owns one writer connection and a small read pool. It is safe for
// concurrent use; writes are serialised by writeMu and SQLite's single writer.
type Store struct {
	path  string
	write *sql.DB
	read  *sql.DB

	writeMu sync.Mutex
	now     func() time.Time
	fts     bool

	// applyHook is a test seam: it runs before each op in Apply and can inject
	// a failure to prove the transaction rolls back.
	applyHook func(opIndex int) error
}

// Open opens or creates the database at path, runs embedded migrations and
// prepares the FTS capability. The caller closes the store.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("store: empty database path")
	}
	if path != ":memory:" {
		dir := filepath.Dir(path)
		if dir != "." && dir != "" {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, fmt.Errorf("store: create data directory: %w", err)
			}
		}
	}

	dsn := dataSourceName(path)
	write, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open writer: %w", err)
	}
	write.SetMaxOpenConns(1)
	write.SetMaxIdleConns(1)
	if err := write.Ping(); err != nil {
		write.Close()
		return nil, fmt.Errorf("store: ping writer: %w", err)
	}
	if path != ":memory:" {
		if err := os.Chmod(path, 0o600); err != nil {
			write.Close()
			return nil, fmt.Errorf("store: set database mode: %w", err)
		}
	}
	if err := migrate(write); err != nil {
		write.Close()
		return nil, err
	}

	read, err := sql.Open("sqlite", dsn)
	if err != nil {
		write.Close()
		return nil, fmt.Errorf("store: open reader: %w", err)
	}
	read.SetMaxOpenConns(4)
	read.SetMaxIdleConns(4)

	s := &Store{path: path, write: write, read: read, now: time.Now}
	if err := s.ensureFTS(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func dataSourceName(path string) string {
	values := url.Values{}
	for _, pragma := range []string{
		"busy_timeout(5000)",
		"journal_mode(WAL)",
		"foreign_keys(1)",
		"synchronous(NORMAL)",
	} {
		values.Add("_pragma", pragma)
	}
	if path == ":memory:" {
		return "file::memory:?" + values.Encode()
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: values.Encode()}
	return u.String()
}

// WithClock sets the clock used for timestamps and last-used throttling.
func (s *Store) WithClock(now func() time.Time) *Store {
	if now != nil {
		s.now = now
	}
	return s
}

// Path returns the database path as opened.
func (s *Store) Path() string { return s.path }

// Close closes the reader and writer.
func (s *Store) Close() error {
	var errs []error
	if s.read != nil {
		if err := s.read.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if s.write != nil {
		if err := s.write.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// FTS reports whether the FTS5 virtual table is active. When false, searches
// use the indexed LIKE fallback over title, summary and search_body.
func (s *Store) FTS() bool { return s.fts }

// Capabilities returns the store features the API can advertise.
func (s *Store) Capabilities() map[string]bool {
	return map[string]bool{"fts5": s.fts}
}

// Health verifies the database answers and the schema is current.
func (s *Store) Health(ctx context.Context) error {
	if err := s.read.PingContext(ctx); err != nil {
		return err
	}
	var version int
	if err := s.read.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version != 1 {
		return fmt.Errorf("store: schema version %d, want 1", version)
	}
	return nil
}

// Cursor returns the current sync sequence.
func (s *Store) Cursor(ctx context.Context) (int64, error) {
	var value string
	err := s.read.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = 'cursor'").Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(value, 10, 64)
}

func (s *Store) nowString() string { return s.now().UTC().Format(time.RFC3339) }

// dbtx is the subset of *sql.DB, *sql.Tx and *sql.Conn used by helpers.
type dbtx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// withWrite runs fn in one BEGIN IMMEDIATE transaction on the single writer
// connection. Any error rolls the whole transaction back.
func (s *Store) withWrite(ctx context.Context, fn func(*sql.Conn) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	conn, err := s.write.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	if err := fn(conn); err != nil {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		return err
	}
	return nil
}

func nextSeq(ctx context.Context, db dbtx) (int64, error) {
	var value string
	err := db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = 'cursor'").Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		value = "0"
	} else if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("store: corrupt sync cursor %q: %w", value, err)
	}
	n++
	if _, err := db.ExecContext(ctx,
		"INSERT INTO meta (key, value) VALUES ('cursor', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		strconv.FormatInt(n, 10)); err != nil {
		return 0, err
	}
	return n, nil
}

func setMeta(ctx context.Context, db dbtx, key, value string) error {
	_, err := db.ExecContext(ctx,
		"INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		key, value)
	return err
}

func migrate(db *sql.DB) error {
	var current int
	if err := db.QueryRow("PRAGMA user_version").Scan(&current); err != nil {
		return fmt.Errorf("store: read schema version: %w", err)
	}
	files, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, file := range files {
		var version int
		if _, err := fmt.Sscanf(filepath.Base(file), "%04d", &version); err != nil {
			return fmt.Errorf("store: migration name %q: %w", file, err)
		}
		if version <= current {
			continue
		}
		data, err := migrationsFS.ReadFile(file)
		if err != nil {
			return err
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		for _, statement := range strings.Split(string(data), ";") {
			if strings.TrimSpace(statement) == "" {
				continue
			}
			if _, err := tx.Exec(statement); err != nil {
				tx.Rollback()
				return fmt.Errorf("store: migration %s: %w", file, err)
			}
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
			tx.Rollback()
			return fmt.Errorf("store: set schema version %d: %w", version, err)
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		current = version
	}
	return nil
}

func (s *Store) ensureFTS() error {
	_, err := s.write.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS entries_fts USING fts5(
		entry_id UNINDEXED,
		title,
		summary,
		body,
		tags,
		keys
	)`)
	if err != nil {
		s.fts = false
		if metaErr := setMeta(context.Background(), s.write, "fts", "like"); metaErr != nil {
			return metaErr
		}
		return nil
	}
	s.fts = true
	return setMeta(context.Background(), s.write, "fts", "fts5")
}
