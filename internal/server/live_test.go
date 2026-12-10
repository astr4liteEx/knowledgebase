package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/live"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

var fastLive = liveTiming{
	heartbeat: time.Hour,
	interval:  5 * time.Millisecond,
	write:     2 * time.Second,
	retry:     100 * time.Millisecond,
}

// liveTestServer serves a test server's handler on a real listener, which
// streaming needs, with fast stream timings.
func liveTestServer(t *testing.T) (*testServer, *httptest.Server) {
	t.Helper()
	ts := newTestServer(t)
	ts.server.liveTiming = fastLive
	srv := httptest.NewServer(ts.server.Handler())
	t.Cleanup(func() {
		ts.server.Close()
		srv.Close()
	})
	return ts, srv
}

type sseEvent struct{ name, id, data string }

type liveConn struct {
	t      *testing.T
	events chan sseEvent
	cancel context.CancelFunc
	body   interface{ Close() error }
}

func bearer(token string) http.Header {
	return http.Header{"Authorization": {"Bearer " + token}}
}

func cookies(cs ...*http.Cookie) http.Header {
	var parts []string
	for _, c := range cs {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return http.Header{"Cookie": {strings.Join(parts, "; ")}}
}

// dialLive opens a stream. A response other than 200 is returned with a nil
// connection.
func dialLive(t *testing.T, rawURL string, header http.Header) (*liveConn, *http.Response) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "text/event-stream")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		cancel()
		resp.Body.Close()
		return nil, resp
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("stream content type = %q", ct)
	}
	c := &liveConn{t: t, events: make(chan sseEvent, 256), cancel: cancel, body: resp.Body}
	go func() {
		defer close(c.events)
		reader := bufio.NewReader(resp.Body)
		var ev sseEvent
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSuffix(line, "\n")
			switch {
			case line == "":
				if ev.name != "" {
					c.events <- ev
				}
				ev = sseEvent{}
			case strings.HasPrefix(line, ":"):
				c.events <- sseEvent{name: "comment", data: strings.TrimSpace(line[1:])}
			case strings.HasPrefix(line, "retry: "):
				c.events <- sseEvent{name: "retry", data: line[len("retry: "):]}
			case strings.HasPrefix(line, "event: "):
				ev.name = line[len("event: "):]
			case strings.HasPrefix(line, "id: "):
				ev.id = line[len("id: "):]
			case strings.HasPrefix(line, "data: "):
				ev.data = line[len("data: "):]
			}
		}
	}()
	t.Cleanup(c.close)
	return c, resp
}

func (c *liveConn) close() {
	c.cancel()
	_ = c.body.Close()
}

// next returns the next event that is not a heartbeat or the retry line, or
// false when the stream has ended.
func (c *liveConn) next(within time.Duration) (sseEvent, bool) {
	c.t.Helper()
	deadline := time.After(within)
	for {
		select {
		case ev, ok := <-c.events:
			if !ok {
				return sseEvent{}, false
			}
			if ev.name == "comment" || ev.name == "retry" {
				continue
			}
			return ev, true
		case <-deadline:
			c.t.Fatalf("no live event within %s", within)
			return sseEvent{}, false
		}
	}
}

func (c *liveConn) expect(name string) sseEvent {
	c.t.Helper()
	ev, ok := c.next(5 * time.Second)
	if !ok {
		c.t.Fatalf("stream ended, want %s", name)
	}
	if ev.name != name {
		c.t.Fatalf("event %s %s, want %s", ev.name, ev.data, name)
	}
	return ev
}

// connected reads the start of a stream opened without a position.
func (c *liveConn) connected() sseEvent {
	c.t.Helper()
	c.expect("reset")
	return c.expect("ready")
}

// untilReady returns the names of the events before ready.
func (c *liveConn) untilReady() []string {
	c.t.Helper()
	var seen []string
	for {
		ev, ok := c.next(5 * time.Second)
		if !ok {
			c.t.Fatalf("stream ended before ready, after %v", seen)
		}
		if ev.name == "ready" {
			return seen
		}
		seen = append(seen, ev.name)
	}
}

