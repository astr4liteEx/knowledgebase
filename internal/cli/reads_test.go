package cli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func mustRun(t *testing.T, te *testEnv, code int, args ...string) result {
	t.Helper()
	r := te.run(args...)
	if r.code != code {
		t.Fatalf("knowledgebase %s = exit %d, want %d\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), r.code, code, r.stdout, r.stderr)
	}
	return r
}

func syncRecord(t *testing.T, out string) map[string]any {
	t.Helper()
	recs := records(t, out)
	if len(recs) != 1 || recs[0]["kind"] != "kb-sync" {
		t.Fatalf("sync printed %v", recs)
	}
	return recs[0]
}

func counts(rec map[string]any) [4]float64 {
	return [4]float64{rec["types"].(float64), rec["keys"].(float64), rec["entries"].(float64), rec["deleted"].(float64)}
}

// TestOfflineReadsEqualOnline is the step's first acceptance: after knowledgebase
// sync, every selection read with --offline prints the records an online
// read prints.
func TestOfflineReadsEqualOnline(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	mustRun(t, te, ExitOK, "sync")
	for _, args := range [][]string{
		{"entry", "get"},
		{"entry", "get", "--type", "report-finding"},
		{"entry", "get", "--type", "command", "--type", "report-finding", "--sort", "title"},
		{"entry", "get", "--tag", "web", "--tag", "git"},
		{"entry", "get", "--tag", "web", "--tag", "XSS", "--all-tags"},
		{"entry", "get", "--key", "nessus.plugin_id=57608"},
		{"entry", "get", "--key", "nessus.plugin_id=57608", "--key", "nessus.plugin_id=11219"},
		{"entry", "get", "--key", "nessus.plugin_id=11219", "--key", "cve=CVE-2024-0001"},
		{"entry", "get", "--query", "remediate signing"},
		{"entry", "get", "--sort", "updated", "--limit", "3"},
		{"entry", "get", "--type", "report-finding", "--type", "command", "--limit", "2"},
		{"entry", "get", "reflected-xss", entryID(4), "git-log-graph"},
		{"entry", "get", "--emit", "finding", "--type", "report-finding"},
		{"type", "get"},
		{"type", "get", "command", "report-finding"},
		{"key", "get"},
		{"key", "get", "cve"},
	} {
		online := mustRun(t, te, ExitOK, args...)
		offline := mustRun(t, te, ExitOK, append([]string{"--offline"}, args...)...)
		if online.stdout != offline.stdout || online.stdout == "" {
			t.Errorf("%v: online and offline differ\nonline:\n%s\noffline:\n%s", args, online.stdout, offline.stdout)
		}
		if online.stderr != "" {
			t.Errorf("%v: online stderr %q", args, online.stderr)
		}
		if offline.stderr != "knowledgebase: cache is less than a minute old; run knowledgebase sync for the latest entries\n" {
			t.Errorf("%v: offline stderr %q", args, offline.stderr)
		}
	}
	// The age the note gives is the cache's.
	te.env.Now = func() time.Time { return time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC) }
	if r := mustRun(t, te, ExitOK, "--offline", "entry", "get"); !strings.Contains(r.stderr, "cache is 2h old") {
		t.Fatalf("age note = %q", r.stderr)
	}
}

