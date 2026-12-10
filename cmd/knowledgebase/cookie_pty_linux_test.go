//go:build linux

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoginCookiePromptDoesNotEcho(t *testing.T) {
	token := "kb_" + strings.Repeat("t", 8) + "_" + strings.Repeat("s", 43)
	cookie := "proxy_session=" + strings.Repeat("p", 32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != cookie || r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/info":
			_, _ = io.WriteString(w, `{"kind":"kb-server-info","schema_version":1,"name":"knowledgebase","version":"0.1.0","api":1}`)
		case "/api/v1/me":
			_, _ = io.WriteString(w, `{"name":"client","role":"client","scopes":["read"]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	master, slave := openPTY(t, 100)
	cmd := knowledgebase(t, "server", "login", "--url", srv.URL, "--token-file", tokenFile, "--cookie")
	cmd.Stdin, cmd.Stderr = slave, slave
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	slave.Close()
	prompt := make(chan string, 1)
	done := make(chan struct{})
	var rest bytes.Buffer
	go func() {
		reader := bufio.NewReader(master)
		text, _ := reader.ReadString(':')
		prompt <- text
		_, _ = io.Copy(&rest, reader)
		close(done)
	}()
	select {
	case got := <-prompt:
		if !strings.Contains(got, "cookies (name=value; ...):") {
			t.Fatalf("unexpected prompt: %q", got)
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("cookie prompt did not appear")
	}
	if _, err := fmt.Fprintln(master, cookie); err != nil {
		t.Fatal(err)
	}
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	select {
	case err := <-wait:
		if err != nil {
			t.Fatalf("login failed: %v, stdout %s", err, stdout.String())
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("login did not finish")
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("terminal output did not finish")
	}
	if strings.Contains(rest.String()+stdout.String(), cookie) || strings.Contains(rest.String()+stdout.String(), token) {
		t.Fatal("the terminal or stdout echoed a credential")
	}
}
