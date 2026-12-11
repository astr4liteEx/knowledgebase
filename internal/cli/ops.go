package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/backup"
	"github.com/astr4liteEx/knowledgebase/internal/datalock"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/internal/transfer"
	"github.com/astr4liteEx/knowledgebase/internal/version"
)

// The local operations commands: backup, restore, verify, export, import and
// search. They act on the one local SQLite database and add no server,
// network or cache. See docs/backup-restore.md.

func backupCommand() *Command {
	return &Command{
		Name:    "backup",
		Summary: "Write a consistent snapshot of the local database",
		Usage:   "backup [--dir <dir>]",
		Output:  "text",
		Roles:   []string{"source"},
		Flags: []Flag{
			{Name: "dir", Value: "<dir>", Help: "Write the snapshot here instead of backup.dir", Complete: CompleteFiles},
		},
		Notes: "Takes the data-directory lock, so no other local writer runs, and writes a VACUUM INTO snapshot " +
			"to backup.dir (or --dir). The snapshot is checked with PRAGMA integrity_check, hashed into a " +
			".sha256 sidecar and renamed into place atomically. The data directory must already hold a database. " +
			"Backups are not encrypted; copy them with age, gpg or restic if the medium is untrusted.",
		Run: runBackup,
	}
}

func runBackup(c *Context) int {
	if len(c.Args) > 0 {
		return c.Usage("backup takes no arguments")
	}
	dataDir, _, err := c.localDataDir()
	if err != nil {
		return c.Fail(err)
	}
	path := filepath.Join(dataDir, localDatabaseName)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return c.Fail(fmt.Errorf("no local database at %s; a local type or key write creates it", path))
	} else if err != nil {
		return c.Fail(fmt.Errorf("inspect %s: %w", path, err))
	}
	dir := strings.TrimSpace(c.Flags.String("dir"))
	if dir == "" {
		dir, err = c.backupDir()
		if err != nil {
			return c.Fail(err)
		}
	}
	if dir == "" {
		return c.Fail(errors.New("backup.dir is empty"))
	}
	db, code := c.openLocalWrite()
	if db == nil {
		return code
	}
	defer db.close()
	info, err := backup.Snapshot(c.Ctx, db.st, dir, backup.SnapshotName(c.Env.Now()))
	if err != nil {
		return c.Fail(err)
	}
	fmt.Fprintf(c.Env.Stdout, "backup: %s\nbytes: %d\nsha256: %s\n", info.Path, info.Bytes, info.SHA256)
	return ExitOK
}

func restoreCommand() *Command {
	return &Command{
		Name:    "restore",
		Summary: "Replace the local database from a verified snapshot",
		Usage:   "restore [--yes] <file>",
		Output:  "text",
		Roles:   []string{"sink"},
		Args:    CompleteFiles,
		Flags: []Flag{
			{Name: "yes", Help: "Replace the database without asking"},
		},
		Notes: "Takes the data-directory lock, verifies the snapshot and its .sha256 sidecar, migrates the copy to " +
			"this build's schema and only then renames it into place. The previous database, and any -wal/-shm " +
			"beside it, are moved aside with a .before-restore-<stamp> suffix. A bare file name is looked up in " +
			"backup.dir. Off a terminal, pass --yes. Stop readers first: writes take the lock, reads do not.",
		Run: runRestore,
	}
}

func runRestore(c *Context) int {
	if len(c.Args) != 1 {
		return c.Usage("name one backup file")
	}
	src := c.Args[0]
	if filepath.Base(src) == src {
		if dir, err := c.backupDir(); err == nil && dir != "" {
			if candidate := filepath.Join(dir, src); fileExists(candidate) {
				src = candidate
			}
		}
	}
	if !c.Flags.Bool("yes") {
		ok, asked := c.confirm("replace the local database with " + src + "?")
		if !asked {
			return c.Usage("restoring replaces the local database; pass --yes")
		}
		if !ok {
			fmt.Fprintln(c.Env.Stderr, "knowledgebase: restore cancelled")
			return ExitFailed
		}
	}
	dir, _, err := c.localDataDir()
	if err != nil {
		return c.Fail(err)
	}
	lock, err := datalock.Acquire(dir)
	if err != nil {
		return c.Fail(err)
	}
	defer lock.Release()
	result, err := backup.Restore(c.Ctx, src, dir, localDatabaseName, c.Env.Now(), func(ctx context.Context, path string) error {
		st, err := store.Open(path)
		if err != nil {
			return err
		}
		return st.Close()
	})
	if err != nil {
		return c.Fail(err)
	}
	fmt.Fprintf(c.Env.Stdout, "restored: %s\nfrom: %s\nschema: %d\n", result.Path, result.Backup, result.Schema)
	if result.Counts != nil {
		fmt.Fprintf(c.Env.Stdout, "types: %d\nkeys: %d\nentries: %d\nchanges: %d\n",
			result.Counts.Types, result.Counts.Keys, result.Counts.Entries, result.Counts.Changes)
	}
	for _, path := range result.Preserved {
		fmt.Fprintf(c.Env.Stdout, "previous: %s\n", path)
	}
	return ExitOK
}

