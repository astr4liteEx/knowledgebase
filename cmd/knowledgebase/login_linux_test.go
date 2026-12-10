//go:build linux

package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestLoginPromptHidesTheToken types a token at knowledgebase server login's prompt on
// a real terminal: the terminal must not show it, the token file must hold
// it with mode 0600, and the terminal must have its echo back afterwards.
func TestLoginPromptHidesTheToken(t *testing.T) {
	// Built at run time, so no token-shaped literal is committed.
	token := "kb_" + strings.Repeat("p", 8) + "_" + strings.Repeat("Q", 43)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/info":
			io.WriteString(w, `{"kind":"kb-server-info","schema_version":1,"name":"knowledgebase","version":"0.1.0","api":1,"cursor":0}`)
		case r.URL.Path == "/api/v1/me" && r.Header.Get("Authorization") == "Bearer "+token:
			io.WriteString(w, `{"name":"laptop","role":"client","scopes":["read","propose"]}`)
		default:
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":{"code":"auth","message":"invalid token"}}`)
		}
	}))
	defer srv.Close()

	master, slave := openPTY(t, 100)
	home := t.TempDir()
	cmd := exec.Command(os.Args[0], "server", "login", "--url", srv.URL)
	cmd.Env = []string{"KNOWLEDGEBASE_TEST_MAIN=1", "HOME=" + home, "PATH=", "NO_COLOR=1",
		"XDG_CONFIG_HOME=" + home + "/.config", "XDG_DATA_HOME=" + home + "/.local/share"}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var out bytes.Buffer
	done := make(chan struct{})
	go func() {
		buf := make([]byte, 1024)
		for {
			n, err := master.Read(buf)
			mu.Lock()
			out.Write(buf[:n])
			mu.Unlock()
			if err != nil {
				close(done)
				return
			}
		}
	}()
	// Type only once the prompt shows, as a person does.
	deadline := time.Now().Add(10 * time.Second)
	for {
		mu.Lock()
		prompted := strings.Contains(out.String(), "token: ")
		mu.Unlock()
		if prompted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no prompt; the terminal shows %q", out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := master.Write([]byte(token + "\n")); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("login: %v; the terminal shows %q", err, out.String())
	}
	termios, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil || termios.Lflag&unix.ECHO == 0 {
		t.Fatalf("echo was not restored: %v", err)
	}
	slave.Close()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the terminal's output did not end")
	}
	shown := out.String()
	if strings.Contains(shown, token) || strings.Contains(shown, strings.Repeat("Q", 10)) {
		t.Fatalf("the terminal showed the token: %q", shown)
	}
	if !strings.Contains(shown, "logged in as: laptop (client: read, propose)") {
		t.Fatalf("the terminal shows %q", shown)
	}
	path := filepath.Join(home, ".config", "knowledgebase", "token")
	info, err := os.Stat(path)
	data, _ := os.ReadFile(path)
	if err != nil || info.Mode().Perm() != 0o600 || strings.TrimSpace(string(data)) != token {
		t.Fatalf("token file: %v %v", info, err)
	}
}
