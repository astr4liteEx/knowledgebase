// Package cache is knowledgebase's local SQLite cache: the types, key definitions and
// published entries of one knowledgebase-server, filled by knowledgebase sync and by online reads,
// plus the client's own pending changes. It is derived data, never
// authoritative for a write, and it never mixes two servers: the first write
// binds it to a server URL and every later write and read checks that URL.
// See .design/11-client-cache-and-sync.md and ADR 0008.
package cache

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
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// SchemaVersion is the newest cache schema this build creates and reads.
var SchemaVersion = latestMigration()

// Errors a caller tells apart. A ForeignError says which server the cache
// holds.
var (
	// ErrNoCache: OpenExisting found no cache file.
	ErrNoCache = errors.New("no cache")
	// ErrCorrupt: the file is not a SQLite database, or SQLite found it
	// damaged. knowledgebase sync --full moves it aside and builds a new one.
	ErrCorrupt = errors.New("cache is corrupt")
	// ErrSchemaAhead: a newer knowledgebase wrote the cache.
	ErrSchemaAhead = errors.New("cache schema is newer than this knowledgebase")
	// ErrBusy: another knowledgebase holds the cache's write lock.
	ErrBusy = errors.New("cache is locked by another knowledgebase")
	// ErrNotFound: the cache does not hold what was asked for.
	ErrNotFound = errors.New("not in the cache")
	// ErrDeleted: the cache holds a tombstone for the entry.
	ErrDeleted = errors.New("deleted")
	// ErrDefinitionsNeedFullSync prevents migrated caches from advancing past
	// definition deletions an older client may have ignored.
	ErrDefinitionsNeedFullSync = errors.New("cached definitions may be stale after the upgrade; run knowledgebase sync --full")
)

// ForeignError is a cache bound to one server used with another. The client
// never mixes two servers' data, so it refuses until knowledgebase cache clear.
type ForeignError struct {
	Path  string
	Bound string
	Want  string
}

func (e *ForeignError) Error() string {
	return fmt.Sprintf("the cache %s holds %s, not %s: run knowledgebase cache clear to empty it, or set cache.path to keep both",
		e.Path, e.Bound, e.Want)
}

// Meta keys.
const (
	metaServerURL               = "server_url"
	metaCursor                  = "cursor"
	metaLastSync                = "last_sync"
	metaSearch                  = "search"
	metaDefinitionsNeedFullSync = "definitions_need_full_sync"
)

// Search modes.
const (
	SearchFTS5 = "fts5"
	SearchLike = "like"
)

// Cache is one open cache file. It is not safe for concurrent use by
// several goroutines; one knowledgebase command uses it at a time. Several knowledgebase processes
// may share the file: SQLite's locks serialise their writes.
type Cache struct {
	path     string
	db       *sql.DB
	fts      bool
	readOnly bool
}

// Open opens the cache at path, creating it, mode 0600 in a 0700 directory,
// when it does not exist, and migrating an older schema.
func Open(path string) (*Cache, error) {
	if err := prepare(path); err != nil {
		return nil, err
	}
	return open(path, false)
}

// OpenExisting opens a cache that must already exist, as an offline read
// does: ErrNoCache otherwise.
func OpenExisting(path string) (*Cache, error) {
	if err := exists(path); err != nil {
		return nil, err
	}
	return open(path, false)
}

// OpenReadOnly opens an existing cache for queries only, without migrating
// it: for completion and status, which must not change it. A busy cache
// waits at most wait.
func OpenReadOnly(path string, wait time.Duration) (*Cache, error) {
	if err := exists(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn(path, wait, true))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	c := &Cache{path: path, db: db, readOnly: true}
	version, err := c.userVersion()
	if err != nil {
		db.Close()
		return nil, err
	}
	if version != SchemaVersion {
		db.Close()
		return nil, schemaError(path, version)
	}
	var fts int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name = 'entries_fts'").Scan(&fts); err != nil {
		db.Close()
		return nil, classify(path, err)
	}
	c.fts = fts > 0
	return c, nil
}

func exists(path string) error {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w at %s", ErrNoCache, path)
	}
	if err != nil {
		return fmt.Errorf("cache: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("cache %s is not a regular file", path)
	}
	return nil
}