func verifyCommand() *Command {
	return &Command{
		Name:    "verify",
		Summary: "Check the local database or a backup snapshot",
		Usage:   "verify [<file>]",
		Output:  "text",
		Roles:   []string{"source"},
		Args:    CompleteFiles,
		Notes: "With no file, runs PRAGMA integrity_check on the local database and prints its counts. With a " +
			"backup file, also checks its .sha256 sidecar and reports a missing or mismatched checksum. It reads " +
			"only and takes no writer lock.",
		Run: runVerify,
	}
}

func runVerify(c *Context) int {
	if len(c.Args) > 1 {
		return c.Usage("verify takes at most one file")
	}
	if len(c.Args) == 1 {
		v := backup.Verify(c.Ctx, c.Args[0])
		fmt.Fprintf(c.Env.Stdout, "file: %s\nbytes: %d\nchecksum: %s\nschema: %d\n", v.Path, v.Bytes, v.Checksum, v.Schema)
		if v.Counts != nil {
			fmt.Fprintf(c.Env.Stdout, "types: %d\nkeys: %d\nentries: %d\nchanges: %d\n",
				v.Counts.Types, v.Counts.Keys, v.Counts.Entries, v.Counts.Changes)
		}
		if !v.OK {
			c.Diag.Errorf("%s", v.Error)
			return ExitProblems
		}
		fmt.Fprintln(c.Env.Stdout, "integrity: ok")
		return ExitOK
	}
	dir, _, err := c.localDataDir()
	if err != nil {
		return c.Fail(err)
	}
	path := filepath.Join(dir, localDatabaseName)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return c.Fail(fmt.Errorf("no local database at %s", path))
	} else if err != nil {
		return c.Fail(fmt.Errorf("inspect %s: %w", path, err))
	}
	db, code := c.openLocalRead()
	if db == nil {
		return code
	}
	defer db.close()
	problems, err := db.st.IntegrityCheck(c.Ctx)
	if err != nil {
		return c.Fail(err)
	}
	counts, err := db.st.Counts(c.Ctx)
	if err != nil {
		return c.Fail(err)
	}
	fmt.Fprintf(c.Env.Stdout, "file: %s\nschema: %d\ntypes: %d\nkeys: %d\nentries: %d\nchanges: %d\n",
		path, store.SchemaVersion, counts.Types, counts.Keys, counts.Entries, counts.Changes)
	if len(problems) > 0 {
		for _, problem := range problems {
			c.Diag.Errorf("%s", problem)
		}
		return ExitProblems
	}
	fmt.Fprintln(c.Env.Stdout, "integrity: ok")
	return ExitOK
}

func exportCommand() *Command {
	return &Command{
		Name:    "export",
		Summary: "Export definitions and published entries as JSON Lines",
		Usage:   "export [<file>]",
		Output:  "records",
		Roles:   []string{"source"},
		Args:    CompleteFiles,
		Notes: "Writes one kb-export header, then every type, key and published entry. History, changes, check " +
			"runs, audit, settings and dormant auth tables are not exported. Without a file the stream goes to " +
			"stdout; with a file it is written to a temporary file and renamed into place. An export is for " +
			"portability, not a backup: use backup for history and settings.",
		Run: runExport,
	}
}

func runExport(c *Context) int {
	if len(c.Args) > 1 {
		return c.Usage("export takes at most one file")
	}
	db, code := c.openLocalRead()
	if db == nil {
		return code
	}
	defer db.close()
	if len(c.Args) == 0 {
		if _, err := transfer.Export(c.Ctx, db.st, c.Env.Stdout, c.Env.Now(), version.Get()); err != nil {
			return c.Fail(err)
		}
		return ExitOK
	}
	path := c.Args[0]
	dir := filepath.Dir(path)
	if dir == "" {
		dir = "."
	}
	tmp, err := os.CreateTemp(dir, ".kb-export-*.tmp")
	if err != nil {
		return c.Fail(fmt.Errorf("export: create temporary file in %s: %w", dir, err))
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpName)
		}
	}()
	header, err := transfer.Export(c.Ctx, db.st, tmp, c.Env.Now(), version.Get())
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return c.Fail(fmt.Errorf("export: %w", err))
	}
	if err := os.Rename(tmpName, path); err != nil {
		return c.Fail(fmt.Errorf("export: put %s in place: %w", path, err))
	}
	keep = true
	fmt.Fprintf(c.Env.Stdout, "exported: %s\ntypes: %d\nkeys: %d\nentries: %d\n",
		path, header.Counts.Types, header.Counts.Keys, header.Counts.Entries)
	return ExitOK
}