// quiet asserts that no event but heartbeats arrives for d.
func (c *liveConn) quiet(d time.Duration) {
	c.t.Helper()
	deadline := time.After(d)
	for {
		select {
		case ev, ok := <-c.events:
			if !ok {
				c.t.Fatal("stream ended while it should stay open")
			}
			if ev.name != "comment" && ev.name != "retry" {
				c.t.Fatalf("unexpected event %s %s", ev.name, ev.data)
			}
		case <-deadline:
			return
		}
	}
}

func (c *liveConn) ended() {
	c.t.Helper()
	if ev, ok := c.next(5 * time.Second); ok {
		c.t.Fatalf("stream still open: %s %s", ev.name, ev.data)
	}
}

func syncCursor(t *testing.T, ev sseEvent) int64 {
	t.Helper()
	var body struct{ Cursor int64 }
	if err := json.Unmarshal([]byte(ev.data), &body); err != nil || body.Cursor <= 0 {
		t.Fatalf("sync data %q: %v", ev.data, err)
	}
	return body.Cursor
}

func changeID(t *testing.T, ev sseEvent) string {
	t.Helper()
	var body struct{ ID string }
	if err := json.Unmarshal([]byte(ev.data), &body); err != nil {
		t.Fatalf("change data %q: %v", ev.data, err)
	}
	return body.ID
}

func tokenID(t *testing.T, ts *testServer, plain string) string {
	t.Helper()
	token, err := ts.store.AuthenticateToken(context.Background(), plain)
	if err != nil {
		t.Fatal(err)
	}
	return token.ID
}

func proposeNote(t *testing.T, ts *testServer, id, entryID, slug string, author domain.Author) {
	t.Helper()
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: entryID, Type: "note", Slug: slug, Title: "Note " + slug,
		Content: map[string]any{"body": "Body."},
	}
	if _, err := ts.server.changes.Create(context.Background(), change.CreateRequest{
		ID: id, Message: "add " + slug,
		Ops: []change.InputOp{{Op: domain.OpAdd, EntryID: entryID, Entry: entry}},
	}, author); err != nil {
		t.Fatal(err)
	}
}

func TestLiveStreamSendsOnlyCommittedInvalidations(t *testing.T) {
	ts, srv := liveTestServer(t)
	conn, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client))
	if ready := conn.connected(); ready.id == "" {
		t.Fatal("ready has no position")
	}
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fa1", "first", "First", "1")
	cursor, err := ts.store.Cursor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := syncCursor(t, conn.expect("sync")); got != cursor {
		t.Fatalf("sync cursor = %d, want %d", got, cursor)
	}

	// A refused write rolls back and sends nothing.
	stored, err := ts.store.Entry(context.Background(), "kb_01arz3ndektsv4rrffq69g5fa1")
	if err != nil {
		t.Fatal(err)
	}
	edited := *stored
	edited.Title = "Edited"
	stale := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: "chg_01arz3ndektsv4rrffq69g5fa9", Author: domain.Author{ID: "tok_test", Name: "tester"},
		Message: "stale", Status: domain.ChangePending,
		Ops: []domain.Op{{Op: domain.OpSet, EntryID: stored.ID, BaseRev: "rev_not_current", Before: stored, After: &edited}},
	}
	if _, err := ts.store.Apply(context.Background(), stale, store.ApplyOptions{}); err == nil {
		t.Fatal("a stale change applied")
	}
	conn.quiet(100 * time.Millisecond)
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fa2", "second", "Second", "2")
	if got := syncCursor(t, conn.expect("sync")); got != cursor+1 {
		t.Fatalf("cursor after the refused write = %d, want %d", got, cursor+1)
	}
}

