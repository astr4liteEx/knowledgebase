package main

import (
	"bytes"
	"context"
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

	"github.com/astr4liteEx/kb/internal/store"
	"github.com/astr4liteEx/kb/internal/version"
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
	if code != 0 || stdout != "kb-server "+version.Get()+"\n" {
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

func TestInitTokenAuthenticates(t *testing.T) {
	dir := t.TempDir()
	cfg := emptyConfig(t)
	code, stdout, stderr := call("init", "--config", cfg, "--data", dir)
	if code != 0 {
		t.Fatalf("init = %d: %s", code, stderr)
	}
	token := strings.TrimSpace(stdout)
	st, err := store.Open(filepath.Join(dir, "kb.sqlite"))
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
	dir := t.TempDir()
	cfg := emptyConfig(t)
	t.Setenv("KB_ADMIN_TOKEN", "")
	t.Setenv("KB_ADMIN_TOKEN_FILE", "")
	code, _, stderr := call("serve", "--config", cfg, "--data", dir, "--listen", "127.0.0.1:0")
	if code != 3 || !strings.Contains(stderr, "no admin token") {
		t.Fatalf("serve without admin = %d: %s", code, stderr)
	}
}

func TestEnsureAdminFromEnv(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "kb.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	plain := "kb_abcdefgh_secret"
	t.Setenv("KB_ADMIN_TOKEN", plain)
	t.Setenv("KB_ADMIN_TOKEN_FILE", "")
	if err := ensureAdmin(st, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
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
	st, err := store.Open(filepath.Join(t.TempDir(), "kb.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	plain := "kb_ijklmnop_secret"
	path := filepath.Join(t.TempDir(), "admin-token")
	if err := os.WriteFile(path, []byte(plain+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KB_ADMIN_TOKEN", "")
	t.Setenv("KB_ADMIN_TOKEN_FILE", path)
	if err := ensureAdmin(st, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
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
	t.Setenv("KB_ADMIN_TOKEN", plain)
	t.Setenv("KB_ADMIN_TOKEN_FILE", "")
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
