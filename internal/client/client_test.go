package client

import (
	"context"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// testToken is built at run time so no token-shaped literal is committed.
var testToken = "kb_" + strings.Repeat("t", 8) + "_" + strings.Repeat("s", 43)

func TestRequestsCarryAuthAndAgent(t *testing.T) {
	var got http.Header
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, path = r.Header.Clone(), r.URL.EscapedPath()+"?"+r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"laptop","role":"client","scopes":["read","propose"]}`))
	}))
	defer srv.Close()
	c, err := New(Options{URL: srv.URL + "/", Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	me, err := c.Me(context.Background())
	if err != nil || me.Name != "laptop" {
		t.Fatalf("me = %+v %v", me, err)
	}
	if got.Get("Authorization") != "Bearer "+testToken || !strings.HasPrefix(got.Get("User-Agent"), "knowledgebase/") || got.Get("Accept") != "application/json" {
		t.Fatalf("headers = %v", got)
	}
	if path != "/api/v1/me?" {
		t.Fatalf("path = %q", path)
	}
	var out map[string]any
	if err := c.Get(context.Background(), Path("entries", "a b/c"), map[string][]string{"type": {"note"}}, &out); err != nil {
		t.Fatal(err)
	}
	if path != "/api/v1/entries/a%20b%2Fc?type=note" {
		t.Fatalf("escaped path = %q", path)
	}
	// A path prefix in the server URL (a proxy) is kept.
	prefixed, _ := New(Options{URL: srv.URL + "/kb"})
	_ = prefixed.Get(context.Background(), "/info", nil, &out)
	if path != "/kb/api/v1/info?" {
		t.Fatalf("prefixed path = %q", path)
	}
}

func TestErrorEnvelopeAndExitCodes(t *testing.T) {
	answers := map[string]func(http.ResponseWriter){
		"/api/v1/rev": func(w http.ResponseWriter) {
			w.Header().Set("X-Request-ID", "req_header")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"rev","message":"the entry changed since it was read","request_id":"req_body","problems":[{"kind":"problem","path":"-","rule":"rev","level":"error","message":"stale"}]}}`))
		},
		"/api/v1/rate": func(w http.ResponseWriter) {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"rate","message":"rate limit exceeded"}}`))
		},
		"/api/v1/boom": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("<html>proxy error</html>"))
		},
		"/api/v1/gone": func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) },
		"/api/v1/usage": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"usage","message":"limit must be a number"}}`))
		},
		"/api/v1/input": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"input","message":"bad entry"}}`))
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { answers[r.URL.Path](w) }))
	defer srv.Close()
	c, _ := New(Options{URL: srv.URL, Token: testToken})
	ctx := context.Background()

	var apiErr *Error
	err := c.Get(ctx, "/rev", nil, nil)
	if !errors.As(err, &apiErr) || apiErr.Code != "rev" || apiErr.ExitCode() != 1 || len(apiErr.Problems) != 1 || apiErr.RequestID != "req_body" {
		t.Fatalf("rev = %#v", err)
	}
	if err := c.Get(ctx, "/rate", nil, nil); !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 || apiErr.RetryAfter != 7*time.Second || !strings.Contains(err.Error(), "retry after 7s") {
		t.Fatalf("rate = %v", err)
	}
	if err := c.Get(ctx, "/boom", nil, nil); !errors.As(err, &apiErr) || apiErr.Code != "server" || apiErr.ExitCode() != 3 {
		t.Fatalf("502 = %v", err)
	}
	if err := c.Get(ctx, "/gone", nil, nil); !errors.As(err, &apiErr) || apiErr.ExitCode() != 1 || apiErr.Message != "not found" {
		t.Fatalf("404 = %v", err)
	}
	// A request the server calls malformed is a usage error; other bad
	// requests are problems.
	if err := c.Get(ctx, "/usage", nil, nil); !errors.As(err, &apiErr) || apiErr.ExitCode() != 2 {
		t.Fatalf("400 usage = %v", err)
	}
	if err := c.Get(ctx, "/input", nil, nil); !errors.As(err, &apiErr) || apiErr.ExitCode() != 1 {
		t.Fatalf("400 input = %v", err)
	}
	for _, e := range []error{c.Get(ctx, "/rev", nil, nil), c.Get(ctx, "/rate", nil, nil)} {
		if strings.Contains(e.Error(), testToken) {
			t.Fatal("an error carries the token")
		}
	}
}

func TestUnreachableServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	c, _ := New(Options{URL: "http://" + addr, Token: testToken, Timeout: 2 * time.Second})
	err = c.Get(context.Background(), "/info", nil, nil)
	var netErr *NetError
	if !errors.As(err, &netErr) || strings.Contains(err.Error(), testToken) || !strings.Contains(err.Error(), "--offline") {
		t.Fatalf("unreachable = %v", err)
	}
	if !strings.HasPrefix(err.Error(), "cannot reach http://"+addr+": ") {
		t.Fatalf("message = %v", err)
	}
}

func TestRetriesOnlyReadsAndOnlyWhenAsked(t *testing.T) {
	old := retryDelay
	retryDelay = time.Millisecond
	defer func() { retryDelay = old }()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1)%2 == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	ctx := context.Background()
	noRetry, _ := New(Options{URL: srv.URL})
	if err := noRetry.Get(ctx, "/x", nil, &map[string]any{}); err == nil || calls.Load() != 1 {
		t.Fatalf("no retry: err %v, calls %d", err, calls.Load())
	}
	calls.Store(0)
	retry, _ := New(Options{URL: srv.URL, RetryReads: true})
	if err := retry.Get(ctx, "/x", nil, &map[string]any{}); err != nil || calls.Load() != 2 {
		t.Fatalf("retried read: err %v, calls %d", err, calls.Load())
	}
	calls.Store(0)
	if err := retry.Post(ctx, "/x", map[string]string{"a": "b"}, nil); err == nil || calls.Load() != 1 {
		t.Fatalf("writes are never retried: err %v, calls %d", err, calls.Load())
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked.Store(true)
		}
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
	}))
	defer srv.Close()
	c, _ := New(Options{URL: srv.URL, Token: testToken})
	err := c.Get(context.Background(), "/info", nil, nil)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusFound || leaked.Load() {
		t.Fatalf("redirect = %v, leaked %v", err, leaked.Load())
	}
}

func TestInfoRefusesUnknownVersions(t *testing.T) {
	body := `{"kind":"kb-server-info","schema_version":1,"name":"knowledgebase","version":"0.1.0","api":1,"cursor":4}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("info sent a token it does not need")
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c, _ := New(Options{URL: srv.URL})
	info, err := c.Info(context.Background())
	if err != nil || info.Cursor != 4 {
		t.Fatalf("info = %+v %v", info, err)
	}
	for _, bad := range []string{
		`{"kind":"kb-server-info","schema_version":1,"name":"knowledgebase","version":"9","api":2}`,
		`{"kind":"kb-server-info","schema_version":2,"name":"knowledgebase","version":"9","api":1}`,
		`{"kind":"something-else","api":1}`,
	} {
		body = bad
		if _, err := c.Info(context.Background()); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if domain.KindServerInfo != "kb-server-info" || api.Version != 1 {
		t.Fatal("the test's fixtures assume API 1")
	}
}

func TestCAFile(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"tls"}`))
	}))
	defer srv.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(ca, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	plain, _ := New(Options{URL: srv.URL})
	var netErr *NetError
	if err := plain.Get(context.Background(), "/me", nil, nil); !errors.As(err, &netErr) {
		t.Fatalf("untrusted certificate = %v", err)
	}
	trusted, err := New(Options{URL: srv.URL, CAFile: ca})
	if err != nil {
		t.Fatal(err)
	}
	var me api.MeResponse
	if err := trusted.Get(context.Background(), "/me", nil, &me); err != nil || me.Name != "tls" {
		t.Fatalf("trusted = %+v %v", me, err)
	}
	if _, err := New(Options{URL: srv.URL, CAFile: filepath.Join(t.TempDir(), "missing.pem")}); err == nil {
		t.Fatal("missing CA file accepted")
	}
	if _, err := New(Options{URL: "knowledgebase.example.test"}); err == nil {
		t.Fatal("URL without a scheme accepted")
	}
}
