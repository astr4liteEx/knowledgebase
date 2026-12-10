package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/backup"
	"github.com/astr4liteEx/knowledgebase/internal/datalock"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/server"
	"github.com/astr4liteEx/knowledgebase/internal/settings"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/internal/term"
	"github.com/astr4liteEx/knowledgebase/internal/transfer"
	"github.com/astr4liteEx/knowledgebase/internal/version"
)

// Exit codes (cli-tools §5).
const (
	exitOK       = 0
	exitProblems = 1
	exitUsage    = 2
	exitFailed   = 3
)

func fail(stderr io.Writer, code int, format string, args ...any) int {
	fmt.Fprintf(stderr, "%s: "+format+"\n", append([]any{prog}, args...)...)
	return code
}

// lockMessage turns a held data directory lock into the advice for an
// offline command.
func lockMessage(err error, command string) string {
	if errors.Is(err, datalock.ErrLocked) {
		return fmt.Sprintf("%v; stop knowledgebase-server before %s", err, command)
	}
	return err.Error()
}

// backupConfigFor reads the effective backup schedule: the database settings
// over the configuration file, read without writing. With no readable
// database it is the configuration's alone.
func backupConfigFor(ctx context.Context, cfg server.Config) backup.Config {
	resolver := settings.New(nil, cfg.SettingsBase(), nil)
	if st, err := store.OpenReadOnly(cfg.DBPath()); err == nil {
		defer st.Close()
		resolver = settings.New(st, cfg.SettingsBase(), nil)
	}
	snap, err := resolver.Snapshot(ctx)
	if err != nil {
		snap, _ = settings.New(nil, cfg.SettingsBase(), nil).Snapshot(ctx)
	}
	return backup.Config{
		Enabled: snap.Bool(settings.BackupEnabled), Dir: snap.String(settings.BackupDir),
		Every: snap.Duration(settings.BackupEvery), Keep: snap.Int(settings.BackupKeep),
		OnStart: snap.Bool(settings.BackupOnStart),
	}
}

func runBackup(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return fail(stderr, exitUsage, "backup action is required (now, list, verify)")
	}
	switch args[0] {
	case "now":
		return runBackupNow(args[1:], stdout, stderr)
	case "list":
		return runBackupList(args[1:], stdout, stderr)
	case "verify":
		return runBackupVerify(args[1:], stdout, stderr)
	default:
		return fail(stderr, exitUsage, "unknown backup action %q (now, list, verify)", args[0])
	}
}

// runBackupNow takes a backup from a read-only connection, so it is safe
// beside a running server. It prunes like the scheduler and runs the
// post-backup command, but stores no status in the database.
func runBackupNow(args []string, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("backup now", stderr)
	dir := fs.String("dir", "", "backup directory (default: the backup.dir setting)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return exitUsage
	}
	cfg, err := loadConfig(*configPath, *dataDir)
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	ctx := context.Background()
	schedule := backupConfigFor(ctx, cfg)
	if *dir != "" {
		schedule.Dir = *dir
	}
	st, err := store.OpenReadOnly(cfg.DBPath())
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	defer st.Close()
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	m := backup.NewManager(st, func(context.Context) (backup.Config, error) { return schedule, nil }, cfg.Backup.After, logger)
	run, err := m.Run(ctx, backup.TriggerCLI, store.Actor{ID: "cli", Name: "knowledgebase-server backup"})
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	if run.Status != store.BackupOK {
		return fail(stderr, exitFailed, "backup failed: %s", run.Error)
	}
	fmt.Fprintln(stdout, filepath.Join(schedule.Dir, run.Name))
	fmt.Fprintf(stderr, "%s: backed up %s (%d bytes, sha256 %s)\n", prog, run.Name, run.Bytes, run.SHA256)
	for _, name := range run.Pruned {
		fmt.Fprintf(stderr, "%s: pruned %s (keep %d)\n", prog, name, schedule.Keep)
	}
	if run.Error != "" {
		fmt.Fprintf(stderr, "%s: warning: %s\n", prog, run.Error)
	}
	if run.Hook == store.HookFailed {
		return fail(stderr, exitProblems, "%s; the backup is kept", run.HookError)
	}
	return exitOK
}