// TestSyncDeltasTombstonesAndResume: a sync with no server change is a
// no-op, a change and a tombstone sync exactly once, and a sync cut off
// part way resumes from the last batch it committed.
func TestSyncDeltasTombstonesAndResume(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	first := syncRecord(t, mustRun(t, te, ExitOK, "sync").stdout)
	if counts(first) != [4]float64{4, 6, 5, 0} {
		t.Fatalf("first sync = %v", first)
	}
	if again := syncRecord(t, mustRun(t, te, ExitOK, "sync").stdout); counts(again) != [4]float64{} || again["cursor"] != first["cursor"] {
		t.Fatalf("a sync with no change = %v", again)
	}
	k.update(entryID(3), func(e *domain.Entry) { e.Title = "Weak TLS versions offered" })
	k.remove(entryID(4))
	delta := syncRecord(t, mustRun(t, te, ExitOK, "sync").stdout)
	if counts(delta) != [4]float64{0, 0, 1, 1} {
		t.Fatalf("delta = %v", delta)
	}
	if again := syncRecord(t, mustRun(t, te, ExitOK, "sync").stdout); counts(again) != [4]float64{} {
		t.Fatalf("the delta came twice: %v", again)
	}
	r := mustRun(t, te, ExitOK, "--offline", "entry", "get", "tls-weak-protocols")
	if !strings.Contains(r.stdout, "Weak TLS versions offered") {
		t.Fatalf("the change did not sync: %s", r.stdout)
	}
	mustRun(t, te, ExitProblems, "--offline", "entry", "get", "git-branch-show")
	// --quiet prints nothing.
	if r := mustRun(t, te, ExitOK, "sync", "--quiet"); r.stdout != "" || r.stderr != "" {
		t.Fatalf("quiet sync = %+v", r)
	}

	// Cut off after the first of several batches: exit 3, the first batch
	// kept, and the next run finishes the job.
	old := syncBatch
	syncBatch = 3
	defer func() { syncBatch = old }()
	// Count the batches a whole sync takes, then cut the next one off
	// before its last.
	batches := 0
	k.failWith(func(r *http.Request) bool {
		if r.URL.Path == "/api/v1/sync" {
			batches++
		}
		return false
	})
	mustRun(t, k.clientEnv(t), ExitOK, "sync")
	if batches < 3 {
		t.Fatalf("a sync of 3 rows a batch took %d batches", batches)
	}
	te2 := k.clientEnv(t)
	calls := 0
	k.failWith(func(r *http.Request) bool {
		if r.URL.Path == "/api/v1/sync" {
			calls++
			return calls == batches
		}
		return false
	})
	if r := te2.run("sync"); r.code != ExitFailed || !strings.Contains(r.stderr, "injected failure") {
		t.Fatalf("interrupted sync = %+v", r)
	}
	k.failWith(nil)
	partial := mustRun(t, te2, ExitOK, "--offline", "entry", "get")
	if n := len(records(t, partial.stdout)); n == 0 || n >= 5 {
		t.Fatalf("an interrupted sync kept %d entries", n)
	}
	if !strings.Contains(partial.stderr, "never synced") {
		t.Fatalf("an unfinished sync counted as one: %q", partial.stderr)
	}
	mustRun(t, te2, ExitOK, "sync")
	online := mustRun(t, te2, ExitOK, "entry", "get")
	if offline := mustRun(t, te2, ExitOK, "--offline", "entry", "get"); offline.stdout != online.stdout {
		t.Fatalf("a resumed sync differs from the server:\n%s\n%s", offline.stdout, online.stdout)
	}
	// A full sync refetches all, and the next delta has nothing to send.
	full := syncRecord(t, mustRun(t, te2, ExitOK, "sync", "--full").stdout)
	if full["full"] != true || full["entries"].(float64) != 4 {
		t.Fatalf("full sync = %v", full)
	}
	if again := syncRecord(t, mustRun(t, te2, ExitOK, "sync").stdout); counts(again) != [4]float64{} {
		t.Fatalf("delta after a full sync = %v", again)
	}
}

func TestPagedFullSyncSeesDeletionAndResumes(t *testing.T) {
	oldBatch := syncBatch
	syncBatch = 1
	defer func() { syncBatch = oldBatch }()
	for _, interrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupt-%t", interrupt), func(t *testing.T) {
			k := newKBServer(t)
			k.add(note(1, "first-note", "First note"))
			firstSeq, err := k.store.Cursor(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			k.add(note(2, "second-note", "Second note"))
			te := k.clientEnv(t)
			var removed atomic.Bool
			k.failWith(func(r *http.Request) bool {
				if r.URL.Path != "/api/v1/sync" || removed.Load() {
					return false
				}
				since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
				if since < firstSeq {
					return false
				}
				// The first entry was in a committed batch. Delete it just
				// before the continuation fetches the next batch.
				removed.Store(true)
				k.remove(entryID(1))
				return interrupt
			})
			if interrupt {
				mustRun(t, te, ExitFailed, "sync", "--full")
				k.failWith(nil)
				resumed := syncRecord(t, mustRun(t, te, ExitOK, "sync").stdout)
				if resumed["deleted"].(float64) != 1 {
					t.Fatalf("resumed sync did not receive the deletion: %v", resumed)
				}
			} else {
				full := syncRecord(t, mustRun(t, te, ExitOK, "sync", "--full").stdout)
				k.failWith(nil)
				if full["deleted"].(float64) != 1 {
					t.Fatalf("full continuation did not receive the deletion: %v", full)
				}
			}
			if !removed.Load() {
				t.Fatal("test did not delete between batches")
			}
			mustRun(t, te, ExitProblems, "--offline", "entry", "get", "first-note")
			mustRun(t, te, ExitOK, "--offline", "entry", "get", "second-note")
			if again := syncRecord(t, mustRun(t, te, ExitOK, "sync").stdout); again["deleted"].(float64) != 0 {
				t.Fatalf("deletion arrived twice: %v", again)
			}
		})
	}
}