func TestLiveStreamInvalidatesDefinitionDeletions(t *testing.T) {
	ts, srv := liveTestServer(t)
	conn, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client))
	conn.connected()
	before, err := ts.store.Cursor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.store.DeleteType(context.Background(), "note", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if got := syncCursor(t, conn.expect("sync")); got != before+1 {
		t.Fatalf("type deletion cursor = %d, want %d", got, before+1)
	}
	if err := ts.store.DeleteKey(context.Background(), "mitre.attack_id", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if got := syncCursor(t, conn.expect("sync")); got != before+2 {
		t.Fatalf("key deletion cursor = %d, want %d", got, before+2)
	}
}

func TestLiveStreamFiltersChangesByViewer(t *testing.T) {
	ts, srv := liveTestServer(t)
	_, otherToken, err := ts.store.CreateToken(context.Background(), "other", "client", nil, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	reviewer, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.admin))
	reviewer.connected()
	client, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client))
	client.connected()

	proposeNote(t, ts, "chg_01arz3ndektsv4rrffq69g5fb1", "kb_01arz3ndektsv4rrffq69g5fb1", "others-note",
		domain.Author{ID: otherToken.ID, Name: "other"})
	if got := changeID(t, reviewer.expect("change")); got != "chg_01arz3ndektsv4rrffq69g5fb1" {
		t.Fatalf("reviewer change = %q", got)
	}
	// Another principal's unpublished proposal is not even named to a client.
	client.quiet(100 * time.Millisecond)

	proposeNote(t, ts, "chg_01arz3ndektsv4rrffq69g5fb2", "kb_01arz3ndektsv4rrffq69g5fb2", "own-note",
		domain.Author{ID: tokenID(t, ts, ts.client), Name: "client"})
	if got := changeID(t, client.expect("change")); got != "chg_01arz3ndektsv4rrffq69g5fb2" {
		t.Fatalf("client's own change = %q", got)
	}
	if got := changeID(t, reviewer.expect("change")); got != "chg_01arz3ndektsv4rrffq69g5fb2" {
		t.Fatalf("reviewer's second change = %q", got)
	}
}

func TestLiveStreamEndsWhenTheTokenIsRevoked(t *testing.T) {
	ts, srv := liveTestServer(t)
	conn, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client))
	conn.connected()
	if err := ts.store.RevokeToken(context.Background(), tokenID(t, ts, ts.client), store.Actor{}); err != nil {
		t.Fatal(err)
	}
	conn.expect("auth")
	conn.ended()
	if _, resp := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client)); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reconnect with a revoked token = %d", resp.StatusCode)
	}
}

// A stream checks the credential again before it delivers, so a revocation
// it was not told about (another process wrote it) still stops delivery.
func TestLiveStreamRechecksBeforeDelivering(t *testing.T) {
	ts, srv := liveTestServer(t)
	conn, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client))
	conn.connected()
	ts.store.OnCommit(nil)
	if err := ts.store.RevokeToken(context.Background(), tokenID(t, ts, ts.client), store.Actor{}); err != nil {
		t.Fatal(err)
	}
	ts.store.OnCommit(ts.server.committed)
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fa1", "first", "First", "1")
	conn.expect("auth")
	conn.ended()
}

