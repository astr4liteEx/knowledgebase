package cli

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/server"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// contextFor builds the Context a command would get, for the helpers that
// no step 09 command uses yet.
func contextFor(te *testEnv, args ...string) *Context {
	cmd := &Command{Name: "probe", Usage: "probe", Output: "records", Run: func(*Context) int { return 0 }}
	positional, flags, err := parseFlags(cmd, args)
	if err != nil {
		te.t.Fatal(err)
	}
	return &Context{
		Ctx: context.Background(), Env: te.env, Cmd: cmd, Args: positional, Flags: flags,
		Out:  newOutput(te.env.Stdout, Style{}, false),
		Diag: newDiag(te.env.Stderr, Style{}, false),
	}
}

func TestClientAgainstTheServer(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	token, _, err := st.CreateToken(context.Background(), "laptop", "client", nil, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := server.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.Backup.Dir = filepath.Join(t.TempDir(), "backups")
	srv, err := server.New(cfg, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	te := newTestEnv(t)
	te.vars["KNOWLEDGEBASE_URL"] = ts.URL
	te.writeFile(filepath.Join(te.configDir(), "token"), token+"\n", 0o600)

	c := contextFor(te)
	client, err := c.Client(true)
	if err != nil {
		t.Fatal(err)
	}
	info, err := client.Info(c.Ctx)
	if err != nil || info.Name != "knowledgebase" {
		t.Fatalf("info = %+v %v", info, err)
	}
	me, err := client.Me(c.Ctx)
	if err != nil || me.Name != "laptop" || me.Role != "client" {
		t.Fatalf("me = %+v %v", me, err)
	}

	// A wrong token is a problem about the request: exit 1, a problem
	// record, and the token nowhere.
	te.vars["KNOWLEDGEBASE_TOKEN"] = "kb_" + strings.Repeat("x", 8) + "_" + strings.Repeat("y", 43)
	c = contextFor(te)
	client, err = c.Client(true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Me(c.Ctx)
	if code := c.Report(err); code != ExitProblems {
		t.Fatalf("bad token exit = %d", code)
	}
	_ = c.Out.finish()
	out := te.stdout.String() + te.stderr.String()
	if !strings.Contains(te.stdout.String(), `"rule":"auth"`) || strings.Contains(out, te.vars["KNOWLEDGEBASE_TOKEN"]) {
		t.Fatalf("bad token output = %q", out)
	}

	// No server answering is exit 3 with a hint.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	te.stdout.Reset()
	te.stderr.Reset()
	c = contextFor(te, "--server", "http://"+addr)
	client, err = c.Client(false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Info(c.Ctx)
	if code := c.Report(err); code != ExitFailed || !strings.Contains(te.stderr.String(), "--offline") {
		t.Fatalf("down = %d %q", code, te.stderr.String())
	}

	// No server configured, and no token, are settings failures.
	delete(te.vars, "KNOWLEDGEBASE_URL")
	delete(te.vars, "KNOWLEDGEBASE_TOKEN")
	if _, err := contextFor(te).Client(false); err != ErrNoServer {
		t.Fatalf("no server = %v", err)
	}
}