func TestSyncRemovesDeletedDefinitions(t *testing.T) {
	k := newKBServer(t)
	ctx := context.Background()
	note, err := k.store.Type(ctx, "note")
	if err != nil {
		t.Fatal(err)
	}
	key, err := k.store.Key(ctx, "mitre.attack_id")
	if err != nil {
		t.Fatal(err)
	}
	te := k.clientEnv(t)
	before := syncRecord(t, mustRun(t, te, ExitOK, "sync").stdout)
	// Another cache has only read-through data, not a sync cursor. Its
	// first sync also has to apply definition tombstones.
	readThrough := k.clientEnv(t)
	mustRun(t, readThrough, ExitOK, "type", "get", "note")
	mustRun(t, readThrough, ExitOK, "key", "get", "mitre.attack_id")
	if err := k.store.DeleteType(ctx, "note", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := k.store.DeleteKey(ctx, "mitre.attack_id", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	delta := syncRecord(t, mustRun(t, te, ExitOK, "sync").stdout)
	if delta["cursor"].(float64) <= before["cursor"].(float64) {
		t.Fatalf("definition deletions did not advance cursor: %v -> %v", before, delta)
	}
	mustRun(t, readThrough, ExitOK, "sync")
	for _, env := range []*testEnv{te, readThrough} {
		mustRun(t, env, ExitProblems, "--offline", "type", "get", "note")
		mustRun(t, env, ExitProblems, "--offline", "key", "get", "mitre.attack_id")
		if got := mustRun(t, env, ExitOK, "__completeNoDesc", "type", "get", "no").stdout; strings.Contains(got, "note") {
			t.Fatalf("completion offered deleted type: %q", got)
		}
	}
	if _, err := k.store.PutType(ctx, note, "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.store.PutKey(ctx, key, "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	mustRun(t, te, ExitOK, "sync")
	mustRun(t, te, ExitOK, "--offline", "type", "get", "note")
	mustRun(t, te, ExitOK, "--offline", "key", "get", "mitre.attack_id")
}

func TestSyncWarnsForOlderServer(t *testing.T) {
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/info":
			_, _ = w.Write([]byte(`{"kind":"kb-server-info","schema_version":1,"name":"knowledgebase","version":"0.0.9","api":1,"cursor":1,"capabilities":["sync"]}`))
		case "/api/v1/sync":
			_, _ = w.Write([]byte(`{"cursor":1,"more":false,"types":[],"keys":[],"entries":[],"deleted":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer old.Close()
	te := newTestEnv(t)
	te.writeFile(filepath.Join(te.configDir(), "config.yaml"), "server:\n  url: "+old.URL+"\n", 0o600)
	te.writeFile(filepath.Join(te.configDir(), "token"), "kb_abcdefgh_secret\n", 0o600)
	r := mustRun(t, te, ExitOK, "sync", "--quiet")
	if r.stdout != "" || !strings.Contains(r.stderr, "does not report type or key deletions") || !strings.Contains(r.stderr, "knowledgebase sync --full") {
		t.Fatalf("old-server warning = stdout %q, stderr %q", r.stdout, r.stderr)
	}
}

func TestMigratedCacheRequiresFullSync(t *testing.T) {
	k := newKBServer(t)
	te := k.clientEnv(t)
	mustRun(t, te, ExitOK, "sync")
	addPending(t, te.cachePath())
	if err := k.store.DeleteType(context.Background(), "note", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := k.store.DeleteKey(context.Background(), "mitre.attack_id", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	serverCursor, err := k.store.Cursor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", te.cachePath())
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an older client advancing past deletion fields it ignored.
	if _, err := db.Exec("UPDATE meta SET value = ? WHERE key = 'cursor'", strconv.FormatInt(serverCursor, 10)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DROP TABLE definition_tombstones"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if r := mustRun(t, te, ExitFailed, "sync"); !strings.Contains(r.stderr, "knowledgebase sync --full") {
		t.Fatalf("migration hint = %q", r.stderr)
	}
	mustRun(t, te, ExitOK, "sync", "--full")
	mustRun(t, te, ExitOK, "sync")
	mustRun(t, te, ExitProblems, "--offline", "type", "get", "note")
	mustRun(t, te, ExitProblems, "--offline", "key", "get", "mitre.attack_id")
	if pending := mustRun(t, te, ExitOK, "cache", "verify"); !strings.Contains(pending.stdout, `"pending_changes":1`) {
		t.Fatalf("full sync lost pending change: %s", pending.stdout)
	}
}

// TestReadThroughKeepsOnlineReads: an online read writes through, so the
// same read offline finds it, though no sync ran.
func TestReadThroughKeepsOnlineReads(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	online := mustRun(t, te, ExitOK, "entry", "get", "smb-signing-disabled")
	offline := mustRun(t, te, ExitOK, "--offline", "entry", "get", "smb-signing-disabled")
	if online.stdout != offline.stdout {
		t.Fatalf("read-through differs:\n%s\n%s", online.stdout, offline.stdout)
	}
	if !strings.Contains(offline.stderr, "warning: the cache was never synced") {
		t.Fatalf("offline stderr = %q", offline.stderr)
	}
	mustRun(t, te, ExitOK, "type", "get", "command")
	mustRun(t, te, ExitOK, "--offline", "type", "get", "command")
	r := mustRun(t, te, ExitProblems, "--offline", "type", "get", "note")
	if !strings.Contains(r.stdout, `"rule":"not-synced"`) || !strings.Contains(r.stderr, "run knowledgebase sync") {
		t.Fatalf("an unsynced type = %+v", r)
	}
	// History is kept from online reads only.
	r = mustRun(t, te, ExitProblems, "--offline", "entry", "history", "reflected-xss")
	if !strings.Contains(r.stdout, `"rule":"not-synced"`) {
		t.Fatalf("unread history = %+v", r)
	}
	history := mustRun(t, te, ExitOK, "entry", "history", "reflected-xss")
	if recs := records(t, history.stdout); len(recs) != 1 || recs[0]["kind"] != "kb-revision" || recs[0]["entry_id"] != entryID(1) {
		t.Fatalf("history = %v", recs)
	}
	if again := mustRun(t, te, ExitOK, "--offline", "entry", "history", entryID(1)); again.stdout != history.stdout {
		t.Fatalf("offline history = %s", again.stdout)
	}
	mustRun(t, te, ExitProblems, "entry", "history", "no-such-entry")
	mustRun(t, te, ExitUsage, "entry", "history")
	mustRun(t, te, ExitUsage, "entry", "history", "a", "--limit", "501")
}

func TestEntryGetProblemsAndUsage(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	r := mustRun(t, te, ExitProblems, "entry", "get", "nope", "reflected-xss", "reflected-xss", entryID(1))
	recs := records(t, r.stdout)
	if len(recs) != 2 || recs[0]["slug"] != "reflected-xss" || recs[1]["kind"] != "problem" ||
		recs[1]["rule"] != "exists" || recs[1]["path"] != k.url || recs[1]["message"] != "no entry nope" {
		t.Fatalf("unknown and repeated names = %v", recs)
	}
	for _, args := range [][]string{
		{"entry", "get", "reflected-xss", "--type", "command"},
		{"entry", "get", "--sort", "rank"},
		{"entry", "get", "--key", "cve"},
		{"entry", "get", "--key", "=x"},
		{"entry", "get", "--limit", "0"},
		{"entry", "get", "--all-tags"},
	} {
		if r := te.run(args...); r.code != ExitUsage || !strings.Contains(r.stderr, "usage: knowledgebase entry get") {
			t.Errorf("%v = %+v", args, r)
		}
	}
	// Pages are followed: a small page size still yields every entry, and
	// --limit stops early.
	old := maxPage
	maxPage = 2
	defer func() { maxPage = old }()
	if recs := records(t, mustRun(t, te, ExitOK, "entry", "get").stdout); len(recs) != 5 {
		t.Fatalf("paged read = %d entries", len(recs))
	}
	if recs := records(t, mustRun(t, te, ExitOK, "entry", "get", "--limit", "3", "--key", "nessus.plugin_id=57608", "--key", "nessus.plugin_id=104743").stdout); len(recs) != 2 {
		t.Fatalf("paged key filter = %d entries", len(recs))
	}
	// An emit the type lacks is a render problem; the others still come out.
	r = mustRun(t, te, ExitProblems, "entry", "get", "--emit", "finding", "reflected-xss", "git-branch-show")
	recs = records(t, r.stdout)
	if len(recs) != 2 || recs[0]["kind"] != "finding" || recs[1]["rule"] != "render" {
		t.Fatalf("emit across types = %v", recs)
	}
	// defaults.emit chooses the emit when --emit is not given.
	te.writeFile(filepath.Join(te.configDir(), "config.yaml"), "server:\n  url: "+k.url+"\ndefaults:\n  emit: finding\n", 0o600)
	if recs := records(t, mustRun(t, te, ExitOK, "entry", "get", "reflected-xss").stdout); recs[0]["kind"] != "finding" {
		t.Fatalf("defaults.emit = %v", recs)
	}
}

func TestServerDownAndOfflineWithoutCache(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	r := mustRun(t, te, ExitFailed, "--offline", "entry", "get")
	if !strings.Contains(r.stderr, "no cache at") || !strings.Contains(r.stderr, "run knowledgebase sync first") {
		t.Fatalf("offline with no cache = %q", r.stderr)
	}
	if _, err := os.Stat(te.cachePath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an offline read made a cache")
	}
	mustRun(t, te, ExitOK, "sync")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := "http://" + ln.Addr().String()
	ln.Close()
	// Down: exit 3 with a hint, never a quiet fall back to the cache.
	r = mustRun(t, te, ExitFailed, "--server", down, "entry", "get")
	if r.stdout != "" || !strings.Contains(r.stderr, "cannot reach "+down) || !strings.Contains(r.stderr, "--offline") {
		t.Fatalf("down = %+v", r)
	}
	for _, args := range [][]string{{"log"}, {"sync"}, {"server", "info"}, {"server", "login"}} {
		r := mustRun(t, te, ExitFailed, append([]string{"--offline"}, args...)...)
		if !strings.Contains(r.stderr, "--offline") {
			t.Errorf("%v --offline = %q", args, r.stderr)
		}
	}
	// A server error is exit 3 too.
	k.failWith(func(*http.Request) bool { return true })
	mustRun(t, te, ExitFailed, "entry", "get")
	k.failWith(nil)
}

func TestForeignCacheIsRefusedUntilCleared(t *testing.T) {
	a, b := newKBServer(t), newKBServer(t)
	a.add(fixtureEntries()...)
	b.add(fixtureEntries()[:1]...)
	te := a.clientEnv(t)
	mustRun(t, te, ExitOK, "sync")
	// The same cache with server B: sync and offline reads refuse; online
	// reads work but are not cached.
	te.vars["KNOWLEDGEBASE_URL"] = b.url
	te.vars["KNOWLEDGEBASE_TOKEN"] = b.client
	for _, args := range [][]string{{"sync"}, {"--offline", "entry", "get"}} {
		r := mustRun(t, te, ExitFailed, args...)
		if !strings.Contains(r.stderr, "holds "+a.url+", not "+b.url) || !strings.Contains(r.stderr, "knowledgebase cache clear") {
			t.Fatalf("%v = %q", args, r.stderr)
		}
	}
	r := mustRun(t, te, ExitOK, "entry", "get")
	if len(records(t, r.stdout)) != 1 || !strings.Contains(r.stderr, "warning: not caching this read") {
		t.Fatalf("online read with a foreign cache = %+v", r)
	}
	mustRun(t, te, ExitProblems, "--strict", "entry", "get")
	// Cleared, the cache takes the new server.
	mustRun(t, te, ExitOK, "cache", "clear")
	mustRun(t, te, ExitOK, "sync")
	if r := mustRun(t, te, ExitOK, "--offline", "entry", "get"); len(records(t, r.stdout)) != 1 {
		t.Fatalf("after clear = %s", r.stdout)
	}
}

// addPending puts one of the client's changes in a cache, as step 11's
// proposals will.
func addPending(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO pending_changes (id, status, updated_at, data) VALUES ('chg_01jd0000000000000000000001', 'pending', '2026-11-29T12:00:00Z', '{}')`); err != nil {
		t.Fatal(err)
	}
}

func TestCacheClearKeepsPendingChanges(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	if r := mustRun(t, te, ExitOK, "cache", "clear"); !strings.Contains(r.stderr, "no cache at") {
		t.Fatalf("clear with no cache = %+v", r)
	}
	mustRun(t, te, ExitOK, "sync")
	addPending(t, te.cachePath())
	r := mustRun(t, te, ExitUsage, "cache", "clear")
	if !strings.Contains(r.stderr, "1 local change: pass --yes") {
		t.Fatalf("clear with pending, no terminal = %q", r.stderr)
	}
	// On a terminal it asks; no keeps everything.
	te.env.StdinTTY, te.env.StderrTTY = true, true
	te.stdin = strings.NewReader("n\n")
	if r := mustRun(t, te, ExitProblems, "cache", "clear"); !strings.Contains(r.stderr, "[y/N]") {
		t.Fatalf("declined = %q", r.stderr)
	}
	if r := mustRun(t, te, ExitOK, "--offline", "entry", "get"); len(records(t, r.stdout)) != 5 {
		t.Fatal("a declined clear removed entries")
	}
	te.stdin = strings.NewReader("y\n")
	r = mustRun(t, te, ExitOK, "cache", "clear")
	if !strings.Contains(r.stderr, "cleared 5 entries, 4 types, 6 key definitions and 0 revisions; deleted 1 local change") {
		t.Fatalf("confirmed clear = %q", r.stderr)
	}
	rec := records(t, r.stdout)[0]
	if rec["kind"] != "kb-cache" || rec["entries"].(float64) != 0 || rec["pending_changes"].(float64) != 0 || rec["server_url"] != nil {
		t.Fatalf("cleared cache = %v", rec)
	}
	te.env.StdinTTY, te.env.StderrTTY = false, false
	mustRun(t, te, ExitOK, "sync")
	addPending(t, te.cachePath())
	if r := mustRun(t, te, ExitOK, "cache", "clear", "--yes"); !strings.Contains(r.stderr, "deleted 1 local change") {
		t.Fatalf("clear --yes = %q", r.stderr)
	}
	// A full sync keeps pending changes.
	mustRun(t, te, ExitOK, "sync")
	addPending(t, te.cachePath())
	mustRun(t, te, ExitOK, "sync", "--full")
	r = mustRun(t, te, ExitOK, "cache", "verify")
	if rec := records(t, r.stdout)[0]; rec["pending_changes"].(float64) != 1 || rec["entries"].(float64) != 5 || rec["integrity"] != "ok" {
		t.Fatalf("after a full sync = %v", rec)
	}
	if r := mustRun(t, te, ExitOK, "status"); records(t, r.stdout)[0]["pending_changes"].(float64) != 1 {
		t.Fatalf("status pending = %s", r.stdout)
	}
}

func TestCorruptCacheIsRebuilt(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	if r := mustRun(t, te, ExitOK, "cache", "verify"); !strings.Contains(r.stderr, "no cache at") || r.stdout != "" {
		t.Fatalf("verify with no cache = %+v", r)
	}
	mustRun(t, te, ExitOK, "sync")
	te.writeFile(te.cachePath(), strings.Repeat("not a cache ", 500), 0o600)
	r := mustRun(t, te, ExitProblems, "cache", "verify")
	if !strings.Contains(r.stdout, `"rule":"cache"`) || !strings.Contains(r.stderr, "knowledgebase sync --full") {
		t.Fatalf("verify a corrupt cache = %+v", r)
	}
	for _, args := range [][]string{{"sync"}, {"--offline", "entry", "get"}, {"cache", "clear"}} {
		if r := mustRun(t, te, ExitFailed, args...); !strings.Contains(r.stderr, "run knowledgebase sync --full to rebuild it") {
			t.Errorf("%v on a corrupt cache = %q", args, r.stderr)
		}
	}
	// An online read still works: the cache is only a warning.
	if r := mustRun(t, te, ExitOK, "entry", "get"); !strings.Contains(r.stderr, "warning: not caching") {
		t.Fatalf("online read beside a corrupt cache = %q", r.stderr)
	}
	r = mustRun(t, te, ExitOK, "sync", "--full")
	if !strings.Contains(r.stderr, "the cache was damaged") || !strings.Contains(r.stderr, ".corrupt-20261129T120000Z") {
		t.Fatalf("rebuild = %q", r.stderr)
	}
	if _, err := os.Stat(te.cachePath() + ".corrupt-20261129T120000Z"); err != nil {
		t.Fatal("the damaged cache was not kept")
	}
	if r := mustRun(t, te, ExitOK, "cache", "verify"); records(t, r.stdout)[0]["entries"].(float64) != 5 {
		t.Fatalf("rebuilt cache = %s", r.stdout)
	}
	info, err := os.Stat(te.cachePath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("rebuilt cache mode = %v %v", info.Mode().Perm(), err)
	}
}

func TestLogFilters(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	k.update(entryID(1), func(e *domain.Entry) { e.Summary = "Changed." })
	te := k.clientEnv(t)
	// The test world's clock is 2026-11-29T12:00:00Z; the changes were made
	// at 12:01 to 12:06 the day before.
	count := func(args ...string) int {
		t.Helper()
		return len(records(t, mustRun(t, te, ExitOK, append([]string{"log"}, args...)...).stdout))
	}
	newest := records(t, mustRun(t, te, ExitOK, "log", "--limit", "1").stdout)[0]["sequence"].(float64)
	for _, tc := range []struct {
		args []string
		want int
	}{
		{nil, 6},
		{[]string{"--limit", "2"}, 2},
		{[]string{"--since", strconv.Itoa(int(newest))}, 1},
		{[]string{"--since", strconv.Itoa(int(newest) - 1)}, 2},
		{[]string{"--since", "2026-11-28T12:05:00Z"}, 2},
		{[]string{"--since", "23h55m"}, 2},
		{[]string{"--since", "1d"}, 6},
		{[]string{"--since", "2026-11-29"}, 0},
		{[]string{"--until", "2026-11-28T12:02:00Z"}, 2},
		{[]string{"--entry", "reflected-xss"}, 2},
		{[]string{"--entry", entryID(4)}, 1},
		{[]string{"--type", "command"}, 2},
		{[]string{"--type", "command", "--since", "2w"}, 2},
	} {
		if got := count(tc.args...); got != tc.want {
			t.Errorf("log %v = %d rows, want %d", tc.args, got, tc.want)
		}
	}
	recs := records(t, mustRun(t, te, ExitOK, "log", "--limit", "1").stdout)
	if recs[0]["kind"] != "kb-log" || recs[0]["action"] != "set" || recs[0]["slug"] != "reflected-xss" {
		t.Fatalf("newest log row = %v", recs[0])
	}
	for _, args := range [][]string{{"--since", "soon"}, {"--until", "12"}, {"--limit", "1001"}, {"--since", "-1"}, {"extra"}} {
		mustRun(t, te, ExitUsage, append([]string{"log"}, args...)...)
	}
}

func TestStatus(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	rec := records(t, mustRun(t, te, ExitOK, "status").stdout)[0]
	if rec["reachable"] != true || rec["cursor"].(float64) != 0 || rec["last_sync"] != nil || rec["server_url"] != k.url {
		t.Fatalf("status before sync = %v", rec)
	}
	if _, err := os.Stat(te.cachePath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("status made a cache")
	}
	mustRun(t, te, ExitOK, "sync")
	rec = records(t, mustRun(t, te, ExitOK, "status").stdout)[0]
	if rec["cursor"].(float64) == 0 || rec["last_sync"] != "2026-11-29T12:00:00Z" || rec["api"].(float64) != 1 {
		t.Fatalf("status after sync = %v", rec)
	}
	rec = records(t, mustRun(t, te, ExitOK, "--offline", "status").stdout)[0]
	if rec["reachable"] != false || rec["error"] != "not asked: --offline" {
		t.Fatalf("offline status = %v", rec)
	}
	k.http.Close()
	r := mustRun(t, te, ExitFailed, "status")
	if rec := records(t, r.stdout)[0]; rec["reachable"] != false || !strings.Contains(rec["error"].(string), "cannot reach") {
		t.Fatalf("status with the server down = %+v", r)
	}
}

// TestLoginLogout: login checks the server and the token before it writes
// anything, writes the token 0600 and never shows it; logout needs a
// confirmation and removes the token.
func TestLoginLogout(t *testing.T) {
	k := newKBServer(t)
	te := newTestEnv(t)
	settings := filepath.Join(te.configDir(), "config.yaml")
	tokenPath := filepath.Join(te.configDir(), "token")
	mustRun(t, te, ExitUsage, "server", "login")
	mustRun(t, te, ExitUsage, "server", "login", "--url", k.url)          // no terminal, no file
	mustRun(t, te, ExitUsage, "server", "login", "--url", "ftp://x.test") // a bad URL

	// A token file others can read is refused before anything is written.
	loose := te.writeFile(filepath.Join(te.vars["HOME"], "loose-token"), k.client, 0o644)
	r := mustRun(t, te, ExitFailed, "server", "login", "--url", k.url, "--token-file", loose)
	if !strings.Contains(r.stderr, "chmod 600") {
		t.Fatalf("loose token file = %q", r.stderr)
	}
	// A wrong token is the server's auth problem, and nothing is written.
	wrong := te.writeFile(filepath.Join(te.vars["HOME"], "wrong-token"), "kb_"+strings.Repeat("w", 8)+"_"+strings.Repeat("z", 43), 0o600)
	r = mustRun(t, te, ExitProblems, "server", "login", "--url", k.url, "--token-file", wrong)
	if !strings.Contains(r.stdout, `"rule":"auth"`) || strings.Contains(r.stderr, "log in again") {
		t.Fatalf("wrong token = %+v", r)
	}
	if _, err := os.Stat(settings); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a failed login wrote the settings")
	}

	// From a file: the settings name it; the token is not copied.
	own := te.writeFile(filepath.Join(te.vars["HOME"], "knowledgebase-token"), k.client+"\n", 0o600)
	r = mustRun(t, te, ExitOK, "server", "login", "--url", k.url+"/", "--token-file", own)
	rec := records(t, r.stdout)[0]
	auth, _ := rec["auth"].(map[string]any)
	if rec["kind"] != "kb-server-info" || rec["server_url"] != k.url || auth["name"] != "laptop" || auth["role"] != "client" {
		t.Fatalf("login record = %v", rec)
	}
	data, _ := os.ReadFile(settings)
	if !strings.Contains(string(data), "url: "+k.url) || !strings.Contains(string(data), "token_file: "+own) {
		t.Fatalf("settings after login = %s", data)
	}
	if _, err := os.Stat(tokenPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("login copied a token file")
	}
	mustRun(t, te, ExitOK, "entry", "get")
	// Logout off a terminal needs --yes; it removes the reference and
	// leaves the user's own file, saying so.
	mustRun(t, te, ExitUsage, "server", "logout")
	r = mustRun(t, te, ExitOK, "server", "logout", "--yes")
	if !strings.Contains(r.stderr, own+" still holds a token") {
		t.Fatalf("logout = %q", r.stderr)
	}
	if data, _ := os.ReadFile(settings); strings.Contains(string(data), "token_file") || !strings.Contains(string(data), "url: "+k.url) {
		t.Fatalf("settings after logout = %s", data)
	}
	if r := mustRun(t, te, ExitFailed, "entry", "get"); !strings.Contains(r.stderr, "no token") {
		t.Fatalf("read after logout = %q", r.stderr)
	}

	// From the terminal: the token is asked for without echo and written
	// 0600 to the token file.
	te.env.StdinTTY = true
	asked := 0
	te.env.ReadSecret = func(prompt string) (string, error) {
		asked++
		if prompt != "token: " {
			t.Errorf("prompt = %q", prompt)
		}
		return k.client + "\n", nil
	}
	r = mustRun(t, te, ExitOK, "server", "login")
	if asked != 1 {
		t.Fatalf("asked %d times", asked)
	}
	info, err := os.Stat(tokenPath)
	data, _ = os.ReadFile(tokenPath)
	if err != nil || info.Mode().Perm() != 0o600 || strings.TrimSpace(string(data)) != k.client {
		t.Fatalf("token file = %v %v", info, err)
	}
	if strings.Contains(r.stdout+r.stderr, k.client) {
		t.Fatal("login printed the token")
	}
	// On a terminal logout asks.
	te.env.StderrTTY = true
	te.stdin = strings.NewReader("n\n")
	mustRun(t, te, ExitProblems, "server", "logout")
	te.stdin = strings.NewReader("yes\n")
	mustRun(t, te, ExitOK, "server", "logout")
	if _, err := os.Stat(tokenPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("logout left the token file")
	}
	if r := mustRun(t, te, ExitOK, "server", "logout"); !strings.Contains(r.stderr, "not logged in") {
		t.Fatalf("second logout = %q", r.stderr)
	}
}

func TestAuthAndScopeProblems(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	te.vars["KNOWLEDGEBASE_TOKEN"] = "kb_" + strings.Repeat("x", 8) + "_" + strings.Repeat("y", 43)
	r := mustRun(t, te, ExitProblems, "entry", "get")
	recs := records(t, r.stdout)
	if len(recs) != 1 || recs[0]["rule"] != "auth" || recs[0]["path"] != k.url || !strings.Contains(r.stderr, "log in again with knowledgebase server login") {
		t.Fatalf("401 = %+v", r)
	}
	if strings.Contains(r.stdout+r.stderr, te.vars["KNOWLEDGEBASE_TOKEN"]) {
		t.Fatal("a 401 printed the token")
	}
	// A token without the read scope.
	reviewer, _, err := k.store.CreateToken(t.Context(), "reviewer", "custom", []string{store.ScopeReview}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	te.vars["KNOWLEDGEBASE_TOKEN"] = reviewer
	r = mustRun(t, te, ExitProblems, "entry", "get")
	if recs := records(t, r.stdout); len(recs) != 1 || recs[0]["rule"] != "permission" || !strings.Contains(recs[0]["message"].(string), "scope") {
		t.Fatalf("403 = %+v", r)
	}
	// server info shows the server without a token, and who is logged in
	// with one.
	delete(te.vars, "KNOWLEDGEBASE_TOKEN")
	r = mustRun(t, te, ExitOK, "server", "info")
	rec := records(t, r.stdout)[0]
	if counts, _ := rec["counts"].(map[string]any); counts["entries"].(float64) != 5 || counts["types"].(float64) != 4 {
		t.Fatalf("server info = %v", rec)
	}
	os.Remove(filepath.Join(te.configDir(), "token"))
	r = mustRun(t, te, ExitOK, "server", "info")
	if rec := records(t, r.stdout)[0]; rec["auth"] != nil || !strings.Contains(r.stderr, "not logged in") {
		t.Fatalf("server info without a token = %+v", r)
	}
}

// TestCompletionFromTheCache: candidates come from the cache, read-only;
// with no cache there are none, and completion makes no cache.
func TestCompletionFromTheCache(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	words := func(args ...string) string {
		t.Helper()
		r := mustRun(t, te, ExitOK, append([]string{"__completeNoDesc"}, args...)...)
		lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
		return strings.Join(lines[:len(lines)-1], ",")
	}
	if got := words("entry", "get", ""); got != "" {
		t.Fatalf("candidates with no cache = %q", got)
	}
	if _, err := os.Stat(te.cachePath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("completion made a cache")
	}
	mustRun(t, te, ExitOK, "sync")
	for args, want := range map[string]string{
		"entry get ":        "git-branch-show,git-log-graph,reflected-xss,smb-signing-disabled,tls-weak-protocols",
		"entry get git-":    "git-branch-show,git-log-graph",
		"entry get kb_01jd": strings.Join([]string{entryID(1), entryID(2), entryID(3), entryID(4), entryID(5)}, ","),
		"entry get --type ": "command,note,report-finding,report-page",
		"entry get --tag w": "web,windows",
		"entry get --emit ": "finding,kb-entry,page,table",
		"log --type rep":    "report-finding,report-page",
		"entry history smb": "smb-signing-disabled",
		"type get ":         "command,note,report-finding,report-page",
	} {
		parts := strings.Split(args, " ")
		if got := words(parts...); got != want {
			t.Errorf("complete %q = %q, want %q", args, got, want)
		}
	}
}

// TestNoTokenInTheCache: what the cache keeps is entries and types, never
// the token that read them.
func TestNoTokenInTheCache(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	for _, args := range [][]string{{"sync"}, {"entry", "get"}, {"entry", "history", "reflected-xss"}, {"type", "get"}, {"key", "get"}, {"server", "info"}, {"status"}} {
		r := mustRun(t, te, ExitOK, args...)
		if strings.Contains(r.stdout+r.stderr, k.client) {
			t.Fatalf("%v printed the token", args)
		}
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		data, err := os.ReadFile(te.cachePath() + suffix)
		if err != nil {
			continue
		}
		if strings.Contains(string(data), k.client) || tokenRE.Match(data) {
			t.Fatalf("the cache%s holds a token", suffix)
		}
	}
}
