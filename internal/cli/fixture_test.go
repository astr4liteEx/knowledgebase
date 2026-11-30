package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/astr4liteEx/kb/internal/domain"
	"github.com/astr4liteEx/kb/internal/server"
	"github.com/astr4liteEx/kb/internal/store"
	"github.com/astr4liteEx/kb/seed"
)

// serverClock is the fixture server's time; each change it applies moves it
// on a minute, so updated_at orders entries.
var serverClock = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

// kbServer is a real kb-server behind httptest: the seeded types and key
// definitions, an admin and a client token, and a fixed clock, so what it
// answers is the same every run.
type kbServer struct {
	t      *testing.T
	store  *store.Store
	http   *httptest.Server
	url    string
	client string
	admin  string

	mu   sync.Mutex
	now  time.Time
	n    int
	fail func(*http.Request) bool
}

func newKBServer(t *testing.T) *kbServer {
	t.Helper()
	k := &kbServer{t: t, now: serverClock}
	st, err := store.Open(filepath.Join(t.TempDir(), "kb.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	st.WithClock(k.clock)
	ctx := context.Background()
	actor := store.Actor{ID: "test", Name: "test"}
	keys, err := seed.Keys()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if _, err := st.PutKey(ctx, key, "", actor); err != nil {
			t.Fatal(err)
		}
	}
	types, err := seed.Types()
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range types {
		if _, err := st.PutType(ctx, typ, "", actor); err != nil {
			t.Fatal(err)
		}
	}
	if k.admin, _, err = st.CreateToken(ctx, "admin", "admin", nil, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if k.client, _, err = st.CreateToken(ctx, "laptop", "client", nil, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	cfg := server.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.Backup.Dir = filepath.Join(t.TempDir(), "backups")
	srv, err := server.New(cfg, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	srv.WithClock(k.clock)
	handler := srv.Handler()
	k.http = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k.mu.Lock()
		fail := k.fail
		k.mu.Unlock()
		if fail != nil && fail(r) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"code":"unavailable","message":"injected failure"}}`)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(k.http.Close)
	k.store, k.url = st, k.http.URL
	return k
}

func (k *kbServer) clock() time.Time {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.now
}

// failWith makes the server answer 503 to the requests f picks; nil heals
// it.
func (k *kbServer) failWith(f func(*http.Request) bool) {
	k.mu.Lock()
	k.fail = f
	k.mu.Unlock()
}

// apply commits one change, a minute after the last.
func (k *kbServer) apply(message string, ops ...domain.Op) {
	k.t.Helper()
	k.mu.Lock()
	k.n++
	k.now = k.now.Add(time.Minute)
	now, n := k.now, k.n
	k.mu.Unlock()
	entropy := sha256.Sum256([]byte(fmt.Sprintf("change %d", n)))
	id, err := domain.NewChangeIDAt(now, bytes.NewReader(entropy[:10]))
	if err != nil {
		k.t.Fatal(err)
	}
	change := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion, ID: id,
		Author: domain.Author{ID: "tok_test", Name: "tester"}, Message: message,
		Status: domain.ChangePending, Ops: ops,
	}
	if _, err := k.store.Apply(context.Background(), change, store.ApplyOptions{Now: now}); err != nil {
		k.t.Fatal(err)
	}
}

func (k *kbServer) add(entries ...*domain.Entry) {
	k.t.Helper()
	for _, e := range entries {
		k.apply("Add "+e.Slug, domain.Op{Op: domain.OpAdd, EntryID: e.ID, After: e})
	}
}

// update replaces an entry's content with edit's result.
func (k *kbServer) update(id string, edit func(*domain.Entry)) {
	k.t.Helper()
	before, err := k.store.Entry(context.Background(), id)
	if err != nil {
		k.t.Fatal(err)
	}
	after := *before
	edit(&after)
	k.apply("Update "+before.Slug, domain.Op{Op: domain.OpSet, EntryID: id, BaseRev: before.Rev, Before: before, After: &after})
}

func (k *kbServer) remove(id string) {
	k.t.Helper()
	before, err := k.store.Entry(context.Background(), id)
	if err != nil {
		k.t.Fatal(err)
	}
	k.apply("Remove "+before.Slug, domain.Op{Op: domain.OpRemove, EntryID: id, BaseRev: before.Rev, Before: before})
}

// entryID is fixture entry n's ID.
func entryID(n int) string { return fmt.Sprintf("kb_01jd%022d", n) }

func finding(n int, slug, title, severity string, tags []string, keys map[string][]string, links ...domain.Link) *domain.Entry {
	return &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion, ID: entryID(n), Type: "report-finding",
		Slug: slug, Title: title, Summary: title + ", in short.",
		Content: map[string]any{
			"severity": severity, "description": "How " + strings.ToLower(title) + " shows itself.",
			"remediation": "How to remediate " + strings.ToLower(title) + ".",
		},
		Tags: tags, Keys: keys, Links: links,
	}
}

func command(n int, slug, title, cmd string, tags []string) *domain.Entry {
	return &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion, ID: entryID(n), Type: "command",
		Slug: slug, Title: title, Summary: title + ".",
		Content: map[string]any{"command": cmd, "description": title + "."},
		Tags:    tags, Keys: map[string][]string{}, Links: []domain.Link{},
	}
}

// fixtureEntries are invented entries over two types, with tags, keys and
// a link.
func fixtureEntries() []*domain.Entry {
	return []*domain.Entry{
		finding(1, "reflected-xss", "Reflected cross-site scripting", "high", []string{"web", "xss"},
			map[string][]string{"cve": {"CVE-2024-0001"}, "nessus.plugin_id": {"11219"}}),
		finding(2, "smb-signing-disabled", "SMB signing not required", "medium", []string{"windows", "smb"},
			map[string][]string{"nessus.plugin_id": {"57608"}}, domain.Link{Relation: "related", Target: entryID(1)}),
		finding(3, "tls-weak-protocols", "Weak TLS protocol versions", "medium", []string{"tls", "web"},
			map[string][]string{"nessus.plugin_id": {"104743"}}),
		command(4, "git-branch-show", "Show the current branch", "git branch --show-current", []string{"git"}),
		command(5, "git-log-graph", "show the log as a graph", "git log --graph --oneline", []string{"git", "web"}),
	}
}

// clientEnv is a test world logged in to the fixture server as the client
// token, with an empty cache.
func (k *kbServer) clientEnv(t *testing.T) *testEnv {
	t.Helper()
	te := newTestEnv(t)
	te.writeFile(filepath.Join(te.configDir(), "config.yaml"), "server:\n  url: "+k.url+"\n", 0o600)
	te.writeFile(filepath.Join(te.configDir(), "token"), k.client+"\n", 0o600)
	return te
}

// cachePath is the cache file of a test world.
func (te *testEnv) cachePath() string {
	return filepath.Join(te.vars["XDG_DATA_HOME"], "kb", "cache.sqlite")
}
