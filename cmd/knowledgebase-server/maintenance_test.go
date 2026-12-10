package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/backup"
	"github.com/astr4liteEx/knowledgebase/internal/datalock"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/server"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// configWithBackups writes a configuration whose backups go to a temporary
// directory.
func configWithBackups(t *testing.T) (string, string) {
	t.Helper()
	backups := filepath.Join(t.TempDir(), "backups")
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("backup:\n  dir: "+backups+"\n  keep: 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, backups
}

// initWithEntries runs init and adds invented entries through one change.
func initWithEntries(t *testing.T, cfg, dir string, n int) {
	t.Helper()
	if code, _, stderr := call("init", "--config", cfg, "--data", dir); code != 0 {
		t.Fatalf("init = %d: %s", code, stderr)
	}
	st, err := store.Open(filepath.Join(dir, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var ops []domain.Op
	for i := 0; i < n; i++ {
		entry := &domain.Entry{
			Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
			ID: fmt.Sprintf("kb_01jd%022d", i), Type: "note",
			Slug: fmt.Sprintf("drill-note-%02d", i), Title: fmt.Sprintf("Drill note %d", i),
			Content: map[string]any{"body": "Invented text about host.example.test."},
			Tags:    []string{"drill"},
		}
		if i > 0 {
			entry.Links = []domain.Link{{Relation: "related", Target: fmt.Sprintf("kb_01jd%022d", i-1)}}
		}
		ops = append(ops, domain.Op{Op: domain.OpAdd, EntryID: entry.ID, After: entry})
	}
	change := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: "chg_01jd0000000000000000000001", Author: domain.Author{ID: "tok_test", Name: "test"},
		Message: "Add drill notes", Status: domain.ChangePending, Ops: ops,
	}
	if _, err := st.Apply(context.Background(), change, store.ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
}

func readOnly(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := store.OpenReadOnly(filepath.Join(dir, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

// startServe runs serve until the returned stop function is called. It
// fails the test if the server does not become ready.
func startServe(t *testing.T, cfg, dir string) func() {
	t.Helper()
	addr := freeAddr(t)
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	codeCh := make(chan int, 1)
	go func() {
		codeCh <- runServeContext(ctx, []string{"--config", cfg, "--data", dir, "--listen", addr}, &stdout, &stderr)
	}()
	client := &http.Client{Timeout: 200 * time.Millisecond}
	for i := 0; i < 150; i++ {
		resp, err := client.Get("http://" + addr + "/readyz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return func() {
					cancel()
					select {
					case code := <-codeCh:
						if code != 0 {
							t.Errorf("serve exit = %d: %s", code, stderr.String())
						}
					case <-time.After(5 * time.Second):
						t.Error("serve did not stop")
					}
				}
			}
		}
		select {
		case code := <-codeCh:
			cancel()
			t.Fatalf("serve exited %d before it was ready: %s", code, stderr.String())
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	t.Fatalf("serve did not become ready: %s", stderr.String())
	return nil
}

func TestRestoreDrill(t *testing.T) {
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN", "")
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN_FILE", "")
	cfg, backups := configWithBackups(t)
	source := filepath.Join(t.TempDir(), "source")
	initWithEntries(t, cfg, source, 25)

	ctx := context.Background()
	sourceStore, err := store.Open(filepath.Join(source, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	account, err := sourceStore.RegisterGitHubAccount(ctx, 12345, "restore-user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sourceStore.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleReviewer, true, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	personal, personalMeta, err := sourceStore.CreatePersonalToken(ctx, account.ID, "restore-personal",
		[]string{store.ScopeRead, store.ScopeReview}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	service, serviceMeta, err := sourceStore.CreateToken(ctx, "restore-service", "client", nil, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	if err := sourceStore.Close(); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := call("backup", "now", "--config", cfg, "--data", source)
	if code != 0 {
		t.Fatalf("backup now = %d: %s", code, stderr)
	}
	path := strings.TrimSpace(stdout)
	if filepath.Dir(path) != backups || !backup.ValidName(filepath.Base(path)) {
		t.Fatalf("backup path = %q", path)
	}
	code, stdout, _ = call("backup", "list", "--config", cfg, "--data", source)
	if code != 0 || !strings.HasPrefix(stdout, filepath.Base(path)+"\tsnapshot\t") {
		t.Fatalf("backup list = %d %q", code, stdout)
	}
	code, stdout, stderr = call("backup", "verify", "--config", cfg, "--data", source)
	if code != 0 || !strings.Contains(stdout, "ok\t"+filepath.Base(path)+"\tchecksum ok") || !strings.Contains(stdout, "25 entries") {
		t.Fatalf("backup verify = %d %q %s", code, stdout, stderr)
	}

	target := filepath.Join(t.TempDir(), "restored")
	code, stdout, stderr = call("restore", "--config", cfg, "--from", path, "--data", target)
	if code != 0 {
		t.Fatalf("restore = %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "entries 25") {
		t.Fatalf("restore summary = %q", stdout)
	}

	a, b := readOnly(t, source), readOnly(t, target)
	restoredAccount, err := b.Account(ctx, account.ID)
	if err != nil || restoredAccount.State != store.AccountActive || restoredAccount.Role != store.RoleReviewer || !restoredAccount.Force {
		t.Fatalf("restored account grants = %#v, %v", restoredAccount, err)
	}
	personalToken, err := b.AuthenticateToken(ctx, personal)
	if err != nil || personalToken.ID != personalMeta.ID || personalToken.PrincipalID() != account.ID ||
		!personalToken.HasScope(store.ScopeReview) {
		t.Fatalf("restored personal token = %#v, %v", personalToken, err)
	}
	serviceToken, err := b.AuthenticateToken(ctx, service)
	if err != nil || serviceToken.ID != serviceMeta.ID || serviceToken.AccountID != "" ||
		!serviceToken.HasScope(store.ScopePropose) {
		t.Fatalf("restored service token = %#v, %v", serviceToken, err)
	}
	ca, _ := a.Counts(ctx)
	cb, _ := b.Counts(ctx)
	if ca.Entries != cb.Entries || ca.Types != cb.Types || ca.Keys != cb.Keys || ca.Changes != cb.Changes || ca.Cursor != cb.Cursor {
		t.Fatalf("counts differ: %+v vs %+v", ca, cb)
	}
	typesA, _ := a.Types(ctx)
	typesB, _ := b.Types(ctx)
	keysA, _ := a.Keys(ctx)
	keysB, _ := b.Keys(ctx)
	if mustJSON(t, typesA) != mustJSON(t, typesB) || mustJSON(t, keysA) != mustJSON(t, keysB) {
		t.Fatal("types or keys differ after the restore")
	}
	for _, i := range []int{0, 12, 24} {
		id := fmt.Sprintf("kb_01jd%022d", i)
		ea, err1 := a.Entry(ctx, id)
		eb, err2 := b.Entry(ctx, id)
		if err1 != nil || err2 != nil || mustJSON(t, ea) != mustJSON(t, eb) {
			t.Fatalf("entry %s differs: %v %v", id, err1, err2)
		}
	}
	audit, _ := b.AuditList(ctx, 1, 0)
	if len(audit) != 1 || audit[0].Action != "restore" {
		t.Fatalf("restore not audited: %+v", audit)
	}

	if code, stdout, _ := call("verify", "--config", cfg, "--data", target); code != 0 || !strings.HasPrefix(stdout, "ok\tintegrity") {
		t.Fatalf("verify = %d %q", code, stdout)
	}
	stop := startServe(t, cfg, target)
	// A running server holds the data directory: restore and import refuse.
	if code, _, stderr := call("restore", "--config", cfg, "--from", path, "--data", target); code != 3 || !strings.Contains(stderr, "in use") {
		t.Fatalf("restore beside a server = %d: %s", code, stderr)
	}
	// Read-only commands still work beside it.
	if code, _, stderr := call("verify", "--config", cfg, "--data", target); code != 0 {
		t.Fatalf("verify beside a server = %d: %s", code, stderr)
	}
	if code, _, stderr := call("backup", "now", "--config", cfg, "--data", target); code != 0 {
		t.Fatalf("backup now beside a server = %d: %s", code, stderr)
	}
	stop()

	// Restoring over an existing database moves it aside.
	code, stdout, stderr = call("restore", "--config", cfg, "--from", path, "--data", target)
	if code != 0 || !strings.Contains(stdout, "moved the previous database") {
		t.Fatalf("second restore = %d %q %s", code, stdout, stderr)
	}
	matches, _ := filepath.Glob(filepath.Join(target, "knowledgebase.sqlite.before-restore-*"))
	if len(matches) == 0 {
		t.Fatal("previous database was not kept")
	}
}

func TestRestoreRefusesABadBackup(t *testing.T) {
	cfg, _ := configWithBackups(t)
	bad := filepath.Join(t.TempDir(), backup.SnapshotName(time.Now()))
	if err := os.WriteFile(bad, []byte(strings.Repeat("not a database ", 500)), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "data")
	code, _, stderr := call("restore", "--config", cfg, "--from", bad, "--data", target)
	if code != 1 || !strings.Contains(stderr, "not a good backup") {
		t.Fatalf("restore of junk = %d: %s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(target, "knowledgebase.sqlite")); err == nil {
		t.Fatal("a refused restore wrote a database")
	}
	if code, _, _ := call("restore", "--config", cfg, "--from", bad); code != 2 {
		t.Fatalf("restore without --data = %d, want 2", code)
	}
}

func TestExportImportCommands(t *testing.T) {
	cfg, _ := configWithBackups(t)
	source := filepath.Join(t.TempDir(), "source")
	initWithEntries(t, cfg, source, 8)
	out := filepath.Join(t.TempDir(), "export.jsonl")
	code, stdout, stderr := call("export", "--config", cfg, "--data", source, "--out", out)
	if code != 0 || stdout != "" || !strings.Contains(stderr, "8 entries") {
		t.Fatalf("export = %d %q %s", code, stdout, stderr)
	}
	info, err := os.Stat(out)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("export file = %v %v", info, err)
	}
	code, stdout, _ = call("export", "--config", cfg, "--data", source)
	if code != 0 || !strings.HasPrefix(stdout, `{"kind":"kb-export"`) {
		t.Fatalf("export to stdout = %d %.80q", code, stdout)
	}

	target := filepath.Join(t.TempDir(), "target")
	code, stdout, stderr = call("import", "--config", cfg, "--data", target, "--dry-run", out)
	if code != 0 || stdout != "" || !strings.Contains(stderr, "dry run: would import 8 entries") {
		t.Fatalf("import dry run = %d %q %s", code, stdout, stderr)
	}
	if counts := countsOf(t, target); counts.Entries != 0 {
		t.Fatalf("dry run wrote %d entries", counts.Entries)
	}
	code, _, stderr = call("import", "--config", cfg, "--data", target, out)
	if code != 0 || !strings.Contains(stderr, "imported 8 entries") {
		t.Fatalf("import = %d: %s", code, stderr)
	}
	src, dst := countsOf(t, source), countsOf(t, target)
	if src.Entries != dst.Entries || src.Types != dst.Types || src.Keys != dst.Keys {
		t.Fatalf("counts after import: %+v vs %+v", src, dst)
	}
	data, _ := os.ReadFile(out)
	code, stdout, stderr = runIn(bytes.NewReader(data), "import", "--config", cfg, "--data", target, "-")
	if code != 1 || !strings.Contains(stderr, "nothing was written") {
		t.Fatalf("second import = %d: %s", code, stderr)
	}
	var first domain.Problem
	if err := json.Unmarshal([]byte(strings.SplitN(stdout, "\n", 2)[0]), &first); err != nil || first.Kind != domain.KindProblem || first.Command != "knowledgebase-server" || first.Path != "-" || first.Line == 0 {
		t.Fatalf("problem record = %+v %v", first, err)
	}

	lock, err := datalock.Acquire(target)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if code, _, stderr := call("import", "--config", cfg, "--data", target, out); code != 3 || !strings.Contains(stderr, "POST /api/v1/import") {
		t.Fatalf("import beside a server = %d: %s", code, stderr)
	}
	if code, _, _ := call("import", "--config", cfg, "--data", target); code != 2 {
		t.Fatalf("import without a file = %d, want 2", code)
	}
}

func TestServeRefusesACorruptDatabase(t *testing.T) {
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN", "")
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN_FILE", "")
	cfg, _ := configWithBackups(t)
	dir := filepath.Join(t.TempDir(), "data")
	initWithEntries(t, cfg, dir, 40)
	path := filepath.Join(dir, "knowledgebase.sqlite")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(data) * 6 / 10; i < len(data)*8/10; i++ {
		data[i] ^= 0x5A
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := runServeContext(context.Background(), []string{"--config", cfg, "--data", dir, "--listen", freeAddr(t)}, &stdout, &stderr)
	if code != 3 || !(strings.Contains(stderr.String(), "integrity check failed") || strings.Contains(stderr.String(), "malformed")) {
		t.Fatalf("serve on a corrupt database = %d: %s", code, stderr.String())
	}
	if code, _, _ := call("verify", "--config", cfg, "--data", dir); code == 0 {
		t.Fatal("verify passed a corrupt database")
	}
}

func TestPreMigrationBackupUsesTheDatabaseSetting(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dbDir := filepath.Join(t.TempDir(), "from-db")
	if err := st.SetSetting(ctx, "backup.dir", dbDir, store.Actor{ID: "t", Name: "t"}); err != nil {
		t.Fatal(err)
	}
	cfg := server.DefaultConfig()
	cfg.Backup.Dir = filepath.Join(t.TempDir(), "from-config")
	var stderr bytes.Buffer
	m := store.Migration{
		From: 1, To: 2, Snapshot: st.VacuumInto,
		Setting: func(ctx context.Context, key string) (string, bool, error) { return st.Setting(ctx, key) },
	}
	if err := preMigrationBackup(cfg, &stderr)(ctx, m); err != nil {
		t.Fatal(err)
	}
	list, _ := backup.List(dbDir)
	if len(list) != 1 || list[0].Kind != backup.KindPreMigration || !strings.Contains(stderr.String(), "before migrating to schema 2") {
		t.Fatalf("pre-migration backups = %+v; stderr %s", list, stderr.String())
	}
	// An unwritable directory refuses the migration.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Backup.Dir = filepath.Join(blocker, "sub")
	m.Setting = func(context.Context, string) (string, bool, error) { return "", false, nil }
	if err := preMigrationBackup(cfg, &stderr)(ctx, m); err == nil || !strings.Contains(err.Error(), "was not migrated") {
		t.Fatalf("unwritable pre-migration backup = %v", err)
	}
}

func runIn(stdin *bytes.Reader, args ...string) (int, string, string) {
	var out, errOut strings.Builder
	code := runWithInput(args, stdin, &out, &errOut)
	return code, out.String(), errOut.String()
}

func countsOf(t *testing.T, dir string) store.Counts {
	t.Helper()
	st, err := store.OpenReadOnly(filepath.Join(dir, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	counts, err := st.Counts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return counts
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSeedDemo(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	code, _, stderr := call("init", "--data", dir, "--admin-name", "admin", "--demo")
	if code != 0 {
		t.Fatalf("init --demo = %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "added 11 demo entries") {
		t.Fatalf("init --demo stderr = %q", stderr)
	}
	st, err := store.Open(filepath.Join(dir, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	entry, err := st.Entry(ctx, "reflected-xss")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Type != "report-finding" || entry.Keys["nessus.plugin_id"][0] != "11219" {
		t.Fatalf("demo entry = %+v", entry)
	}
	if _, err := st.Entry(ctx, "deploy-notes"); err != nil {
		t.Fatalf("demo note: %v", err)
	}

	// Running it again leaves the entries alone.
	code, stdout, stderr := call("seed", "--data", dir, "--demo")
	if code != 0 || !strings.Contains(stdout, "already present") {
		t.Fatalf("seed again = %d: %q / %q", code, stdout, stderr)
	}
	// A fresh data directory seeds the built-ins and the demo entries without
	// an admin token.
	dir2 := t.TempDir()
	code, stdout, stderr = call("seed", "--data", dir2, "--demo")
	if code != 0 || !strings.Contains(stdout, "added 11 demo entries") {
		t.Fatalf("seed --demo = %d: %q / %q", code, stdout, stderr)
	}
	st2, err := store.Open(filepath.Join(dir2, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if _, err := st2.Type(ctx, "note"); err != nil {
		t.Fatalf("built-in type: %v", err)
	}
	if entry, err := st2.Entry(ctx, "git-branch-show"); err != nil || entry.Type != "command" {
		t.Fatalf("demo command = %+v, %v", entry, err)
	}
}
