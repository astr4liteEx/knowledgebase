package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/render"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/seed"
)

var testClock = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

type testServer struct {
	server    *Server
	store     *store.Store
	admin     string
	client    string
	dataDir   string
	backupDir string
}

func newTestServer(t testing.TB) *testServer {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	st.WithClock(func() time.Time { return testClock })
	t.Cleanup(func() { _ = st.Close() })
	for _, key := range mustKeys(t) {
		if _, err := st.PutKey(context.Background(), key, "", store.Actor{ID: "test", Name: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, typ := range mustTypes(t) {
		if _, err := st.PutType(context.Background(), typ, "", store.Actor{ID: "test", Name: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	admin, _, err := st.CreateToken(context.Background(), "admin", "admin", nil, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	client, _, err := st.CreateToken(context.Background(), "client", "client", nil, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.Listen = "127.0.0.1:0"
	cfg.Backup.Dir = filepath.Join(t.TempDir(), "backups")
	srv, err := New(cfg, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	srv.WithClock(func() time.Time { return testClock })
	// A fixed clock for check runs and changes keeps recorded times and the
	// pages that show them deterministic.
	runner := check.NewRunner(st, render.New())
	runner.Now = func() time.Time { return testClock }
	srv.WithChanges(change.NewService(st, runner).WithClock(func() time.Time { return testClock }))
	return &testServer{server: srv, store: st, admin: admin, client: client, dataDir: cfg.DataDir, backupDir: cfg.Backup.Dir}
}

func mustKeys(t testing.TB) []*domain.KeyDef {
	t.Helper()
	keys, err := seed.Keys()
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func mustTypes(t testing.TB) []*domain.Type {
	t.Helper()
	types, err := seed.Types()
	if err != nil {
		t.Fatal(err)
	}
	return types
}

func (ts *testServer) call(t *testing.T, method, path, token string, body any, mut ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, fn := range mut {
		fn(req)
	}
	rec := httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	return rec
}

func (ts *testServer) addEntry(t *testing.T, id, slug, title, keyValue string) {
	t.Helper()
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: id, Type: "report-finding", Slug: slug, Title: title,
		Content: map[string]any{
			"severity": "high", "description": title + " description.",
			"remediation": "Remediate it.",
		},
		Tags: []string{"web"},
		Keys: map[string][]string{"nessus.plugin_id": {keyValue}},
	}
	entropy := sha256.Sum256([]byte("change:" + id))
	changeID, err := domain.NewChangeIDAt(testClock, bytes.NewReader(entropy[:10]))
	if err != nil {
		t.Fatal(err)
	}
	change := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: changeID, Author: domain.Author{ID: "tok_test", Name: "tester"},
		Message: "add " + slug, Status: domain.ChangePending,
		Ops: []domain.Op{{Op: domain.OpAdd, EntryID: entry.ID, After: entry}},
	}
	if _, err := ts.store.Apply(context.Background(), change, store.ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %d: %v\n%s", rec.Code, err, rec.Body.String())
	}
	return out
}

func TestAuthMatrix(t *testing.T) {
	ts := newTestServer(t)
	if rec := ts.call(t, "GET", "/healthz", "", nil); rec.Code != 200 {
		t.Fatalf("health = %d", rec.Code)
	}
	if rec := ts.call(t, "GET", "/readyz", "", nil); rec.Code != 200 {
		t.Fatalf("ready = %d", rec.Code)
	}
	if rec := ts.call(t, "GET", "/api/v1/entries", "", nil); rec.Code != 401 {
		t.Fatalf("no token = %d", rec.Code)
	}
	if rec := ts.call(t, "GET", "/api/v1/entries", "kb_bad", nil); rec.Code != 401 {
		t.Fatalf("bad token = %d", rec.Code)
	}
	if rec := ts.call(t, "GET", "/api/v1/entries", ts.client, nil); rec.Code != 200 {
		t.Fatalf("client read = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := ts.call(t, "GET", "/api/v1/types", ts.client, nil); rec.Code != 200 {
		t.Fatalf("client types = %d", rec.Code)
	}
	if rec := ts.call(t, "POST", "/api/v1/types", ts.client, map[string]any{}); rec.Code != 403 {
		t.Fatalf("client admin = %d", rec.Code)
	}
	if rec := ts.call(t, "GET", "/api/v1/me", ts.client, nil); rec.Code != 200 {
		var me struct {
			Role   string   `json:"role"`
			Scopes []string `json:"scopes"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &me)
		if me.Role != "client" || len(me.Scopes) != 2 {
			t.Fatalf("me = %#v", me)
		}
	}
	// Revoked tokens are refused.
	revokedPlain, revokedToken, err := ts.store.CreateToken(context.Background(), "revoked", "admin", nil, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.store.RevokeToken(context.Background(), revokedToken.ID, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if rec := ts.call(t, "GET", "/api/v1/entries", revokedPlain, nil); rec.Code != 401 {
		t.Fatalf("revoked token = %d", rec.Code)
	}
	if rec := ts.call(t, "GET", "/api/v1/entries", ts.admin, nil); rec.Code != 200 {
		t.Fatalf("admin read = %d", rec.Code)
	}
}

func TestCookieAuthAndCSRF(t *testing.T) {
	ts := newTestServer(t)
	form := url.Values{"token": {ts.admin}}
	req := httptest.NewRequest("POST", "/admin/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("login = %d: %s", rec.Code, rec.Body.String())
	}
	var session, csrf *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		switch cookie.Name {
		case sessionCookie:
			session = cookie
		case csrfCookie:
			csrf = cookie
		}
	}
	if session == nil || csrf == nil {
		t.Fatalf("cookies = %#v", rec.Result().Cookies())
	}
	// No CSRF: refused.
	req = httptest.NewRequest("POST", "/admin/logout", nil)
	req.AddCookie(session)
	req.AddCookie(csrf)
	rec = httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("logout without csrf = %d", rec.Code)
	}
	// Valid header: accepted.
	req = httptest.NewRequest("POST", "/admin/logout", nil)
	req.AddCookie(session)
	req.AddCookie(csrf)
	req.Header.Set("X-CSRF-Token", csrf.Value)
	rec = httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout with csrf = %d: %s", rec.Code, rec.Body.String())
	}
	// Bearer is exempt from CSRF. A valid create body is required.
	key := domain.KeyDef{Kind: domain.KindKey, SchemaVersion: domain.SchemaVersion, Name: "example.key", Title: "Example"}
	rec = ts.call(t, "POST", "/api/v1/keys", ts.admin, map[string]any{"key": key})
	if rec.Code != 201 {
		t.Fatalf("bearer admin write = %d: %s", rec.Code, rec.Body.String())
	}
	// Bad login is a 401 and does not reveal token existence.
	req = httptest.NewRequest("POST", "/admin/login", strings.NewReader(url.Values{"token": {"kb_bad"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("bad login = %d", rec.Code)
	}
	// A client token has no browser session.
	req = httptest.NewRequest("POST", "/admin/login", strings.NewReader(url.Values{"token": {ts.client}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("client login = %d", rec.Code)
	}
}

func TestReviewerCanLogIn(t *testing.T) {
	ts := newTestServer(t)
	plain, _, err := ts.store.CreateToken(context.Background(), "reviewer", "custom", []string{store.ScopeReview}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/admin/login", strings.NewReader(url.Values{"token": {plain}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("reviewer login = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestReadEndpoints(t *testing.T) {
	ts := newTestServer(t)
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "reflected-xss", "Reflected XSS", "12345")
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5faw", "smb-signing", "SMB signing", "67890")

	rec := ts.call(t, "GET", "/api/v1/entries?type=report-finding", ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("entries = %d: %s", rec.Code, rec.Body.String())
	}
	var page struct {
		Entries []domain.Entry `json:"entries"`
		Next    *string        `json:"next"`
		Total   int            `json:"total"`
	}
	page = decode[struct {
		Entries []domain.Entry `json:"entries"`
		Next    *string        `json:"next"`
		Total   int            `json:"total"`
	}](t, rec)
	if page.Total != 2 || len(page.Entries) != 2 {
		t.Fatalf("entries page = %#v", page)
	}

	rec = ts.call(t, "GET", "/api/v1/entries?limit=1", ts.client, nil)
	page = decode[struct {
		Entries []domain.Entry `json:"entries"`
		Next    *string        `json:"next"`
		Total   int            `json:"total"`
	}](t, rec)
	if page.Next == nil || len(page.Entries) != 1 {
		t.Fatalf("first page = %#v", page)
	}
	rec = ts.call(t, "GET", "/api/v1/entries?limit=1&cursor="+url.QueryEscape(*page.Next), ts.client, nil)
	page = decode[struct {
		Entries []domain.Entry `json:"entries"`
		Next    *string        `json:"next"`
		Total   int            `json:"total"`
	}](t, rec)
	if page.Total != 2 || len(page.Entries) != 1 {
		t.Fatalf("second page = %#v", page)
	}

	rec = ts.call(t, "GET", "/api/v1/entries/reflected-xss", ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("detail = %d: %s", rec.Code, rec.Body.String())
	}
	var entry domain.Entry
	if err := json.Unmarshal(rec.Body.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.Slug != "reflected-xss" {
		t.Fatalf("detail = %#v", entry)
	}
	if rec := ts.call(t, "GET", "/api/v1/entries/nope", ts.client, nil); rec.Code != 404 {
		t.Fatalf("unknown entry = %d", rec.Code)
	}
	rec = ts.call(t, "GET", "/api/v1/entries/"+entry.ID+"/history", ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("history = %d", rec.Code)
	}
	rec = ts.call(t, "GET", "/api/v1/types", ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("types = %d", rec.Code)
	}
	rec = ts.call(t, "GET", "/api/v1/types/report-finding", ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("type = %d", rec.Code)
	}
	rec = ts.call(t, "GET", "/api/v1/types/report-finding/schema", ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("schema = %d", rec.Code)
	}
	var schema map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &schema); err != nil {
		t.Fatal(err)
	}
	if schema["$schema"] == nil {
		t.Fatalf("schema = %#v", schema)
	}
	rec = ts.call(t, "GET", "/api/v1/keys", ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("keys = %d", rec.Code)
	}
	rec = ts.call(t, "GET", "/api/v1/keys/cve", ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("key = %d", rec.Code)
	}
	rec = ts.call(t, "GET", "/api/v1/tags", ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("tags = %d", rec.Code)
	}
	rec = ts.call(t, "GET", "/api/v1/log", ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("log = %d", rec.Code)
	}
}

// TestHistoryBySlugAndLogFilters: history answers for a slug as for the ID,
// and the changelog narrows by time, entry and type.
func TestHistoryBySlugAndLogFilters(t *testing.T) {
	ts := newTestServer(t)
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "reflected-xss", "Reflected XSS", "12345")
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5faw", "stored-xss", "Stored XSS", "12346")
	byID := ts.call(t, "GET", "/api/v1/entries/kb_01arz3ndektsv4rrffq69g5fav/history", ts.client, nil)
	bySlug := ts.call(t, "GET", "/api/v1/entries/reflected-xss/history", ts.client, nil)
	if byID.Code != 200 || bySlug.Body.String() != byID.Body.String() || !strings.Contains(bySlug.Body.String(), `"rev"`) {
		t.Fatalf("history by slug = %d %s, by ID %s", bySlug.Code, bySlug.Body, byID.Body)
	}
	count := func(query string) int {
		t.Helper()
		rec := ts.call(t, "GET", "/api/v1/log?"+query, ts.client, nil)
		if rec.Code != 200 {
			t.Fatalf("log?%s = %d %s", query, rec.Code, rec.Body)
		}
		return len(decode[struct {
			Entries []domain.LogEntry `json:"entries"`
		}](t, rec).Entries)
	}
	when := testClock.Format(time.RFC3339)
	for query, want := range map[string]int{
		"":                                     2,
		"since=" + url.QueryEscape(when):       2,
		"since=2999-01-01T00:00:00Z":           0,
		"until=" + url.QueryEscape(when):       2,
		"until=2000-01-01T00:00:00%2B01:00":    0,
		"entry=stored-xss":                     1,
		"entry=kb_01arz3ndektsv4rrffq69g5fav":  1,
		"type=report-finding":                  2,
		"type=command":                         0,
		"type=report-finding&entry=stored-xss": 1,
	} {
		if got := count(query); got != want {
			t.Errorf("log?%s = %d rows, want %d", query, got, want)
		}
	}
	for _, bad := range []string{"since=yesterday", "until=12", "since=-1"} {
		if rec := ts.call(t, "GET", "/api/v1/log?"+bad, ts.client, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("log?%s = %d, want 400", bad, rec.Code)
		}
	}
}

func TestLookup(t *testing.T) {
	ts := newTestServer(t)
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "reflected-xss", "Reflected XSS", "12345")
	body := map[string]any{"key": "nessus.plugin_id", "type": "report-finding", "values": []string{"12345", "99999"}}
	rec := ts.call(t, "POST", "/api/v1/lookup", ts.client, body)
	if rec.Code != 200 {
		t.Fatalf("lookup = %d: %s", rec.Code, rec.Body.String())
	}
	response := decode[struct {
		Matches []struct {
			Value   string         `json:"value"`
			Entries []domain.Entry `json:"entries"`
		} `json:"matches"`
	}](t, rec)
	if len(response.Matches) != 2 || len(response.Matches[0].Entries) != 1 || len(response.Matches[1].Entries) != 0 {
		t.Fatalf("lookup response = %#v", response)
	}
	// Bad key value pattern.
	rec = ts.call(t, "POST", "/api/v1/lookup", ts.client, map[string]any{"key": "nessus.plugin_id", "values": []string{"abc"}})
	if rec.Code != 422 {
		t.Fatalf("bad lookup value = %d", rec.Code)
	}
	values := make([]string, 10001)
	for i := range values {
		values[i] = fmt.Sprint(i)
	}
	rec = ts.call(t, "POST", "/api/v1/lookup", ts.client, map[string]any{"key": "nessus.plugin_id", "values": values})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized lookup = %d", rec.Code)
	}
}

func TestSyncEndpoint(t *testing.T) {
	ts := newTestServer(t)
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "reflected-xss", "Reflected XSS", "12345")
	rec := ts.call(t, "GET", "/api/v1/sync", ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("sync = %d: %s", rec.Code, rec.Body.String())
	}
	batch := decode[struct {
		Cursor  int64 `json:"cursor"`
		More    bool  `json:"more"`
		Types   []any `json:"types"`
		Keys    []any `json:"keys"`
		Entries []any `json:"entries"`
	}](t, rec)
	if len(batch.Types) == 0 || len(batch.Keys) == 0 || len(batch.Entries) != 1 {
		t.Fatalf("full sync = %#v", batch)
	}
	if batch.Cursor == 0 {
		t.Fatal("sync cursor is zero")
	}
	if rec := ts.call(t, "GET", "/api/v1/sync?since="+fmt.Sprint(batch.Cursor), ts.client, nil); rec.Code != 200 {
		t.Fatalf("incremental sync = %d", rec.Code)
	}
	entry, err := ts.store.Entry(context.Background(), "kb_01arz3ndektsv4rrffq69g5fav")
	if err != nil {
		t.Fatal(err)
	}
	remove := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: "chg_01arz3ndektsv4rrffq69g5faz", Author: domain.Author{ID: "tok_test", Name: "tester"},
		Message: "remove reflected-xss", Status: domain.ChangePending,
		Ops: []domain.Op{{Op: domain.OpRemove, EntryID: entry.ID, BaseRev: entry.Rev, Before: entry}},
	}
	if _, err := ts.store.Apply(context.Background(), remove, store.ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	rec = ts.call(t, "GET", "/api/v1/sync?since="+fmt.Sprint(batch.Cursor), ts.client, nil)
	if rec.Code != 200 {
		t.Fatalf("tombstone sync = %d", rec.Code)
	}
	tombstone := decode[struct {
		Deleted []struct {
			ID  string `json:"id"`
			Seq int64  `json:"seq"`
		} `json:"deleted"`
	}](t, rec)
	if len(tombstone.Deleted) != 1 || tombstone.Deleted[0].ID != entry.ID {
		t.Fatalf("tombstone sync = %#v", tombstone)
	}
}

func TestSyncDefinitionDeletions(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	start, err := ts.store.Cursor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.store.DeleteType(ctx, "note", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := ts.store.DeleteKey(ctx, "mitre.attack_id", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	rec := ts.call(t, "GET", "/api/v1/sync?since="+fmt.Sprint(start), ts.client, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync = %d: %s", rec.Code, rec.Body.String())
	}
	batch := decode[api.SyncResponse](t, rec)
	if len(batch.DeletedTypes) != 1 || batch.DeletedTypes[0].Name != "note" || batch.DeletedTypes[0].Seq != start+1 ||
		len(batch.DeletedKeys) != 1 || batch.DeletedKeys[0].Name != "mitre.attack_id" || batch.DeletedKeys[0].Seq != start+2 {
		t.Fatalf("definition tombstones = %+v", batch)
	}
	full := decode[api.SyncResponse](t, ts.call(t, "GET", "/api/v1/sync", ts.client, nil))
	if len(full.DeletedTypes) != 1 || len(full.DeletedKeys) != 1 {
		t.Fatalf("full sync omitted definition tombstones: %+v", full)
	}
}

func TestAdminConfigEndpoints(t *testing.T) {
	ts := newTestServer(t)
	typ := domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
		Name: "example-note", Title: "Example note",
		Fields: []domain.Field{{Name: "body", Type: domain.FieldText, Required: true}},
	}
	rec := ts.call(t, "POST", "/api/v1/types", ts.admin, map[string]any{"type": typ})
	if rec.Code != 201 {
		t.Fatalf("create type = %d: %s", rec.Code, rec.Body.String())
	}
	created := decode[domain.Type](t, rec)
	updated := created
	updated.Title = "Updated note"
	updated.Title = "Updated note"
	rec = ts.call(t, "PUT", "/api/v1/types/example-note", ts.admin, map[string]any{"base_rev": "sha256:bad", "type": updated})
	if rec.Code != 409 {
		t.Fatalf("stale type update = %d: %s", rec.Code, rec.Body.String())
	}
	rec = ts.call(t, "PUT", "/api/v1/types/example-note", ts.admin, map[string]any{"base_rev": created.Rev, "type": updated})
	if rec.Code != 200 {
		t.Fatalf("type update = %d: %s", rec.Code, rec.Body.String())
	}
	key := domain.KeyDef{Kind: domain.KindKey, SchemaVersion: domain.SchemaVersion, Name: "example.key", Title: "Example"}
	rec = ts.call(t, "POST", "/api/v1/keys", ts.admin, map[string]any{"key": key})
	if rec.Code != 201 {
		t.Fatalf("create key = %d: %s", rec.Code, rec.Body.String())
	}
	rec = ts.call(t, "GET", "/api/v1/tokens", ts.admin, nil)
	if rec.Code != 200 {
		t.Fatalf("tokens = %d", rec.Code)
	}
	rec = ts.call(t, "POST", "/api/v1/tokens", ts.admin, map[string]any{"name": "new", "role": "client"})
	if rec.Code != 201 {
		t.Fatalf("create token = %d: %s", rec.Code, rec.Body.String())
	}
	tokenResponse := decode[struct {
		Token string `json:"token"`
	}](t, rec)
	if tokenResponse.Token == "" || strings.Contains(rec.Body.String(), "hash") {
		t.Fatalf("token response = %s", rec.Body.String())
	}
	rec = ts.call(t, "PUT", "/api/v1/settings", ts.admin, map[string]any{"settings": map[string]string{"site_name": "knowledgebase"}})
	if rec.Code != 200 {
		t.Fatalf("settings = %d: %s", rec.Code, rec.Body.String())
	}
	rec = ts.call(t, "GET", "/api/v1/audit", ts.admin, nil)
	if rec.Code != 200 {
		t.Fatalf("audit = %d", rec.Code)
	}
}

func TestNoTokenInErrorsOrLogs(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.call(t, "GET", "/api/v1/me", "kb_01arz3ndektsv4rrffq69g5fav_x", nil)
	if rec.Code != 401 {
		t.Fatalf("bad token status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "kb_01arz3ndektsv4rrffq69g5fav_x") {
		t.Fatal("error body echoed the token")
	}
}

func TestInfoReportsDisabledChecks(t *testing.T) {
	ts := newTestServer(t)
	ts.server.cfg.Checks.Disabled = true
	resp := ts.call(t, "GET", "/api/v1/info", "", nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("info = %d: %s", resp.Code, resp.Body.String())
	}
	var info domain.ServerInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, capability := range info.Capabilities {
		if capability == "checks-disabled" {
			found = true
		}
	}
	if !found {
		t.Fatalf("info capabilities = %v", info.Capabilities)
	}
}
