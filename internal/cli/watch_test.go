package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// fastWatch shortens knowledgebase sync --watch's pauses for a test.
func fastWatch(t *testing.T) {
	t.Helper()
	settle, retry, retryMax := syncSettle, watchRetry, watchRetryMax
	syncSettle, watchRetry, watchRetryMax = 10*time.Millisecond, 20*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { syncSettle, watchRetry, watchRetryMax = settle, retry, retryMax })
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// watchRun is knowledgebase running in the background until stopped.
type watchRun struct {
	t      *testing.T
	cancel context.CancelFunc
	done   chan int
	code   int
	ended  bool
	stdout *lockedBuffer
	stderr *lockedBuffer
}

func startWatch(t *testing.T, te *testEnv, stdout io.Writer, args ...string) *watchRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w := &watchRun{t: t, cancel: cancel, done: make(chan int, 1), stdout: &lockedBuffer{}, stderr: &lockedBuffer{}}
	env := *te.env
	env.Stdout, env.Stderr = w.stdout, w.stderr
	if stdout != nil {
		env.Stdout = stdout
	}
	go func() { w.done <- Run(ctx, &env, args) }()
	t.Cleanup(func() { w.stop() })
	return w
}

// wait returns knowledgebase's exit code once it ends by itself.
func (w *watchRun) wait() int {
	w.t.Helper()
	if !w.ended {
		select {
		case w.code = <-w.done:
			w.ended = true
		case <-time.After(10 * time.Second):
			w.t.Fatalf("knowledgebase did not end; stderr:\n%s", w.stderr.String())
		}
	}
	return w.code
}

// stop interrupts knowledgebase and returns its exit code.
func (w *watchRun) stop() int {
	w.t.Helper()
	w.cancel()
	return w.wait()
}

// syncs are the kb-sync records printed so far.
func (w *watchRun) syncs() []domain.Sync {
	w.t.Helper()
	var out []domain.Sync
	for _, line := range strings.Split(strings.TrimSpace(w.stdout.String()), "\n") {
		if line == "" {
			continue
		}
		var rec domain.Sync
		if err := json.Unmarshal([]byte(line), &rec); err != nil || rec.Kind != domain.KindSync {
			w.t.Fatalf("output line is not a kb-sync record: %q (%v)", line, err)
		}
		out = append(out, rec)
	}
	return out
}