func importCommand() *Command {
	return &Command{
		Name:    "import",
		Summary: "Import definitions and published entries from JSON Lines",
		Usage:   "import [--dry-run] [<file>]",
		Output:  "text",
		Roles:   []string{"sink"},
		Args:    CompleteFiles,
		Flags: []Flag{
			{Name: "dry-run", Help: "Validate and report without writing anything"},
		},
		Notes: "Reads an export from a file or stdin, validates every record, definition, entry, ID and slug, then " +
			"imports all of it or nothing in one writer transaction. Existing identical types and keys are kept; " +
			"a conflicting definition or existing entry refuses the import. It takes the data-directory lock and " +
			"keeps the entries' timestamps and revisions. --dry-run needs an existing local database.",
		Run: runImport,
	}
}

func runImport(c *Context) int {
	if len(c.Args) > 1 {
		return c.Usage("import takes at most one file")
	}
	path := "-"
	var r io.Reader = c.Env.Stdin
	if len(c.Args) == 1 {
		path = c.Args[0]
		f, err := os.Open(path)
		if err != nil {
			return c.Fail(fmt.Errorf("import: %w", err))
		}
		defer f.Close()
		r = f
	}
	bundle, header, problems, err := transfer.Read(r, path)
	if err != nil {
		return c.Fail(err)
	}
	for _, p := range problems {
		c.Problem(p)
	}
	if problems.HasErrors() {
		return ExitProblems
	}
	if c.Flags.Bool("dry-run") {
		dir, _, err := c.localDataDir()
		if err != nil {
			return c.Fail(err)
		}
		dbPath := filepath.Join(dir, localDatabaseName)
		if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
			return c.Fail(fmt.Errorf("no local database at %s; a dry run writes nothing, so run import without --dry-run to create it", dbPath))
		} else if err != nil {
			return c.Fail(fmt.Errorf("inspect %s: %w", dbPath, err))
		}
	}
	db, code := c.openLocalWrite()
	if db == nil {
		return code
	}
	defer db.close()
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return c.Fail(err)
	}
	actor := localActor()
	result, err := db.st.Import(c.Ctx, bundle, store.ImportOptions{
		DryRun:  c.Flags.Bool("dry-run"),
		Actor:   store.Actor{ID: actor.ID, Name: actor.Name},
		Message: "Import " + path, Source: headerJSON, Now: c.Env.Now(),
	})
	if err != nil {
		return c.localProblems(err)
	}
	for _, p := range result.Problems {
		c.Problem(p)
	}
	mode := "import"
	if result.DryRun {
		mode = "import dry run"
	}
	fmt.Fprintf(c.Env.Stdout, "%s: %s\ntypes created: %d\nkeys created: %d\nentries created: %d\nchanges: %d\n",
		mode, path, len(result.TypesCreated), len(result.KeysCreated), result.EntriesCreated, result.ChangeCount)
	if result.ImportID != "" {
		fmt.Fprintf(c.Env.Stdout, "import id: %s\n", result.ImportID)
	}
	if result.Problems.HasErrors() {
		return ExitProblems
	}
	return ExitOK
}

func searchCommand() *Command {
	return &Command{
		Name:    "search",
		Summary: "Search published entries with the local full-text index",
		Usage: "search <query>... [--type <type>]... [--tag <tag>]... [--all-tags] [--key <name>=<value>]... " +
			"[--sort type|title|updated] [--limit <n>]",
		Output: "records",
		Roles:  []string{"source"},
		Flags: []Flag{
			{Name: "type", Value: "<type>", Help: "Entries of this type; several OR together", Repeat: true, Complete: CompleteType},
			{Name: "tag", Value: "<tag>", Help: "Entries with this tag; several OR together", Repeat: true, Complete: CompleteTag},
			{Name: "all-tags", Help: "Entries with every --tag, not any"},
			{Name: "key", Value: "<name>=<value>", Help: "Entries with this exact key value; values of one key OR, keys AND", Repeat: true},
			{Name: "sort", Value: "<order>", Help: "type (then slug, the default), title, or updated (newest first)"},
			{Name: "limit", Value: "<n>", Help: "At most this many entries"},
		},
		Notes: "Joins the local FTS5 index on titles, summaries, content, tags and keys, with the same filters as " +
			"entry get. When the bundled SQLite has no FTS5, the same search falls back to a LIKE scan. Reads the " +
			"local database and writes kb-entry records; one entry is shown in detail on a terminal.",
		Run: runSearch,
	}
}

func runSearch(c *Context) int {
	if len(c.Args) == 0 {
		return c.Usage("name at least one search term")
	}
	f, code := c.entryFilter()
	if code != ExitOK {
		return code
	}
	f.Query = strings.Join(c.Args, " ")
	s, code := c.source()
	if s == nil {
		return code
	}
	defer s.close()
	entries, err := s.entries(f)
	if err != nil {
		return c.Fail(err)
	}
	if c.Out.Tables() && len(entries) == 1 {
		c.entryDetail(s, entries[0])
	}
	for _, e := range entries {
		if c.Out.Record(e) != nil || c.Out.Broken() {
			break
		}
	}
	return ExitOK
}

func (c *Context) backupDir() (string, error) {
	cfg, err := c.Config()
	if err != nil {
		return "", err
	}
	dir := strings.TrimSpace(cfg.Get("backup.dir"))
	if dir == "" {
		data, _, err := c.localDataDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(data, "backups")
	}
	return dir, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
