package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// migrations is the migration set; tests swap it to prove the pre-migration
// path with a fake later migration.
var migrations fs.FS = migrationsFS

// SchemaVersion is the newest schema the embedded migrations create. A
// database is current when its user_version equals it.
var SchemaVersion = latestMigration()

// Schema errors. A database newer than the build is always refused: the
// build cannot know what the newer schema means.
var (
	ErrSchemaBehind = errors.New("store: database schema is behind this build")
	ErrSchemaAhead  = errors.New("store: database schema is newer than this build")
	ErrReadOnly     = errors.New("store: opened read-only")
)

// Migration describes the migrations an open is about to run on an existing
// database. Snapshot and Setting read the database as it is, before any
// migration touches it.
type Migration struct {
	Path string
	From int
	To   int
	// Snapshot writes a consistent copy of the unmigrated database to dest
	// with VACUUM INTO. dest must not exist or must be an empty file.
	Snapshot func(ctx context.Context, dest string) error
	// Setting reads one application setting from the unmigrated database.
	Setting func(ctx context.Context, key string) (string, bool, error)
}

// OpenOptions controls how Open treats a database whose schema is behind.
type OpenOptions struct {
	// NoMigrate refuses a database whose schema is behind this build instead
	// of migrating it, for commands that must not change the schema.
	NoMigrate bool
	// BeforeMigrate runs before migrations touch an existing database (one
	// with user_version above 0). knowledgebase-server takes the pre-migration backup
	// here. An error refuses the migration and the open.
	BeforeMigrate func(ctx context.Context, m Migration) error
}

// Open opens or creates the database at path, runs embedded migrations and
// prepares the FTS capability. The caller closes the store. Commands that
// own a data directory use OpenWith with a BeforeMigrate backup instead.
func Open(path string) (*Store, error) { return OpenWith(path, OpenOptions{}) }

// OpenWith opens or creates the database at path with the given schema
// handling.
func OpenWith(path string, opts OpenOptions) (*Store, error) {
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
	if err := migrateWith(write, path, opts); err != nil {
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

// OpenReadOnly opens an existing database for reading only: no migrations,
// no FTS setup and no writes, so it is safe beside a running server. It
// refuses a schema other than this build's, because every query assumes it.
func OpenReadOnly(path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	values := url.Values{}
	values.Set("mode", "ro")
	for _, pragma := range []string{"busy_timeout(5000)", "query_only(1)", "foreign_keys(1)"} {
		values.Add("_pragma", pragma)
	}
	read, err := sql.Open("sqlite", fileURI(path, values))
	if err != nil {
		return nil, fmt.Errorf("store: open read-only: %w", err)
	}
	read.SetMaxOpenConns(4)
	read.SetMaxIdleConns(4)
	var version int
	if err := read.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		read.Close()
		return nil, fmt.Errorf("store: read schema version: %w", err)
	}
	if err := schemaCurrent(version); err != nil {
		read.Close()
		return nil, err
	}
	var fts, rebuild int
	var mode string
	if err := read.QueryRow(`SELECT
		(SELECT COUNT(*) FROM sqlite_master WHERE name = 'entries_fts'),
		COALESCE((SELECT value FROM meta WHERE key = 'fts'), ''),
		EXISTS(SELECT 1 FROM meta WHERE key = 'fts_rebuild_required' AND value = '1')`).Scan(&fts, &mode, &rebuild); err != nil {
		read.Close()
		return nil, err
	}
	// A migration or an interrupted rebuild can leave an old or absent
	// index in a current-schema database. Only a writer may repair it.
	return &Store{path: path, write: read, read: read, now: time.Now, fts: fts > 0 && mode == "fts5" && rebuild == 0, readOnly: true}, nil
}

// ReadOnly reports whether the store was opened with OpenReadOnly.
func (s *Store) ReadOnly() bool { return s.readOnly }

func schemaCurrent(version int) error {
	switch {
	case version > SchemaVersion:
		return fmt.Errorf("%w: database schema %d, this build reads %d; use a newer knowledgebase-server", ErrSchemaAhead, version, SchemaVersion)
	case version < SchemaVersion:
		return fmt.Errorf("%w: database schema %d, this build needs %d; start knowledgebase-server serve to migrate it (it backs up first)", ErrSchemaBehind, version, SchemaVersion)
	}
	return nil
}

type migrationFile struct {
	version int
	name    string
}

func migrationFiles() ([]migrationFile, error) {
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	out := make([]migrationFile, 0, len(files))
	for _, file := range files {
		var version int
		if _, err := fmt.Sscanf(filepath.Base(file), "%04d", &version); err != nil {
			return nil, fmt.Errorf("store: migration name %q: %w", file, err)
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

// migrateWith applies pending migrations, each in its own transaction, after
// the options' checks. It runs on the single writer before any reader opens.
func migrateWith(db *sql.DB, path string, opts OpenOptions) error {
	ctx := context.Background()
	var current int
	if err := db.QueryRow("PRAGMA user_version").Scan(&current); err != nil {
		return fmt.Errorf("store: read schema version: %w", err)
	}
	if current > SchemaVersion {
		return schemaCurrent(current)
	}
	if current == SchemaVersion {
		return nil
	}
	if current > 0 {
		if opts.NoMigrate {
			return schemaCurrent(current)
		}
		if opts.BeforeMigrate != nil {
			m := Migration{
				Path: path, From: current, To: SchemaVersion,
				Snapshot: func(ctx context.Context, dest string) error {
					_, err := db.ExecContext(ctx, "VACUUM INTO ?", dest)
					return err
				},
				Setting: func(ctx context.Context, key string) (string, bool, error) {
					var value string
					err := db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&value)
					if errors.Is(err, sql.ErrNoRows) {
						return "", false, nil
					}
					if err != nil {
						return "", false, err
					}
					return value, true, nil
				},
			}
			if err := opts.BeforeMigrate(ctx, m); err != nil {
				return fmt.Errorf("store: before migrating schema %d to %d: %w", current, SchemaVersion, err)
			}
		}
	}
	files, err := migrationFiles()
	if err != nil {
		return err
	}
	for _, file := range files {
		if file.version <= current {
			continue
		}
		data, err := fs.ReadFile(migrations, file.name)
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
				return fmt.Errorf("store: migration %s: %w", file.name, err)
			}
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", file.version)); err != nil {
			tx.Rollback()
			return fmt.Errorf("store: set schema version %d: %w", file.version, err)
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		current = file.version
	}
	return nil
}
