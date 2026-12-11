package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	kbrender "github.com/astr4liteEx/knowledgebase/internal/render"
	"github.com/astr4liteEx/knowledgebase/internal/seedstore"
	"github.com/astr4liteEx/knowledgebase/internal/server"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/seed"
)

// serverClock is the fixture server's time; each change it applies moves it
// on a minute, so updated_at orders entries.
var serverClock = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

// kbServer is a real knowledgebase-server behind httptest: the seeded types and key
// definitions, an admin and a client token, and a fixed clock, so what it
// answers is the same every run.
type kbServer struct {
	t          *testing.T
	store      *store.Store
	http       *httptest.Server
	url        string
	client     string
	admin      string
	clientMeta *store.Token
	adminMeta  *store.Token
	service    *change.Service

	mu   sync.Mutex
	now  time.Time
	n    int
	fail func(*http.Request) bool
	drop func(*http.Request) bool
	// streams is the context the open live streams run under; endStreams
	// cancels it, as a server restart ends them.
	streams    context.Context
	endStreamF context.CancelFunc
}

// endStreams ends every open live stream from the server's side, as a
// restart or a proxy's timeout would. New streams open as usual.
func (k *kbServer) endStreams() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.endStreamF()
	k.streams, k.endStreamF = context.WithCancel(context.Background())
}

