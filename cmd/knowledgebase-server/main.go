// Command knowledgebase-server is the knowledge base server: API, admin UI, review
// pipeline, checks and backups, plus the offline maintenance commands
// (backup, restore, verify, export, import). See .design/02-architecture.md
// and .design/13-operations.md.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/backup"
	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/datalock"
	"github.com/astr4liteEx/knowledgebase/internal/render"
	"github.com/astr4liteEx/knowledgebase/internal/seedstore"
	"github.com/astr4liteEx/knowledgebase/internal/server"
	"github.com/astr4liteEx/knowledgebase/internal/settings"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/internal/version"
)

const prog = "knowledgebase-server"

func main() {
	os.Exit(runWithInput(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run is the command without stdin, for tests and commands that read none.
func run(args []string, stdout, stderr io.Writer) int {
	return runWithInput(args, os.Stdin, stdout, stderr)
}

func runWithInput(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		usage(stdout)
		return 0
	case "--version", "version":
		fmt.Fprintf(stdout, "%s %s\n", prog, version.Get())
		return 0
	case "--describe":
		fmt.Fprintf(stdout, `{"summary":"Serve a knowledge base API, admin UI and review pipeline","usage":"knowledgebase-server <command> [flags]","version":"%s"}`+"\n", version.Get())
		return 0
	case "init":
		return runInit(args[1:], stdout, stderr)
	case "seed":
		return runSeed(args[1:], stdout, stderr)
	case "serve":
		return runServe(args[1:], stdout, stderr)
	case "token":
		return runToken(args[1:], stdout, stderr)
	case "healthcheck":
		return runHealthcheck(args[1:], stdout, stderr)
	case "backup":
		return runBackup(args[1:], stdout, stderr)
	case "restore":
		return runRestore(args[1:], stdout, stderr)
	case "verify":
		return runVerify(args[1:], stdout, stderr)
	case "export":
		return runExport(args[1:], stdout, stderr)
	case "import":
		return runImport(args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "%s: unknown command %q (see %s help)\n", prog, args[0], prog)
		return 2
	}
}

func usage(w io.Writer) {
	fmt.Fprintf(w, `%s %s: serve a knowledge base API and admin UI

usage:
  knowledgebase-server serve [--config file] [--listen addr] [--data dir] [--base-url url]
  knowledgebase-server init [--config file] [--data dir] [--admin-name name] [--demo]
  knowledgebase-server seed [--config file] [--data dir] [--demo]
  knowledgebase-server token create --name name [--role admin|client|custom] [--scope scope]...
  knowledgebase-server token list [--config file] [--data dir]
  knowledgebase-server token revoke <id> [--config file] [--data dir]
  knowledgebase-server backup now [--config file] [--data dir] [--dir dir]
  knowledgebase-server backup list [--config file] [--data dir] [--dir dir]
  knowledgebase-server backup verify [--config file] [--data dir] [--dir dir] [name|path]...
  knowledgebase-server restore --from file --data dir [--config file]
  knowledgebase-server verify [--config file] [--data dir]
  knowledgebase-server export [--config file] [--data dir] [--out file]
  knowledgebase-server import [--config file] [--data dir] [--dry-run] <file|->
  knowledgebase-server healthcheck --url url
  knowledgebase-server help | version | --describe

The server stores only token hashes. A token is shown once, by init or
token create. serve holds the data directory's lock, so offline writers,
including token create and revoke, refuse to run beside it. Manage tokens
through the admin UI or API while serving. token list, backup, verify and
export only read the database and are safe while it runs. A schema
migration takes a pre-migration backup first. See .design/13-operations.md.
`, prog, version.Get())
}

func commonFlags(name string, stderr io.Writer) (*flag.FlagSet, *string, *string) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "configuration file")
	dataDir := fs.String("data", "", "data directory")
	return fs, configPath, dataDir
}