func TestLiveStreamFollowsAccountAccess(t *testing.T) {
	ts, srv := liveTestServer(t)
	ctx := context.Background()
	account, err := ts.store.RegisterGitHubAccount(ctx, 900, "example-reviewer")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.store.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleReviewer, false, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	plain, _, err := ts.store.CreatePersonalToken(ctx, account.ID, "laptop",
		[]string{store.ScopeRead, store.ScopePropose, store.ScopeReview}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(plain))
	conn.connected()
	proposeNote(t, ts, "chg_01arz3ndektsv4rrffq69g5fc1", "kb_01arz3ndektsv4rrffq69g5fc1", "first-note",
		domain.Author{ID: "tok_other", Name: "other"})
	conn.expect("change")

	// A demotion takes effect on the open stream: a reset for the new
	// permissions, then nothing a viewer may not see.
	if _, err := ts.store.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleViewer, false, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	conn.expect("reset")
	proposeNote(t, ts, "chg_01arz3ndektsv4rrffq69g5fc2", "kb_01arz3ndektsv4rrffq69g5fc2", "second-note",
		domain.Author{ID: "tok_other", Name: "other"})
	conn.quiet(100 * time.Millisecond)

	if _, err := ts.store.SetAccountAccess(ctx, account.ID, store.AccountDisabled, store.RoleViewer, false, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	conn.expect("auth")
	conn.ended()
}

func TestLiveStreamLimits(t *testing.T) {
	ts, srv := liveTestServer(t)
	ts.server.live = live.NewHub(live.Limits{Streams: 2, PerPrincipal: 1})
	first, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client))
	first.connected()
	_, resp := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client))
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("second stream of one token = %d, Retry-After %q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	admin, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.admin))
	admin.connected()
	first.close()
	// The hub frees the slot once the handler sees the client go.
	deadline := time.Now().Add(5 * time.Second)
	for ts.server.live.Streams() > 1 {
		if time.Now().After(deadline) {
			t.Fatal("a closed stream kept its slot")
		}
		time.Sleep(10 * time.Millisecond)
	}
	again, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client))
	again.connected()
	// Without read, propose, review or admin there is nothing to stream.
	forceOnly, _, err := ts.store.CreateToken(context.Background(), "force", "custom", []string{store.ScopeForce}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	if _, resp := dialLive(t, srv.URL+"/api/v1/live", bearer(forceOnly)); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("force-only stream = %d", resp.StatusCode)
	}
}

func TestLiveStreamResumesOrResets(t *testing.T) {
	ts, srv := liveTestServer(t)
	conn, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client))
	position := conn.connected().id
	conn.close()
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fa1", "first", "First", "1")

	header := bearer(ts.client)
	header.Set("Last-Event-ID", position)
	resumed, _ := dialLive(t, srv.URL+"/api/v1/live", header)
	resumed.expect("sync")
	latest := resumed.expect("ready").id
	if latest == position {
		t.Fatal("ready did not advance the position")
	}
	resumed.close()

	// since= works the same for a client that cannot set headers, and
	// Last-Event-ID wins over it.
	fromQuery, _ := dialLive(t, srv.URL+"/api/v1/live?since="+url.QueryEscape(position), bearer(ts.client))
	fromQuery.expect("sync")
	fromQuery.expect("ready")
	fromQuery.close()
	header.Set("Last-Event-ID", latest)
	upToDate, _ := dialLive(t, srv.URL+"/api/v1/live?since="+url.QueryEscape(position), header)
	upToDate.expect("ready")
	upToDate.close()

	// A position from another server instance gets a reset.
	header.Set("Last-Event-ID", "000000000000-1")
	reset, _ := dialLive(t, srv.URL+"/api/v1/live", header)
	reset.connected()
}

// A stream outlives the server's read and write timeouts and keeps the
// connection busy with heartbeats.
func TestLiveStreamOutlivesServerTimeouts(t *testing.T) {
	ts := newTestServer(t)
	ts.server.liveTiming = fastLive
	ts.server.liveTiming.heartbeat = 50 * time.Millisecond
	srv := httptest.NewUnstartedServer(ts.server.Handler())
	srv.Config.ReadTimeout = 200 * time.Millisecond
	srv.Config.WriteTimeout = 200 * time.Millisecond
	srv.Start()
	t.Cleanup(func() {
		ts.server.Close()
		srv.Close()
	})
	conn, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client))
	conn.connected()
	pings := 0
	deadline := time.After(700 * time.Millisecond)
wait:
	for {
		select {
		case ev, ok := <-conn.events:
			if !ok {
				t.Fatal("the stream ended at the server's timeout")
			}
			if ev.name == "comment" && ev.data == "ping" {
				pings++
			}
		case <-deadline:
			break wait
		}
	}
	if pings < 3 {
		t.Fatalf("heartbeats in 700ms = %d", pings)
	}
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fa1", "first", "First", "1")
	conn.expect("sync")
}