// prepare makes the directory (0700) and an empty file (0600) before SQLite
// opens it, so the cache is never readable by others, even briefly. An
// existing cache readable by others is tightened to 0600.
func prepare(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("cache: empty path (set cache.path)")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("cache: %w", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		return f.Close()
	}
	if !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("cache: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("cache: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("cache %s is not a regular file", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			return fmt.Errorf("cache %s is readable by others and cannot be made 0600: %w", path, err)
		}
	}
	return nil
}

// dsn is the SQLite URI for the cache: WAL so readers never wait for a
// sync, immediate transactions so a writer never fails half way on a lock
// upgrade, and a busy timeout. A context deadline cuts the wait short.
func dsn(path string, wait time.Duration, queryOnly bool) string {
	values := url.Values{}
	values.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", wait.Milliseconds()))
	values.Add("_pragma", "journal_mode(WAL)")
	values.Add("_pragma", "synchronous(NORMAL)")
	values.Add("_pragma", "foreign_keys(1)")
	if queryOnly {
		values.Add("_pragma", "query_only(1)")
	}
	values.Set("_txlock", "immediate")
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: values.Encode()}
	return u.String()
}

// defaultWait is how long a write waits for another knowledgebase's lock.
const defaultWait = 5 * time.Second

func open(path string, queryOnly bool) (*Cache, error) {
	db, err := sql.Open("sqlite", dsn(path, defaultWait, queryOnly))
	if err != nil {
		return nil, fmt.Errorf("cache: %w", err)
	}
	// One connection: knowledgebase is one command at a time, and per-connection
	// state (the busy timeout, query_only) then holds for every query.
	db.SetMaxOpenConns(1)
	c := &Cache{path: path, db: db}
	// While another knowledgebase creates the same cache, switching the new file to
	// WAL, SQLite can answer busy at once rather than through its busy
	// handler; that knowledgebase is done within moments, so try again for as long as
	// a write would wait.
	deadline := time.Now().Add(defaultWait)
	for {
		err = c.migrate()
		if err == nil {
			err = c.ensureFTS()
		}
		if err == nil {
			return c, nil
		}
		if !errors.Is(err, ErrBusy) || time.Now().After(deadline) {
			db.Close()
			return nil, err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// classify turns a SQLite error into one of the package's errors where one
// fits: a damaged or foreign file is ErrCorrupt, a held lock ErrBusy.
func classify(path string, err error) error {
	if err == nil {
		return nil
	}
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() & 0xff {
		case sqlite3.SQLITE_NOTADB, sqlite3.SQLITE_CORRUPT:
			return fmt.Errorf("%w: %s: %v", ErrCorrupt, path, err)
		case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
			return fmt.Errorf("%w: %s", ErrBusy, path)
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %s", ErrBusy, path)
	}
	return fmt.Errorf("cache %s: %w", path, err)
}

func (c *Cache) userVersion() (int, error) {
	var version int
	if err := c.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return 0, classify(c.path, err)
	}
	return version, nil
}

func schemaError(path string, version int) error {
	if version > SchemaVersion {
		return fmt.Errorf("%w: %s has schema %d and this knowledgebase reads %d: upgrade knowledgebase, or set cache.path to a new file",
			ErrSchemaAhead, path, version, SchemaVersion)
	}
	return fmt.Errorf("cache %s has schema %d and this knowledgebase reads %d: run any knowledgebase command that writes it, such as knowledgebase sync, to migrate it",
		path, version, SchemaVersion)
}

type migrationFile struct {
	version int
	name    string
}

func migrationFiles() ([]migrationFile, error) {
	files, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	out := make([]migrationFile, 0, len(files))
	for _, file := range files {
		var version int
		if _, err := fmt.Sscanf(filepath.Base(file), "%04d", &version); err != nil {
			return nil, fmt.Errorf("cache: migration name %q: %w", file, err)
		}
		out = append(out, migrationFile{version: version, name: file})
	}
	return out, nil
}

func latestMigration() int {
	files, err := migrationFiles()
	if err != nil || len(files) == 0 {
		return 0
	}
	return files[len(files)-1].version
}

// migrate brings an older schema up to date, one migration per
// transaction. Pending changes survive every migration; the rest is
// derived and a later sync refills it. Each transaction takes the write
// lock and reads the version again, so two knowledgebase processes opening a cache
// at once migrate it once.
func (c *Cache) migrate() error {
	current, err := c.userVersion()
	if err != nil {
		return err
	}
	if current > SchemaVersion {
		return schemaError(c.path, current)
	}
	files, err := migrationFiles()
	if err != nil {
		return err
	}
	for _, file := range files {
		if file.version <= current {
			continue
		}
		data, err := fs.ReadFile(migrationsFS, file.name)
		if err != nil {
			return err
		}
		tx, err := c.db.Begin()
		if err != nil {
			return classify(c.path, err)
		}
		var now int
		if err := tx.QueryRow("PRAGMA user_version").Scan(&now); err != nil {
			tx.Rollback()
			return classify(c.path, err)
		}
		if now > SchemaVersion {
			tx.Rollback()
			return schemaError(c.path, now)
		}
		if now >= file.version {
			// Another knowledgebase migrated it while this one waited for the lock.
			tx.Rollback()
			continue
		}
		// Comments go first: one may hold a semicolon.
		for _, statement := range strings.Split(stripComments(string(data)), ";") {
			if strings.TrimSpace(statement) == "" {
				continue
			}
			if _, err := tx.Exec(statement); err != nil {
				tx.Rollback()
				return fmt.Errorf("cache: migration %s: %w", file.name, classify(c.path, err))
			}
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", file.version)); err != nil {
			tx.Rollback()
			return classify(c.path, err)
		}
		if err := tx.Commit(); err != nil {
			return classify(c.path, err)
		}
	}
	return nil
}

// stripComments drops SQL line comments. The migrations hold no string
// that contains "--".
func stripComments(statement string) string {
	var b strings.Builder
	for _, line := range strings.Split(statement, "\n") {
		if i := strings.Index(line, "--"); i >= 0 {
			line = line[:i]
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// ensureFTS creates the FTS5 index when SQLite has FTS5, and records which
// search the cache uses. The columns and their text match knowledgebase-server's, so
// an offline --query finds what an online one does.
func (c *Cache) ensureFTS() error {
	_, err := c.db.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS entries_fts USING fts5(
		entry_id UNINDEXED, title, summary, body, tags, keys)`)
	c.fts = err == nil
	mode := SearchFTS5
	if !c.fts {
		mode = SearchLike
	}
	return c.setMeta(context.Background(), c.db, metaSearch, mode)
}

// Path is the cache file.
func (c *Cache) Path() string { return c.path }

// FTS reports whether --query uses FTS5; without it, LIKE.
func (c *Cache) FTS() bool { return c.fts }

// Close closes the cache.
func (c *Cache) Close() error { return c.db.Close() }

type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (c *Cache) meta(ctx context.Context, q execer, key string) (string, error) {
	var value string
	err := q.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", classify(c.path, err)
	}
	return value, nil
}

func (c *Cache) setMeta(ctx context.Context, q execer, key, value string) error {
	_, err := q.ExecContext(ctx,
		"INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value)
	return classify(c.path, err)
}

// State is the cache's sync position and binding.
type State struct {
	// ServerURL is the server the cache is bound to; empty before the
	// first write.
	ServerURL string
	Cursor    int64
	// LastSync is when knowledgebase sync last finished; zero when it never has.
	LastSync time.Time
	// DefinitionsNeedFullSync marks a migrated cache whose old client may
	// have missed a type or key deletion.
	DefinitionsNeedFullSync bool
}

// State reads the binding, the cursor and the last sync.
func (c *Cache) State(ctx context.Context) (State, error) {
	var s State
	var err error
	if s.ServerURL, err = c.meta(ctx, c.db, metaServerURL); err != nil {
		return s, err
	}
	cursor, err := c.meta(ctx, c.db, metaCursor)
	if err != nil {
		return s, err
	}
	if cursor != "" {
		if s.Cursor, err = strconv.ParseInt(cursor, 10, 64); err != nil {
			return s, fmt.Errorf("%w: %s: cursor %q", ErrCorrupt, c.path, cursor)
		}
	}
	needsFull, err := c.meta(ctx, c.db, metaDefinitionsNeedFullSync)
	if err != nil {
		return s, err
	}
	s.DefinitionsNeedFullSync = needsFull == "1"
	last, err := c.meta(ctx, c.db, metaLastSync)
	if err != nil {
		return s, err
	}
	if last != "" {
		if s.LastSync, err = time.Parse(time.RFC3339, last); err != nil {
			return s, fmt.Errorf("%w: %s: last_sync %q", ErrCorrupt, c.path, last)
		}
	}
	return s, nil
}

// CheckServer refuses a cache bound to another server than serverURL. An
// unbound cache passes; its first write binds it.
func (c *Cache) CheckServer(ctx context.Context, serverURL string) error {
	bound, err := c.meta(ctx, c.db, metaServerURL)
	if err != nil {
		return err
	}
	if bound != "" && serverURL != "" && bound != serverURL {
		return &ForeignError{Path: c.path, Bound: bound, Want: serverURL}
	}
	return nil
}

// bind binds the cache to serverURL inside a write transaction, or refuses
// a cache bound to another.
func (c *Cache) bind(ctx context.Context, tx *sql.Tx, serverURL string) error {
	if serverURL == "" {
		return errors.New("cache: no server URL to bind the cache to")
	}
	bound, err := c.meta(ctx, tx, metaServerURL)
	if err != nil {
		return err
	}
	switch bound {
	case serverURL:
		return nil
	case "":
		return c.setMeta(ctx, tx, metaServerURL, serverURL)
	}
	return &ForeignError{Path: c.path, Bound: bound, Want: serverURL}
}

// write runs fn in one immediate transaction.
func (c *Cache) write(ctx context.Context, fn func(*sql.Tx) error) error {
	if c.readOnly {
		return fmt.Errorf("cache %s is open read-only", c.path)
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return classify(c.path, err)
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		var foreign *ForeignError
		if errors.As(err, &foreign) {
			return err
		}
		return classify(c.path, err)
	}
	return classify(c.path, tx.Commit())
}

// PendingCount is the number of the client's own open changes in the cache:
// what `knowledgebase status` shows and what the overlay applies.
func (c *Cache) PendingCount(ctx context.Context) (int, error) {
	var n int
	err := c.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pending_changes WHERE status IN
		('pending','checking','ready','blocked','failed','approved')`).Scan(&n)
	return n, classify(c.path, err)
}

// Info describes the cache as knowledgebase cache verify and clear print it.
func (c *Cache) Info(ctx context.Context) (*domain.CacheInfo, error) {
	state, err := c.State(ctx)
	if err != nil {
		return nil, err
	}
	info := &domain.CacheInfo{
		Kind: domain.KindCache, SchemaVersion: domain.SchemaVersion,
		Path: c.path, ServerURL: state.ServerURL, Schema: SchemaVersion,
		Cursor: state.Cursor, Search: SearchLike,
	}
	if c.fts {
		info.Search = SearchFTS5
	}
	if !state.LastSync.IsZero() {
		info.LastSync = state.LastSync.UTC().Format(time.RFC3339)
	}
	counts := []struct {
		query string
		into  *int
	}{
		{"SELECT COUNT(*) FROM types", &info.Types},
		{"SELECT COUNT(*) FROM keys", &info.Keys},
		{"SELECT COUNT(*) FROM entries WHERE status = 'published'", &info.Entries},
		{"SELECT COUNT(*) FROM entries WHERE status = 'deleted'", &info.Deleted},
		{"SELECT COUNT(*) FROM revisions", &info.Revisions},
		{"SELECT COUNT(*) FROM pending_changes WHERE status IN ('pending','checking','ready','blocked','failed','approved')", &info.PendingChanges},
	}
	for _, count := range counts {
		if err := c.db.QueryRowContext(ctx, count.query).Scan(count.into); err != nil {
			return nil, classify(c.path, err)
		}
	}
	return info, nil
}

// Verify runs SQLite's integrity check: "ok", or what it found, one finding
// per line.
func (c *Cache) Verify(ctx context.Context) (string, error) { return c.check(ctx, "integrity_check") }

// QuickCheck is SQLite's faster check, which skips matching indexes to
// their tables: enough to tell whether a cache can be reused.
func (c *Cache) QuickCheck(ctx context.Context) (string, error) { return c.check(ctx, "quick_check") }

func (c *Cache) check(ctx context.Context, pragma string) (string, error) {
	rows, err := c.db.QueryContext(ctx, "PRAGMA "+pragma)
	if err != nil {
		return "", classify(c.path, err)
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return "", classify(c.path, err)
		}
		found = append(found, line)
	}
	if err := rows.Err(); err != nil {
		return "", classify(c.path, err)
	}
	if len(found) == 1 && found[0] == "ok" {
		return "ok", nil
	}
	return strings.Join(found, "\n"), nil
}

// Cleared counts what Clear removed.
type Cleared struct {
	Types, Keys, Entries, Revisions, PendingChanges int
}

// syncedTables are the tables sync and online reads fill; Clear and a full
// sync empty them.
var syncedTables = []string{"types", "keys", "definition_tombstones", "entries", "entry_tags", "entry_keys", "entry_links", "revisions"}

// clearSynced empties the synced tables and resets the cursor, inside tx.
func (c *Cache) clearSynced(ctx context.Context, tx *sql.Tx) error {
	tables := syncedTables
	if c.fts {
		tables = append(append([]string(nil), tables...), "entries_fts")
	}
	for _, table := range tables {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM meta WHERE key IN (?, ?, ?)", metaCursor, metaLastSync, metaDefinitionsNeedFullSync)
	return err
}

// Clear empties the cache: types, keys, entries, history, the cursor and the
// server binding. The client's change records are deleted only when pending
// is true; otherwise a cache that holds any, open or finished, is left as it
// is and Clear says how many.
// The emptied pages are then vacuumed away, since the cache may have held
// client-sensitive text.
func (c *Cache) Clear(ctx context.Context, pending bool) (Cleared, error) {
	var out Cleared
	err := c.write(ctx, func(tx *sql.Tx) error {
		for _, count := range []struct {
			query string
			into  *int
		}{
			{"SELECT COUNT(*) FROM types", &out.Types},
			{"SELECT COUNT(*) FROM keys", &out.Keys},
			{"SELECT COUNT(*) FROM entries WHERE status = 'published'", &out.Entries},
			{"SELECT COUNT(*) FROM revisions", &out.Revisions},
			{"SELECT COUNT(*) FROM pending_changes", &out.PendingChanges},
		} {
			if err := tx.QueryRowContext(ctx, count.query).Scan(count.into); err != nil {
				return err
			}
		}
		if out.PendingChanges > 0 && !pending {
			return &PendingError{Count: out.PendingChanges}
		}
		if err := c.clearSynced(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM meta WHERE key = ?", metaServerURL); err != nil {
			return err
		}
		if pending {
			if _, err := tx.ExecContext(ctx, "DELETE FROM pending_ops"); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM pending_changes"); err != nil {
				return err
			}
		}
		return nil
	})
	var pendingErr *PendingError
	if errors.As(err, &pendingErr) {
		return out, pendingErr
	}
	if err != nil {
		return out, err
	}
	if !pending {
		out.PendingChanges = 0
	}
	// Best effort: a reader elsewhere can keep VACUUM out; the content is
	// already unreachable.
	_, _ = c.db.ExecContext(ctx, "VACUUM")
	_, _ = c.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return out, nil
}

// PendingError is Clear refusing a cache that holds pending changes.
type PendingError struct{ Count int }

func (e *PendingError) Error() string {
	return fmt.Sprintf("the cache holds %d local %s", e.Count, plural(e.Count, "change", "changes"))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// MoveAside renames a corrupt cache, and its WAL and shared-memory files,
// to <path>.corrupt-<time> so a new one can be built in its place. Nothing
// is deleted: pending changes in the old file can still be recovered by
// hand. It returns the new name of the cache file.
func MoveAside(path string, now time.Time) (string, error) {
	aside := fmt.Sprintf("%s.corrupt-%s", path, now.UTC().Format("20060102T150405Z"))
	if err := os.Rename(path, aside); err != nil {
		return "", fmt.Errorf("cache: move %s aside: %w", path, err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Rename(path+suffix, aside+suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return aside, fmt.Errorf("cache: move %s aside: %w", path+suffix, err)
		}
	}
	return aside, nil
}