func loadConfig(configPath, dataDir string) (server.Config, error) {
	cfg, err := server.LoadConfig(configPath)
	if err != nil {
		return cfg, err
	}
	if dataDir != "" {
		cfg.DataDir = dataDir
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// openTokenWriter locks the data directory and opens an existing, current
// database without migrating it. The read-only preflight also refuses an
// uninitialised database before OpenWith can create or migrate it. The caller
// closes the store before releasing the lock.
func openTokenWriter(cfg server.Config) (*store.Store, *datalock.Lock, error) {
	lock, err := datalock.Acquire(cfg.DataDir)
	if err != nil {
		if errors.Is(err, datalock.ErrLocked) {
			return nil, nil, fmt.Errorf("%w; stop knowledgebase-server or use the admin UI or /api/v1/tokens while it is running", err)
		}
		return nil, nil, err
	}
	readOnly, err := store.OpenReadOnly(cfg.DBPath())
	if err == nil {
		err = readOnly.Close()
	}
	if err != nil {
		lock.Release()
		return nil, nil, err
	}
	st, err := store.OpenWith(cfg.DBPath(), store.OpenOptions{NoMigrate: true})
	if err != nil {
		lock.Release()
		return nil, nil, err
	}
	return st, lock, nil
}

// openOwned takes the data directory lock, then opens the database and
// migrates it after a verified pre-migration backup. The lock is also the
// migration lock. The caller closes the store, then releases the lock.
func openOwned(cfg server.Config, stderr io.Writer) (*store.Store, *datalock.Lock, error) {
	return openOwnedAfterLock(cfg, stderr, nil)
}

// openOwnedAfterLock runs preflight under the lock, before opening the DB.
func openOwnedAfterLock(cfg server.Config, stderr io.Writer, preflight func() error) (*store.Store, *datalock.Lock, error) {
	lock, err := datalock.Acquire(cfg.DataDir)
	if err != nil {
		return nil, nil, err
	}
	if preflight != nil {
		if err := preflight(); err != nil {
			lock.Release()
			return nil, nil, err
		}
	}
	st, err := store.OpenWith(cfg.DBPath(), store.OpenOptions{BeforeMigrate: preMigrationBackup(cfg, stderr)})
	if err != nil {
		lock.Release()
		return nil, nil, err
	}
	return st, lock, nil
}

// preMigrationBackup writes the backup a migration needs into the backup
// directory: the database setting when the old database has one, else the
// configuration's. A failed backup refuses the migration.
func preMigrationBackup(cfg server.Config, stderr io.Writer) func(context.Context, store.Migration) error {
	return func(ctx context.Context, m store.Migration) error {
		dir := cfg.Backup.Dir
		if value, ok, err := m.Setting(ctx, settings.BackupDir); err == nil && ok && settings.ValidateStatic(settings.BackupDir, value) == nil {
			dir = value
		}
		info, err := backup.PreMigration(ctx, m, dir, time.Now())
		if err != nil {
			return fmt.Errorf("pre-migration backup to %s failed, so the database was not migrated: %w", dir, err)
		}
		fmt.Fprintf(stderr, "%s: backed up schema %d to %s before migrating to schema %d\n", prog, m.From, info.Path, m.To)
		return nil
	}
}

func runInit(args []string, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("init", stderr)
	adminName := fs.String("admin-name", "admin", "admin token name")
	demo := fs.Bool("demo", false, "also add the hand-written demo entries")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := loadConfig(*configPath, *dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	st, lock, err := openOwned(cfg, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	defer lock.Release()
	defer st.Close()
	ctx := context.Background()
	if err := seedstore.Ensure(ctx, st, store.Actor{ID: "init", Name: "seed"}); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	if *demo {
		if added, changeID, err := seedDemo(ctx, st); err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", prog, err)
			return 3
		} else if added > 0 {
			fmt.Fprintf(stderr, "%s: added %d demo entries (change %s)\n", prog, added, changeID)
		}
	}
	exists, err := st.AdminExists(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	if exists {
		fmt.Fprintf(stderr, "%s: an admin token already exists; use %s token create\n", prog, prog)
		return 1
	}
	token, _, err := st.CreateToken(ctx, *adminName, "admin", nil, store.Actor{ID: "init", Name: *adminName})
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	fmt.Fprintln(stdout, token)
	fmt.Fprintf(stderr, "%s: admin token shown once; store it in a 0600 file\n", prog)
	return 0
}

func runServe(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runServeContext(ctx, args, stdout, stderr)
}

func runServeContext(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("serve", stderr)
	listen := fs.String("listen", "", "listen address")
	baseURL := fs.String("base-url", "", "public base URL")
	logLevel := fs.String("log-level", "", "debug, info, warn or error")
	logFormat := fs.String("log-format", "", "text or json")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := loadConfig(*configPath, *dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	for _, flagValue := range []struct {
		value  string
		key    string
		target *string
	}{
		{*listen, "listen", &cfg.Listen},
		{*baseURL, "base_url", &cfg.BaseURL},
		{*logLevel, "log.level", &cfg.Log.Level},
		{*logFormat, "log.format", &cfg.Log.Format},
	} {
		if flagValue.value != "" {
			*flagValue.target = flagValue.value
			cfg.SetSource(flagValue.key, settings.SourceFlag)
		}
	}
	if *dataDir != "" {
		cfg.SetSource("data_dir", settings.SourceFlag)
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	// Do not create a data directory, lock or database when a fresh server
	// cannot provision its recovery admin. Keep the checked value so a token
	// file changing between this check and provisioning cannot defeat it.
	var bootstrap *string
	preflight := func() error {
		if _, err := os.Stat(cfg.DBPath()); errors.Is(err, os.ErrNotExist) {
			if bootstrap == nil {
				plain, err := bootstrapToken()
				if err != nil {
					return err
				}
				bootstrap = &plain
			}
		} else if err != nil {
			return err
		}
		return nil
	}
	if err := preflight(); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	// Check again after taking the lock in case an offline operation removed
	// the database between the first check and our acquisition of the lock.
	st, lock, err := openOwnedAfterLock(cfg, stderr, preflight)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	defer lock.Release()
	defer st.Close()
	// A damaged database is refused before it serves or is written again.
	if problems, err := st.IntegrityCheck(ctx); err != nil || len(problems) > 0 {
		reason := strings.Join(problems, "; ")
		if err != nil {
			reason = err.Error()
		}
		fmt.Fprintf(stderr, "%s: database integrity check failed: %s; restore the last good backup with %s restore --from <backup> --data %s\n", prog, reason, prog, cfg.DataDir)
		return 3
	}
	logger := cfg.NewLogger(stderr)
	if err := ensureAdmin(st, logger, bootstrap); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	if err := seedstore.Ensure(context.Background(), st, store.Actor{ID: "serve", Name: "seed"}); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	runner := check.NewRunner(st, render.New())
	runner.Disabled = cfg.Checks.Disabled
	service := change.NewService(st, runner)
	srv, err := server.New(cfg, st, logger)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	srv.WithChanges(service)
	workerCtx, stopWorkers := context.WithCancel(ctx)
	service.Start(workerCtx)
	backups := srv.Backups()
	backups.Start(workerCtx)
	logger.Info("listening", "address", cfg.Listen, "database", cfg.DBPath(), "version", version.Get())
	if cfg.Checks.Disabled {
		logger.Warn("policy checks are disabled in this deployment", "setting", "checks.disabled", "source", cfg.Source("checks.disabled"))
	}
	if snap, err := srv.Settings().Snapshot(ctx); err == nil {
		logger.Info("backups", "enabled", snap.Bool(settings.BackupEnabled), "dir", snap.String(settings.BackupDir),
			"every", snap.String(settings.BackupEvery), "keep", snap.Int(settings.BackupKeep), "after", backups.After() != "")
	}
	serveErr := srv.Serve(ctx)
	stopWorkers()
	service.Wait()
	backups.Wait()
	if serveErr != nil {
		logger.Error("server stopped", "error", serveErr)
		return 3
	}
	return 0
}

// bootstrapToken reads and validates an operator-supplied recovery token. It
// never puts the credential in an error or log.
func bootstrapToken() (string, error) {
	plain := strings.TrimSpace(os.Getenv("KNOWLEDGEBASE_ADMIN_TOKEN"))
	if file := strings.TrimSpace(os.Getenv("KNOWLEDGEBASE_ADMIN_TOKEN_FILE")); plain == "" && file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("read KNOWLEDGEBASE_ADMIN_TOKEN_FILE: %w", err)
		}
		plain = strings.TrimSpace(string(data))
	}
	if plain == "" {
		return "", fmt.Errorf("no admin token: run %s init or set KNOWLEDGEBASE_ADMIN_TOKEN", prog)
	}
	if err := store.ValidateTokenValue(plain); err != nil {
		return "", fmt.Errorf("create first admin token: %w", err)
	}
	return plain, nil
}

// ensureAdmin keeps an existing recovery admin independent of bootstrap
// configuration. preflight is the already-validated value for a new DB.
func ensureAdmin(st *store.Store, logger *slog.Logger, preflight *string) error {
	ctx := context.Background()
	exists, err := st.AdminExists(ctx)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	var plain string
	if preflight != nil {
		plain = *preflight
	} else if plain, err = bootstrapToken(); err != nil {
		return err
	}
	_, _, err = st.CreateTokenWithValue(ctx, "bootstrap", "admin", nil, plain, store.Actor{ID: "bootstrap", Name: "bootstrap"})
	if err != nil {
		return fmt.Errorf("create first admin token: %w", err)
	}
	logger.Info("created bootstrap admin token")
	return nil
}

func runToken(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintf(stderr, "%s: token action is required (create, list, revoke)\n", prog)
		return 2
	}
	switch args[0] {
	case "create":
		return runTokenCreate(args[1:], stdout, stderr)
	case "list":
		return runTokenList(args[1:], stdout, stderr)
	case "revoke":
		return runTokenRevoke(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "%s: unknown token action %q\n", prog, args[0])
		return 2
	}
}

func runTokenCreate(args []string, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("token create", stderr)
	name := fs.String("name", "", "token name")
	role := fs.String("role", "client", "admin, client or custom")
	var scopes stringList
	fs.Var(&scopes, "scope", "scope (repeatable, for custom roles)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *name == "" {
		fmt.Fprintf(stderr, "%s: --name is required\n", prog)
		return 2
	}
	cfg, err := loadConfig(*configPath, *dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	st, lock, err := openTokenWriter(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	defer lock.Release()
	defer st.Close()
	plain, _, err := st.CreateToken(context.Background(), *name, *role, []string(scopes), store.Actor{ID: "cli", Name: "knowledgebase-server"})
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 1
	}
	fmt.Fprintln(stdout, plain)
	return 0
}

func runTokenList(args []string, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("token list", stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := loadConfig(*configPath, *dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	st, err := store.OpenReadOnly(cfg.DBPath())
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	defer st.Close()
	tokens, err := st.Tokens(context.Background())
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	for _, token := range tokens {
		state := "active"
		if token.Disabled || token.RevokedAt != "" {
			state = "revoked"
		}
		fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\t%s\n", token.ID, token.Name, token.Role, token.Prefix, state)
	}
	return 0
}

func runTokenRevoke(args []string, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("token revoke", stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintf(stderr, "%s: token revoke needs one token ID\n", prog)
		return 2
	}
	cfg, err := loadConfig(*configPath, *dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	st, lock, err := openTokenWriter(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	defer lock.Release()
	defer st.Close()
	if err := st.RevokeToken(context.Background(), fs.Arg(0), store.Actor{ID: "cli", Name: "knowledgebase-server"}); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 1
	}
	return 0
}

func runHealthcheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rawURL := fs.String("url", "", "readiness URL")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *rawURL == "" {
		fmt.Fprintf(stderr, "%s: --url is required\n", prog)
		return 2
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		},
	}
	resp, err := client.Get(*rawURL)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 1
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(stderr, "%s: readiness returned %s\n", prog, resp.Status)
		return 1
	}
	return 0
}

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}
