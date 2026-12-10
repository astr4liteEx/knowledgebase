package main

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/datalock"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/internal/version"
)

func emptyConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func call(args ...string) (code int, stdout, stderr string) {
	var out, errOut strings.Builder
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestBareUsage(t *testing.T) {
	code, stdout, stderr := call()
	if code != 2 || stdout != "" || !strings.Contains(stderr, "usage:") {
		t.Fatalf("bare: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestVersion(t *testing.T) {
	code, stdout, _ := call("version")
	if code != 0 || stdout != "knowledgebase-server "+version.Get()+"\n" {
		t.Fatalf("version: exit %d, stdout %q", code, stdout)
	}
}

func TestUnknown(t *testing.T) {
	code, _, stderr := call("nonsense")
	if code != 2 || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("unknown: exit %d, stderr %q", code, stderr)
	}
}

func TestInitAndTokenCommands(t *testing.T) {
	dir := t.TempDir()
	cfg := emptyConfig(t)
	code, stdout, stderr := call("init", "--config", cfg, "--data", dir)
	if code != 0 {
		t.Fatalf("init = %d: %s", code, stderr)
	}
	admin := strings.TrimSpace(stdout)
	if !strings.HasPrefix(admin, "kb_") {
		t.Fatalf("init token = %q", admin)
	}
	if strings.Contains(stderr, admin) {
		t.Fatal("init echoed token to stderr")
	}
	if code, _, _ := call("init", "--config", cfg, "--data", dir); code != 1 {
		t.Fatalf("second init = %d, want 1", code)
	}

	code, stdout, stderr = call("token", "create", "--config", cfg, "--data", dir, "--name", "client", "--role", "client")
	if code != 0 {
		t.Fatalf("token create = %d: %s", code, stderr)
	}
	client := strings.TrimSpace(stdout)
	if !strings.HasPrefix(client, "kb_") || client == admin {
		t.Fatalf("client token = %q", client)
	}
	code, stdout, stderr = call("token", "list", "--config", cfg, "--data", dir)
	if code != 0 {
		t.Fatalf("token list = %d: %s", code, stderr)
	}
	if strings.Contains(stdout, admin) || strings.Contains(stdout, client) {
		t.Fatal("token list printed plaintext tokens")
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != 2 {
		t.Fatalf("token list = %q", stdout)
	}
	var clientID string
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			t.Fatalf("token line = %q", line)
		}
		if fields[1] == "client" {
			clientID = fields[0]
		}
	}
	if clientID == "" {
		t.Fatalf("client token not listed: %s", stdout)
	}
	if code, _, stderr := call("token", "revoke", "--config", cfg, "--data", dir, clientID); code != 0 {
		t.Fatalf("revoke = %d: %s", code, stderr)
	}
	_, stdout, _ = call("token", "list", "--config", cfg, "--data", dir)
	if !strings.Contains(stdout, "revoked") {
		t.Fatalf("revoked token not shown: %s", stdout)
	}
}

func TestTokenCommandsRespectTheSingleWriter(t *testing.T) {
	dir, cfg := t.TempDir(), emptyConfig(t)
	if code, _, stderr := call("init", "--config", cfg, "--data", dir); code != 0 {
		t.Fatalf("init = %d: %s", code, stderr)
	}
	if code, _, stderr := call("token", "create", "--config", cfg, "--data", dir, "--name", "client"); code != 0 {
		t.Fatalf("create client = %d: %s", code, stderr)
	}
	_, list, _ := call("token", "list", "--config", cfg, "--data", dir)
	var clientID string
	for _, line := range strings.Split(list, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && fields[1] == "client" {
			clientID = fields[0]
		}
	}
	if clientID == "" {
		t.Fatal("client token not listed")
	}

	// Observe commits made by other connections. A read-only list must not
	// even update the store's FTS metadata when another process owns it.
	db, err := sql.Open("sqlite", filepath.Join(dir, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var before, after int
	if err := conn.QueryRowContext(context.Background(), "PRAGMA data_version").Scan(&before); err != nil {
		t.Fatal(err)
	}
	lock, err := datalock.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	for _, args := range [][]string{
		{"token", "create", "--config", cfg, "--data", dir, "--name", "blocked"},
		{"token", "revoke", "--config", cfg, "--data", dir, clientID},
	} {
		code, stdout, stderr := call(args...)
		if code != 3 || stdout != "" || !strings.Contains(stderr, "data directory") || !strings.Contains(stderr, "/api/v1/tokens") {
			t.Fatalf("%s while locked: exit %d, stdout empty %t, stderr %q", args[1], code, stdout == "", stderr)
		}
	}
	code, got, stderr := call("token", "list", "--config", cfg, "--data", dir)
	if code != 0 || got != list {
		t.Fatalf("list while locked: exit %d, changed %t: %s", code, got != list, stderr)
	}
	if err := conn.QueryRowContext(context.Background(), "PRAGMA data_version").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("token commands committed while another writer held the lock: data_version %d -> %d", before, after)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := call("token", "revoke", "--config", cfg, "--data", dir, clientID); code != 0 {
		t.Fatalf("revoke after unlock = %d: %s", code, stderr)
	}
	if code, _, stderr := call("token", "create", "--config", cfg, "--data", dir, "--name", "replacement"); code != 0 {
		t.Fatalf("create after unlock = %d: %s", code, stderr)
	}
}

func TestTokenCommandsRequireAnExistingCurrentDatabase(t *testing.T) {
	dir, cfg := t.TempDir(), emptyConfig(t)
	commands := [][]string{
		{"token", "create", "--config", cfg, "--data", dir, "--name", "client"},
		{"token", "list", "--config", cfg, "--data", dir},
		{"token", "revoke", "--config", cfg, "--data", dir, "tok_missing"},
	}
	for _, args := range commands {
		if code, stdout, _ := call(args...); code != 3 || stdout != "" {
			t.Fatalf("%s without database: exit %d, stdout empty %t", args[1], code, stdout == "")
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "knowledgebase.sqlite")); !os.IsNotExist(err) {
		t.Fatalf("token commands created a database: %v", err)
	}
	if code, _, stderr := call("init", "--config", cfg, "--data", dir); code != 0 {
		t.Fatalf("init = %d: %s", code, stderr)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, version := range []string{"0", "1"} {
		if _, err := db.Exec("PRAGMA user_version = " + version); err != nil {
			t.Fatal(err)
		}
		for _, args := range commands {
			code, stdout, stderr := call(args...)
			if code != 3 || stdout != "" || !strings.Contains(stderr, "schema is behind") {
				t.Fatalf("%s with schema %s: exit %d, stdout empty %t, stderr %q", args[1], version, code, stdout == "", stderr)
			}
		}
		var actual string
		if err := db.QueryRow("PRAGMA user_version").Scan(&actual); err != nil || actual != version {
			t.Fatalf("token commands migrated schema %s to %s: %v", version, actual, err)
		}
	}
	lock, err := datalock.Acquire(dir)
	if err != nil {
		t.Fatalf("refused token command left the data directory locked: %v", err)
	}
	lock.Release()
}

func TestInitTokenAuthenticates(t *testing.T) {
	dir := t.TempDir()
	cfg := emptyConfig(t)
	code, stdout, stderr := call("init", "--config", cfg, "--data", dir)
	if code != 0 {
		t.Fatalf("init = %d: %s", code, stderr)
	}
	token := strings.TrimSpace(stdout)
	st, err := store.Open(filepath.Join(dir, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	got, err := st.AuthenticateToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	if got.Role != "admin" {
		t.Fatalf("role = %q", got.Role)
	}
}

func TestHealthcheck(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ok.Close()
	if code, _, stderr := call("healthcheck", "--url", ok.URL+"/readyz"); code != 0 {
		t.Fatalf("healthcheck ok = %d: %s", code, stderr)
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer bad.Close()
	if code, _, _ := call("healthcheck", "--url", bad.URL+"/readyz"); code != 1 {
		t.Fatalf("healthcheck bad = %d, want 1", code)
	}
	if code, _, _ := call("healthcheck"); code != 2 {
		t.Fatalf("healthcheck no url = %d, want 2", code)
	}
}

func TestServeRequiresAdmin(t *testing.T) {
	cfg := emptyConfig(t)
	emptyFile := filepath.Join(t.TempDir(), "empty-token")
	if err := os.WriteFile(emptyFile, []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, value, file, want string
	}{
		{"missing", "", "", "no admin token"},
		{"whitespace", " \n", "", "no admin token"},
		{"malformed", "not-a-token", "", "token must look like"},
		{"empty token file", "", emptyFile, "no admin token"},
		{"unreadable token file", "", filepath.Join(t.TempDir(), "missing"), "read KNOWLEDGEBASE_ADMIN_TOKEN_FILE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN", tc.value)
			t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN_FILE", tc.file)
			code, _, stderr := call("serve", "--config", cfg, "--data", dir, "--listen", "127.0.0.1:0")
			if code != 3 || !strings.Contains(stderr, tc.want) {
				t.Fatalf("serve without admin = %d: %s", code, stderr)
			}
			if value := strings.TrimSpace(tc.value); value != "" && strings.Contains(stderr, value) {
				t.Fatal("bootstrap error exposed the token value")
			}
			files, err := os.ReadDir(dir)
			if err != nil || len(files) != 0 {
				t.Fatalf("refused serve changed the data directory: %v, %v", files, err)
			}
		})
	}
}

func TestServeWithoutAdminDoesNotCreateDataDirectory(t *testing.T) {
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN", "")
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN_FILE", "")
	dir := filepath.Join(t.TempDir(), "not-created")
	if code, _, stderr := call("serve", "--config", emptyConfig(t), "--data", dir); code != 3 || !strings.Contains(stderr, "no admin token") {
		t.Fatalf("serve without admin = %d: %s", code, stderr)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("serve created the data directory: %v", err)
	}
}

func TestServeExistingAdminDoesNotRequireBootstrapFile(t *testing.T) {
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN", "")
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN_FILE", filepath.Join(t.TempDir(), "missing"))
	cfg, dir := emptyConfig(t), t.TempDir()
	if code, _, stderr := call("init", "--config", cfg, "--data", dir); code != 0 {
		t.Fatalf("init = %d: %s", code, stderr)
	}
	stop := startServe(t, cfg, dir)
	stop()
}

func TestOpenOwnedReleasesLockAfterPreflightFailure(t *testing.T) {
	cfg, err := loadConfig(emptyConfig(t), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st, lock, err := openOwnedAfterLock(cfg, io.Discard, func() error { return io.ErrUnexpectedEOF })
	if err != io.ErrUnexpectedEOF || st != nil || lock != nil {
		t.Fatalf("preflight failure = store %v, lock %v, error %v", st != nil, lock != nil, err)
	}
	if _, err := os.Stat(cfg.DBPath()); !os.IsNotExist(err) {
		t.Fatalf("preflight failure created a database: %v", err)
	}
	lock, err = datalock.Acquire(cfg.DataDir)
	if err != nil {
		t.Fatalf("preflight failure left the directory locked: %v", err)
	}
	lock.Release()
}

func TestEnsureAdminFromEnv(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	plain := "kb_abcdefgh_secret"
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN", plain)
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN_FILE", "")
	if err := ensureAdmin(st, slog.New(slog.NewTextHandler(io.Discard, nil)), nil); err != nil {
		t.Fatal(err)
	}
	if exists, err := st.AdminExists(context.Background()); err != nil || !exists {
		t.Fatalf("admin exists = %v, %v", exists, err)
	}
	got, err := st.AuthenticateToken(context.Background(), plain)
	if err != nil || got.Role != "admin" {
		t.Fatalf("token = %#v, %v", got, err)
	}
}

func TestEnsureAdminFromFile(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	plain := "kb_ijklmnop_secret"
	path := filepath.Join(t.TempDir(), "admin-token")
	if err := os.WriteFile(path, []byte(plain+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN", "")
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN_FILE", path)
	if err := ensureAdmin(st, slog.New(slog.NewTextHandler(io.Discard, nil)), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AuthenticateToken(context.Background(), plain); err != nil {
		t.Fatal(err)
	}
}

func TestServeBootstrapsFromFile(t *testing.T) {
	plain := "kb_ijklmnop_secret"
	path := filepath.Join(t.TempDir(), "bootstrap-token")
	if err := os.WriteFile(path, []byte(plain+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN", "")
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN_FILE", path)
	cfg, dir := emptyConfig(t), filepath.Join(t.TempDir(), "data")
	stop := startServe(t, cfg, dir)
	stop()
	st, err := store.Open(filepath.Join(dir, "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if token, err := st.AuthenticateToken(context.Background(), plain); err != nil || token.Role != "admin" {
		t.Fatalf("bootstrap token failed authentication: %v", err)
	}
}

func TestEnsureAdminUsesPreflightToken(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	plain := "kb_abcd1234_secret"
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN", "")
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN_FILE", filepath.Join(t.TempDir(), "removed-token-file"))
	if err := ensureAdmin(st, slog.New(slog.NewTextHandler(io.Discard, nil)), &plain); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AuthenticateToken(context.Background(), plain); err != nil {
		t.Fatal(err)
	}
}

func TestServeStartsAndReady(t *testing.T) {
	dir := t.TempDir()
	cfg := emptyConfig(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	plain := "kb_abcdefgh_secret"
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN", plain)
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN_FILE", "")
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	codeCh := make(chan int, 1)
	go func() {
		codeCh <- runServeContext(ctx, []string{"--config", cfg, "--data", dir, "--listen", addr}, &stdout, &stderr)
	}()
	client := &http.Client{Timeout: 200 * time.Millisecond}
	ready := false
	for i := 0; i < 100; i++ {
		resp, err := client.Get("http://" + addr + "/readyz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ready {
		cancel()
		t.Fatalf("serve did not become ready; stderr: %s", stderr.String())
	}
	if code, _, errText := call("token", "list", "--config", cfg, "--data", dir); code != 0 {
		cancel()
		t.Fatalf("token list while serving = %d: %s", code, errText)
	}
	if code, out, errText := call("token", "create", "--config", cfg, "--data", dir, "--name", "other"); code != 3 || out != "" || !strings.Contains(errText, "/api/v1/tokens") {
		cancel()
		t.Fatalf("token create while serving = %d, stdout empty %t: %s", code, out == "", errText)
	}
	cancel()
	select {
	case code := <-codeCh:
		if code != 0 {
			t.Fatalf("serve exit = %d; stderr: %s", code, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not stop")
	}
	if strings.Contains(stderr.String(), plain) {
		t.Fatal("serve logged the admin token")
	}
}