// reaches waits until a printed record reaches the server's cursor.
func (w *watchRun) reaches(k *kbServer) {
	w.t.Helper()
	want, err := k.store.Cursor(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	waitUntil(w.t, func() bool {
		recs := w.syncs()
		return len(recs) > 0 && recs[len(recs)-1].Cursor == want
	}, func() string {
		return "a kb-sync record at cursor " + itoa(want) + "; stdout:\n" + w.stdout.String() + "stderr:\n" + w.stderr.String()
	})
}

func waitUntil(t *testing.T, ok func() bool, what func() string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func note(n int, slug, title string) *domain.Entry {
	return &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: entryID(n), Type: "note", Slug: slug, Title: title,
		Content: map[string]any{"body": "Body of " + slug + "."},
	}
}

func TestSyncWatchFollowsChanges(t *testing.T) {
	fastWatch(t)
	k := newKBServer(t)
	k.add(note(1, "first-note", "First note"))
	te := k.clientEnv(t)
	w := startWatch(t, te, nil, "sync", "--watch")
	w.reaches(k)

	k.add(note(2, "second-note", "Second note"))
	w.reaches(k)
	k.update(entryID(1), func(e *domain.Entry) { e.Title = "First note, edited" })
	w.reaches(k)
	k.remove(entryID(2))
	w.reaches(k)
	if code := w.stop(); code != ExitOK {
		t.Fatalf("interrupted watch = %d; stderr:\n%s", code, w.stderr.String())
	}
	recs := w.syncs()
	for i := 1; i < len(recs); i++ {
		if recs[i].Cursor <= recs[i-1].Cursor {
			t.Fatalf("records do not move forward: %+v", recs)
		}
	}
	if first := recs[0]; first.Entries != 1 || first.Types == 0 {
		t.Fatalf("first record = %+v", first)
	}
	// The cache followed each change.
	got := te.run("--offline", "entry", "get", "first-note")
	if got.code != ExitOK || !strings.Contains(got.stdout, "First note, edited") {
		t.Fatalf("offline read of the edited note = %d %s %s", got.code, got.stdout, got.stderr)
	}
	if got := te.run("--offline", "entry", "get", "second-note"); got.code == ExitOK {
		t.Fatalf("the removed note is still read offline: %s", got.stdout)
	}
}

func TestSyncWatchersShareDefinitionDeletions(t *testing.T) {
	fastWatch(t)
	k := newKBServer(t)
	te := k.clientEnv(t)
	first := startWatch(t, te, nil, "sync", "--watch")
	second := startWatch(t, te, nil, "sync", "--watch")
	first.reaches(k)
	second.reaches(k)
	if err := k.store.DeleteType(context.Background(), "note", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := k.store.DeleteKey(context.Background(), "mitre.attack_id", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	first.reaches(k)
	second.reaches(k)
	if code := first.stop(); code != ExitOK {
		t.Fatalf("first watch = %d: %s", code, first.stderr.String())
	}
	if code := second.stop(); code != ExitOK {
		t.Fatalf("second watch = %d: %s", code, second.stderr.String())
	}
	mustRun(t, te, ExitProblems, "--offline", "type", "get", "note")
	mustRun(t, te, ExitProblems, "--offline", "key", "get", "mitre.attack_id")
}

func TestSyncWatchCatchesUpAfterAnOutage(t *testing.T) {
	fastWatch(t)
	k := newKBServer(t)
	te := k.clientEnv(t)
	w := startWatch(t, te, nil, "sync", "--watch")
	w.reaches(k)

	// The stream ends and cannot come back for a while; changes meanwhile
	// send nothing to this watcher.
	k.dropWith(func(r *http.Request) bool { return r.URL.Path == "/api/v1/live" })
	k.endStreams()
	waitUntil(t, func() bool { return strings.Contains(w.stderr.String(), "live updates interrupted") },
		func() string { return "an interruption note; stderr:\n" + w.stderr.String() })
	k.add(note(1, "missed-note", "Missed note"))
	k.add(note(2, "another-missed", "Another missed"))
	k.dropWith(nil)
	w.reaches(k)
	if !strings.Contains(w.stderr.String(), "live updates resumed") {
		t.Fatalf("no recovery note; stderr:\n%s", w.stderr.String())
	}

	// A server that ends its streams, as a restart does, is followed again.
	k.endStreams()
	k.add(note(3, "after-restart", "After restart"))
	w.reaches(k)
	if code := w.stop(); code != ExitOK {
		t.Fatalf("watch = %d; stderr:\n%s", code, w.stderr.String())
	}
	if strings.Contains(w.stderr.String(), "warning") || strings.Contains(w.stderr.String(), "error") {
		t.Fatalf("an outage is not a warning or an error; stderr:\n%s", w.stderr.String())
	}
}

func TestSyncWatchRetriesAFailedSync(t *testing.T) {
	fastWatch(t)
	k := newKBServer(t)
	te := k.clientEnv(t)
	w := startWatch(t, te, nil, "sync", "--watch")
	w.reaches(k)
	k.failWith(func(r *http.Request) bool { return r.URL.Path == "/api/v1/sync" })
	k.add(note(1, "retried-note", "Retried note"))
	waitUntil(t, func() bool { return strings.Contains(w.stderr.String(), "503") },
		func() string { return "a failed sync; stderr:\n" + w.stderr.String() })
	k.failWith(nil)
	w.reaches(k)
	if code := w.stop(); code != ExitOK {
		t.Fatalf("watch = %d", code)
	}
}

func TestSyncWatchEndsWhenTheTokenIsRevoked(t *testing.T) {
	fastWatch(t)
	k := newKBServer(t)
	te := k.clientEnv(t)
	w := startWatch(t, te, nil, "sync", "--watch")
	w.reaches(k)
	if err := k.store.RevokeToken(context.Background(), k.clientMeta.ID, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	// Either the stream's auth event or the next sync's 401 ends it first.
	if code := w.wait(); code != ExitProblems {
		t.Fatalf("watch after revocation = %d; stderr:\n%s", code, w.stderr.String())
	}
	if !strings.Contains(w.stderr.String(), "log in again") {
		t.Fatalf("stderr:\n%s", w.stderr.String())
	}
}

// fakeLiveServer answers info, an empty sync and one live stream.
func fakeLiveServer(t *testing.T, stream string) *testEnv {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/info":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"kind":"kb-server-info","schema_version":1,"name":"knowledgebase","version":"0.1.0","api":1,"cursor":0,"capabilities":["live","lookup","sync"]}`)
		case "/api/v1/sync":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"cursor":0,"more":false,"types":[],"keys":[],"entries":[],"deleted":[]}`)
		case "/api/v1/live":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, stream)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	te := newTestEnv(t)
	te.writeFile(filepath.Join(te.configDir(), "config.yaml"), "server:\n  url: "+srv.URL+"\n", 0o600)
	te.writeFile(filepath.Join(te.configDir(), "token"), "kb_abcdefgh_secret\n", 0o600)
	return te
}

// A stream that ends with an auth event ends the watch with an auth
// problem, not a retry.
func TestSyncWatchEndsOnAnAuthEvent(t *testing.T) {
	fastWatch(t)
	te := fakeLiveServer(t, "retry: 3000\n\nevent: reset\ndata: {}\n\nevent: ready\nid: abc-1\ndata: {}\n\nevent: auth\ndata: {}\n\n")
	w := startWatch(t, te, nil, "sync", "--watch")
	if code := w.wait(); code != ExitProblems {
		t.Fatalf("watch = %d; stderr:\n%s", code, w.stderr.String())
	}
	if !strings.Contains(w.stderr.String(), "no longer has access") {
		t.Fatalf("stderr:\n%s", w.stderr.String())
	}
}

func TestSyncWatchQuiet(t *testing.T) {
	fastWatch(t)
	k := newKBServer(t)
	te := k.clientEnv(t)
	w := startWatch(t, te, nil, "sync", "--watch", "--quiet")
	k.add(note(1, "quiet-note", "Quiet note"))
	waitUntil(t, func() bool {
		return te.run("--offline", "entry", "get", "quiet-note").code == ExitOK
	}, func() string { return "the note in the cache; stderr:\n" + w.stderr.String() })
	if code := w.stop(); code != ExitOK || w.stdout.String() != "" {
		t.Fatalf("quiet watch = %d, stdout %q", code, w.stdout.String())
	}
}

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, syscall.EPIPE }

// A reader that goes away, as knowledgebase sync --watch | head -1 does, ends the
// watch quietly.
func TestSyncWatchEndsQuietlyOnABrokenPipe(t *testing.T) {
	fastWatch(t)
	k := newKBServer(t)
	te := k.clientEnv(t)
	w := startWatch(t, te, brokenPipe{}, "sync", "--watch")
	if code := w.wait(); code != ExitOK || w.stderr.String() != "" {
		t.Fatalf("watch into a closed pipe = %d, stderr %q", code, w.stderr.String())
	}
}

func TestSyncWatchRefusals(t *testing.T) {
	k := newKBServer(t)
	te := k.clientEnv(t)
	if got := te.run("--offline", "sync", "--watch"); got.code != ExitFailed || !strings.Contains(got.stderr, "--offline") {
		t.Fatalf("offline watch = %d %s", got.code, got.stderr)
	}
	// A server from before live updates.
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"kind":"kb-server-info","schema_version":1,"name":"knowledgebase","version":"0.1.0","api":1,"cursor":0,"capabilities":["lookup","sync"]}`)
	}))
	t.Cleanup(old.Close)
	te = newTestEnv(t)
	te.writeFile(filepath.Join(te.configDir(), "config.yaml"), "server:\n  url: "+old.URL+"\n", 0o600)
	te.writeFile(filepath.Join(te.configDir(), "token"), k.client+"\n", 0o600)
	if got := te.run("sync", "--watch"); got.code != ExitFailed || !strings.Contains(got.stderr, "does not offer live updates") {
		t.Fatalf("watch against an older server = %d %s", got.code, got.stderr)
	}
}

// Two watchers may share one cache: both keep up, and its cursor ends at
// the server's.
func TestSyncWatchersShareACache(t *testing.T) {
	fastWatch(t)
	k := newKBServer(t)
	te := k.clientEnv(t)
	first := startWatch(t, te, nil, "sync", "--watch")
	second := startWatch(t, te, nil, "sync", "--watch")
	first.reaches(k)
	second.reaches(k)
	for i := 1; i <= 5; i++ {
		k.add(note(i, "shared-"+itoa(int64(i)), "Shared "+itoa(int64(i))))
	}
	first.reaches(k)
	second.reaches(k)
	if a, b := first.stop(), second.stop(); a != ExitOK || b != ExitOK {
		t.Fatalf("watchers = %d, %d; stderr:\n%s\n%s", a, b, first.stderr.String(), second.stderr.String())
	}
	want, err := k.store.Cursor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := te.run("cache", "verify")
	var info struct{ Cursor, Entries int64 }
	if got.code != ExitOK || json.Unmarshal([]byte(got.stdout), &info) != nil || info.Cursor != want || info.Entries != 5 {
		t.Fatalf("shared cache = %d %s %s", got.code, got.stdout, got.stderr)
	}
}