func runBackupList(args []string, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("backup list", stderr)
	dir := fs.String("dir", "", "backup directory (default: the backup.dir setting)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return exitUsage
	}
	cfg, err := loadConfig(*configPath, *dataDir)
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	target := *dir
	if target == "" {
		target = backupConfigFor(context.Background(), cfg).Dir
	}
	list, err := backup.List(target)
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	w := bufio.NewWriter(stdout)
	for _, info := range list {
		sum := info.SHA256
		if sum == "" {
			sum = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\n", info.Name, info.Kind, info.Time.Format(time.RFC3339), info.Bytes, sum)
	}
	if err := w.Flush(); err != nil {
		return exitFailed
	}
	return exitOK
}

func runBackupVerify(args []string, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("backup verify", stderr)
	dir := fs.String("dir", "", "backup directory (default: the backup.dir setting)")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	cfg, err := loadConfig(*configPath, *dataDir)
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	target := *dir
	if target == "" {
		target = backupConfigFor(context.Background(), cfg).Dir
	}
	var paths []string
	if fs.NArg() == 0 {
		list, err := backup.List(target)
		if err != nil {
			return fail(stderr, exitFailed, "%v", err)
		}
		for _, info := range list {
			paths = append(paths, info.Path)
		}
		if len(paths) == 0 {
			return fail(stderr, exitProblems, "no backups in %s", target)
		}
	}
	for _, arg := range fs.Args() {
		if strings.ContainsRune(arg, filepath.Separator) {
			paths = append(paths, arg)
		} else {
			paths = append(paths, filepath.Join(target, arg))
		}
	}
	code := exitOK
	for _, path := range paths {
		v := backup.Verify(context.Background(), path)
		if !v.OK {
			fmt.Fprintf(stdout, "failed\t%s\t%s\n", v.Name, v.Error)
			fmt.Fprintf(stderr, "%s: %s: %s\n", prog, path, v.Error)
			code = exitProblems
			continue
		}
		entries := 0
		if v.Counts != nil {
			entries = v.Counts.Entries
		}
		fmt.Fprintf(stdout, "ok\t%s\tchecksum %s\tschema %d\t%d entries\n", v.Name, v.Checksum, v.Schema, entries)
	}
	return code
}

// runRestore puts a backup in place as the data directory's database. It
// runs only when no server holds the data directory, verifies the backup
// first, moves an existing database aside rather than deleting it, and
// records the restore in the restored database's audit log.
func runRestore(args []string, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("restore", stderr)
	from := fs.String("from", "", "backup file to restore")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return exitUsage
	}
	if *from == "" || *dataDir == "" {
		return fail(stderr, exitUsage, "restore needs --from <backup> and --data <dir>")
	}
	cfg, err := loadConfig(*configPath, *dataDir)
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	lock, err := datalock.Acquire(cfg.DataDir)
	if err != nil {
		return fail(stderr, exitFailed, "%s", lockMessage(err, "a restore"))
	}
	defer lock.Release()
	ctx := context.Background()
	v := backup.Verify(ctx, *from)
	if !v.OK {
		return fail(stderr, exitProblems, "%s is not a good backup: %s", *from, v.Error)
	}
	if v.Schema > store.SchemaVersion {
		return fail(stderr, exitProblems, "%s has schema %d; this knowledgebase-server reads %d", *from, v.Schema, store.SchemaVersion)
	}
	if v.Checksum == backup.ChecksumMissing {
		fmt.Fprintf(stderr, "%s: warning: %s has no .sha256 sidecar; restoring on the integrity check alone\n", prog, *from)
	}
	dbPath := cfg.DBPath()
	stamp := time.Now().UTC().Format("20060102T150405Z")
	var movedAside string
	if _, err := os.Stat(dbPath); err == nil {
		movedAside = dbPath + ".before-restore-" + stamp
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if err := os.Rename(dbPath+suffix, movedAside+suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fail(stderr, exitFailed, "move the current database aside: %v", err)
			}
		}
	}
	if err := copyFile(*from, dbPath); err != nil {
		return fail(stderr, exitFailed, "copy the backup into place: %v", err)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return fail(stderr, exitFailed, "open the restored database: %v", err)
	}
	defer st.Close()
	if problems, err := st.IntegrityCheck(ctx); err != nil || len(problems) > 0 {
		return fail(stderr, exitFailed, "the restored database failed its integrity check: %v %s", err, strings.Join(problems, "; "))
	}
	counts, err := st.Counts(ctx)
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	detail, _ := json.Marshal(map[string]any{"from": *from, "sha256": v.SHA256, "checksum": v.Checksum, "moved_aside": movedAside, "counts": counts})
	if err := st.AppendAudit(ctx, store.AuditEntry{ActorID: "cli", ActorName: "knowledgebase-server restore", Action: "restore", Target: filepath.Base(*from), Detail: string(detail)}); err != nil {
		return fail(stderr, exitFailed, "record the restore: %v", err)
	}
	fmt.Fprintf(stdout, "restored %s into %s\n", *from, dbPath)
	fmt.Fprintf(stdout, "sha256 %s (sidecar %s)\n", v.SHA256, v.Checksum)
	if movedAside != "" {
		fmt.Fprintf(stdout, "moved the previous database to %s\n", movedAside)
	}
	fmt.Fprintf(stdout, "entries %d · types %d · keys %d · changes %d · cursor %d\n", counts.Entries, counts.Types, counts.Keys, counts.Changes, counts.Cursor)
	fmt.Fprintf(stdout, "next: start knowledgebase-server serve, watch /readyz, run knowledgebase-server verify, then sync a client\n")
	return exitOK
}

func copyFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	tmp := to + ".restoring"
	dst, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		os.Remove(tmp)
		return err
	}
	if err := dst.Sync(); err != nil {
		dst.Close()
		os.Remove(tmp)
		return err
	}
	if err := dst.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, to)
}

// runVerify checks the live database without writing to it: its schema
// against this build, its integrity and its counts.
func runVerify(args []string, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("verify", stderr)
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return exitUsage
	}
	cfg, err := loadConfig(*configPath, *dataDir)
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	st, err := store.OpenReadOnly(cfg.DBPath())
	if errors.Is(err, store.ErrSchemaBehind) || errors.Is(err, store.ErrSchemaAhead) {
		fmt.Fprintf(stdout, "failed\tschema\t%v\n", err)
		return fail(stderr, exitProblems, "%v", err)
	}
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	defer st.Close()
	ctx := context.Background()
	problems, err := st.IntegrityCheck(ctx)
	if err != nil {
		return fail(stderr, exitFailed, "integrity check: %v", err)
	}
	if len(problems) > 0 {
		fmt.Fprintf(stdout, "failed\tintegrity\t%s\n", strings.Join(problems, "; "))
		return fail(stderr, exitProblems, "integrity check failed; restore the last good backup")
	}
	counts, err := st.Counts(ctx)
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	fmt.Fprintf(stdout, "ok\tintegrity\tschema %d (current)\t%d entries\t%d types\t%d keys\t%d changes\tcursor %d\n",
		store.SchemaVersion, counts.Entries, counts.Types, counts.Keys, counts.Changes, counts.Cursor)
	return exitOK
}