// newKBServer starts a fixture server; configure changes its configuration
// first.
func newKBServer(t *testing.T, configure ...func(*server.Config)) *kbServer {
	t.Helper()
	k := &kbServer{t: t, now: serverClock}
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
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
	if k.admin, k.adminMeta, err = st.CreateToken(ctx, "admin", "admin", nil, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if k.client, k.clientMeta, err = st.CreateToken(ctx, "laptop", "client", nil, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	// The built-in checks and sets, and no global set, so a note's minimal
	// check set finishes at once.
	if err := seedstore.Ensure(ctx, st, actor); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, "checks.global_set", "none", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	cfg := server.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.Backup.Dir = filepath.Join(t.TempDir(), "backups")
	for _, change := range configure {
		change(&cfg)
	}
	srv, err := server.New(cfg, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	srv.WithClock(k.clock)
	runner := check.NewRunner(st, kbrender.New())
	runner.Now = k.clock
	service := change.NewService(st, runner).WithClock(k.clock)
	srv.WithChanges(service)
	k.service = service
	workerCtx, stopWorkers := context.WithCancel(context.Background())
	service.Start(workerCtx)
	t.Cleanup(func() {
		stopWorkers()
		service.Wait()
	})
	handler := srv.Handler()
	k.streams, k.endStreamF = context.WithCancel(context.Background())
	k.http = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k.mu.Lock()
		fail, drop, streams := k.fail, k.drop, k.streams
		k.mu.Unlock()
		if r.URL.Path == "/api/v1/live" {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			stop := context.AfterFunc(streams, cancel)
			defer stop()
			r = r.WithContext(ctx)
		}
		if drop != nil && drop(r) {
			// Drop the answer as a lost connection would: no status line.
			if hijacker, ok := w.(http.Hijacker); ok {
				if conn, _, err := hijacker.Hijack(); err == nil {
					conn.Close()
					return
				}
			}
		}
		if fail != nil && fail(r) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"code":"unavailable","message":"injected failure"}}`)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		// Open live streams would hold the listener's close up.
		srv.Close()
		k.http.Close()
	})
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

// dropWith closes the connection without an answer for the requests f picks,
// as a lost network would; nil heals it.
func (k *kbServer) dropWith(f func(*http.Request) bool) {
	k.mu.Lock()
	k.drop = f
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

// demoEntries reads the hand-written sample entries that are test data only.
// The product no longer embeds or seeds them.
func demoEntries(t *testing.T) []*domain.Entry {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "demo-entries.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	var entries []*domain.Entry
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var entry domain.Entry
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatalf("demo fixture line %d: %v", len(entries)+1, err)
		}
		entries = append(entries, &entry)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("demo fixture is empty")
	}
	return entries
}

func TestDemoEntriesFixture(t *testing.T) {
	entries := demoEntries(t)
	if len(entries) != 11 {
		t.Fatalf("got %d demo entries, want 11", len(entries))
	}
	bySlug := map[string]*domain.Entry{}
	for _, entry := range entries {
		bySlug[entry.Slug] = entry
	}
	for _, slug := range []string{"git-branch-show", "reflected-xss", "smb-signing-disabled", "tls-weak-protocols", "executive-summary", "deploy-notes"} {
		if bySlug[slug] == nil {
			t.Fatalf("demo fixture lacks %s", slug)
		}
	}
	if got := bySlug["reflected-xss"].Keys["nessus.plugin_id"]; len(got) != 1 || got[0] != "11219" {
		t.Fatalf("reflected-xss keys = %v", got)
	}
	for slug, want := range map[string]string{
		"outdated-unsupported-software":          "software",
		"outdated-unsupported-operating-systems": "operating-system",
		"outdated-unsupported-network-devices":   "network-device",
		"outdated-unsupported-hardware":          "hardware",
	} {
		entry := bySlug[slug]
		if entry == nil {
			t.Fatalf("demo fixture lacks %s", slug)
		}
		if got := entry.Keys["finding"]; len(got) != 1 || got[0] != want {
			t.Fatalf("%s finding keys = %v", slug, got)
		}
	}
	if bySlug["executive-summary"].Type != "report-page" {
		t.Fatalf("page type = %s", bySlug["executive-summary"].Type)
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
	// A deep copy: edit may change a map, and before is the base snapshot.
	after := entryCopy(before)
	edit(after)
	k.apply("Update "+before.Slug, domain.Op{Op: domain.OpSet, EntryID: id, BaseRev: before.Rev, Before: before, After: after})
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

func noteEntry(n int, slug, title, body string, links ...domain.Link) *domain.Entry {
	return &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion, ID: entryID(n), Type: "note",
		Slug: slug, Title: title, Summary: title + ".",
		Content: map[string]any{"body": body},
		Tags:    []string{}, Keys: map[string][]string{}, Links: links,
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

// strictNoteType adds a type whose check set requires the must-have tag, for
// a deterministically blocked change.
func (k *kbServer) strictNoteType(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	actor := store.Actor{ID: "test", Name: "test"}
	definition := check.Definition{
		Name: "required-tags", Title: "Required tags", Kind: check.KindBuiltin,
		Enabled: true, Required: true, Config: map[string]any{"tags": []any{"must-have"}},
	}
	if err := check.SaveDefinition(ctx, k.store, definition, actor); err != nil {
		t.Fatal(err)
	}
	set := check.Set{Name: "strict-tags", Title: "Must have a tag", Stages: [][]string{{"required-tags"}}}
	if err := check.SaveSet(ctx, k.store, set, actor); err != nil {
		t.Fatal(err)
	}
	types, err := seed.Types()
	if err != nil {
		t.Fatal(err)
	}
	var note *domain.Type
	for _, typ := range types {
		if typ.Name == "note" {
			note = typ
		}
	}
	if note == nil {
		t.Fatal("no seeded note type")
	}
	strict := *note
	strict.Name, strict.Title, strict.Description = "strict-note", "Strict note", "A note that must be tagged."
	strict.Checks = domain.CheckBinding{Set: "strict-tags"}
	strict.Rev, strict.UpdatedAt = "", ""
	strict.Fields = append([]domain.Field(nil), note.Fields...)
	if _, err := k.store.PutType(ctx, &strict, "", actor); err != nil {
		t.Fatal(err)
	}
}

// noteID is a fixture note's entry ID.

// clientEnv is a test world logged in to the fixture server as the client
// token, with an empty cache.
func (k *kbServer) clientEnv(t *testing.T) *testEnv { return k.tokenEnv(t, k.client) }

// adminEnv is a test world logged in as the fixture's admin token.
func (k *kbServer) adminEnv(t *testing.T) *testEnv { return k.tokenEnv(t, k.admin) }

func (k *kbServer) tokenEnv(t *testing.T, token string) *testEnv {
	t.Helper()
	te := newTestEnv(t)
	te.writeFile(filepath.Join(te.configDir(), "config.yaml"), "server:\n  url: "+k.url+"\n", 0o600)
	te.writeFile(filepath.Join(te.configDir(), "token"), token+"\n", 0o600)
	return te
}

// cachePath is the cache file of a test world.
func (te *testEnv) cachePath() string {
	return filepath.Join(te.vars["XDG_DATA_HOME"], "knowledgebase", "cache.sqlite")
}