func TestLiveStreamEndsOnShutdown(t *testing.T) {
	ts, srv := liveTestServer(t)
	conn, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client))
	conn.connected()
	ts.server.Close()
	conn.ended()
	if _, resp := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client)); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("stream after shutdown = %d", resp.StatusCode)
	}
}

func TestLiveStreamBackupsAreForAdmins(t *testing.T) {
	ts, srv := liveTestServer(t)
	admin, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.admin))
	admin.connected()
	client, _ := dialLive(t, srv.URL+"/api/v1/live", bearer(ts.client))
	client.connected()
	if rec := ts.call(t, "POST", "/api/v1/backups?wait=1", ts.admin, nil); rec.Code != http.StatusCreated {
		t.Fatalf("backup = %d", rec.Code)
	}
	admin.expect("backup")
	client.quiet(100 * time.Millisecond)
}

var livePositionMeta = regexp.MustCompile(`<meta name="kb-live" content="([^"]+)">`)

func TestUILiveStream(t *testing.T) {
	ts, srv := liveTestServer(t)
	if _, resp := dialLive(t, srv.URL+"/admin/live", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("UI stream without a session = %d, want 401 rather than a redirect", resp.StatusCode)
	}
	// Bearer credentials are for the API; the UI stream takes the cookie only.
	if _, resp := dialLive(t, srv.URL+"/admin/live", bearer(ts.admin)); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("UI stream with a bearer token = %d", resp.StatusCode)
	}
	session, csrf := uiLogin(t, ts, ts.admin)

	// A page takes its position before it reads, so a commit after the read
	// is replayed when its stream opens.
	page := uiCall(t, ts, "GET", "/admin/entries", session, csrf, nil, nil)
	match := livePositionMeta.FindStringSubmatch(page.Body.String())
	if page.Code != http.StatusOK || match == nil {
		t.Fatalf("entries page = %d, live position present %t", page.Code, match != nil)
	}
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fa1", "first", "First", "1")
	conn, _ := dialLive(t, srv.URL+"/admin/live?since="+url.QueryEscape(match[1]), cookies(session))
	// An applied change is both a sync and, for a reviewer, a change.
	if seen := conn.untilReady(); !slices.Contains(seen, "sync") || slices.Contains(seen, "reset") {
		t.Fatalf("replay before ready = %v", seen)
	}

	// Logging out ends the stream.
	form := url.Values{"_ui": {"1"}, "_csrf": {csrf.Value}}
	if rec := uiCall(t, ts, "POST", "/admin/logout", session, csrf, form, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("logout = %d", rec.Code)
	}
	conn.expect("auth")
	conn.ended()
}

func TestUIEntryRevision(t *testing.T) {
	ts := newTestServer(t)
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fa1", "first", "First", "1")
	entry, err := ts.store.Entry(context.Background(), "kb_01arz3ndektsv4rrffq69g5fa1")
	if err != nil {
		t.Fatal(err)
	}
	session, csrf := uiLogin(t, ts, ts.admin)
	rec := uiCall(t, ts, "GET", "/admin/entries/"+entry.ID+"/rev", session, csrf, nil, nil)
	var got map[string]string
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil ||
		got["rev"] != entry.Rev || got["status"] != "published" || got["id"] != entry.ID {
		t.Fatalf("revision = %d %s", rec.Code, rec.Body.String())
	}
	if rec := uiCall(t, ts, "GET", "/admin/entries/kb_01arz3ndektsv4rrffq69g5fzz/rev", session, csrf, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing entry revision = %d", rec.Code)
	}
}

func TestInfoAdvertisesLive(t *testing.T) {
	ts := newTestServer(t)
	info := decode[domain.ServerInfo](t, ts.call(t, "GET", "/api/v1/info", "", nil))
	if !slices.Contains(info.Capabilities, "live") {
		t.Fatalf("capabilities = %v", info.Capabilities)
	}
}