// runExport writes the JSONL export from a read-only connection, so it is
// safe beside a running server. --out writes a file atomically (0600).
func runExport(args []string, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("export", stderr)
	out := fs.String("out", "", "write to this file instead of stdout")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return exitUsage
	}
	cfg, err := loadConfig(*configPath, *dataDir)
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	st, err := store.OpenReadOnly(cfg.DBPath())
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	defer st.Close()
	var w io.Writer = stdout
	var file *os.File
	var tmp string
	if *out != "" {
		tmp = *out + ".tmp"
		file, err = os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return fail(stderr, exitFailed, "%v", err)
		}
		defer os.Remove(tmp)
		w = file
	}
	header, err := transfer.Export(context.Background(), st, w, time.Now(), version.Get())
	if err != nil {
		if file != nil {
			file.Close()
		}
		if errors.Is(err, syscall.EPIPE) {
			// export | head is normal use.
			return exitOK
		}
		return fail(stderr, exitFailed, "export: %v", err)
	}
	if file != nil {
		if err := file.Sync(); err != nil {
			file.Close()
			return fail(stderr, exitFailed, "%v", err)
		}
		if err := file.Close(); err != nil {
			return fail(stderr, exitFailed, "%v", err)
		}
		if err := os.Rename(tmp, *out); err != nil {
			return fail(stderr, exitFailed, "%v", err)
		}
	}
	fmt.Fprintf(stderr, "%s: exported %d types, %d keys and %d entries at cursor %d\n", prog, header.Counts.Types, header.Counts.Keys, header.Counts.Entries, header.Cursor)
	return exitOK
}

// runImport applies an export offline: it holds the data directory lock, so
// it refuses to run beside a server (use POST /api/v1/import there).
// Problems are report problem records on stdout and lines on stderr.
func runImport(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("import", stderr)
	dryRun := fs.Bool("dry-run", false, "check everything and write nothing")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 1 {
		return fail(stderr, exitUsage, "import needs one export file, or - for stdin")
	}
	name := fs.Arg(0)
	cfg, err := loadConfig(*configPath, *dataDir)
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	var input io.Reader = stdin
	if name != "-" {
		f, err := os.Open(name)
		if err != nil {
			return fail(stderr, exitProblems, "%v", err)
		}
		defer f.Close()
		input = f
	} else if term.IsTerminal(stdin) {
		return fail(stderr, exitUsage, "no input: name an export file, or pipe one in")
	}
	st, lock, err := openOwned(cfg, stderr)
	if err != nil {
		return fail(stderr, exitFailed, "%s", lockMessage(err, "an import (or use POST /api/v1/import)"))
	}
	defer lock.Release()
	defer st.Close()
	bundle, header, problems, err := transfer.Read(input, name)
	if err != nil {
		return fail(stderr, exitFailed, "%v", err)
	}
	var result *store.ImportResult
	if !problems.HasErrors() && header != nil {
		source, _ := json.Marshal(header)
		result, err = st.Import(context.Background(), bundle, store.ImportOptions{
			DryRun: *dryRun, Actor: store.Actor{ID: "cli", Name: "knowledgebase-server import"},
			Message: fmt.Sprintf("Import %d entries from a knowledgebase %s export of %s", header.Counts.Entries, header.Server.Version, header.ExportedAt),
			Source:  source,
		})
		if err != nil {
			return fail(stderr, exitFailed, "import: %v", err)
		}
		problems = append(problems, result.Problems...)
	}
	if code := printProblems(problems, stdout, stderr); code != exitOK {
		fmt.Fprintf(stderr, "%s: import refused; nothing was written\n", prog)
		return code
	}
	verb := "imported"
	if *dryRun {
		verb = "dry run: would import"
	}
	fmt.Fprintf(stderr, "%s: %s %d entries in %d change(s); types %d new, %d unchanged; keys %d new, %d unchanged\n",
		prog, verb, result.EntriesCreated, result.ChangeCount, len(result.TypesCreated), len(result.TypesUnchanged),
		len(result.KeysCreated), len(result.KeysUnchanged))
	return exitOK
}

// printProblems writes each problem as an report problem record on stdout and a
// message on stderr, and returns exit 1 when any is an error.
func printProblems(problems domain.Problems, stdout, stderr io.Writer) int {
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	code := exitOK
	for _, prob := range problems {
		prob.Command = prog
		_ = enc.Encode(prob)
		where := prob.Path
		if prob.Line > 0 {
			where = fmt.Sprintf("%s:%d", prob.Path, prob.Line)
		}
		level := ""
		if prob.Level == domain.LevelWarning {
			level = "warning: "
		} else {
			code = exitProblems
		}
		fmt.Fprintf(stderr, "%s: %s: %s%s\n", prog, where, level, prob.Message)
	}
	return code
}
