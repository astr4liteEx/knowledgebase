package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
)

func TestRateLimiter(t *testing.T) {
	now := testClock
	l := newLimiter(60, 2, func() time.Time { return now })
	for i := 0; i < 2; i++ {
		if !l.Allow("a") {
			t.Fatal("burst not allowed")
		}
	}
	if l.Allow("a") {
		t.Fatal("allowed over burst")
	}
	now = now.Add(2 * time.Second)
	if !l.Allow("a") {
		t.Fatal("token did not refill")
	}
	if l.RetryAfter("a") > time.Minute {
		t.Fatal("retry after is too large")
	}
}

func TestAPIRateLimit(t *testing.T) {
	ts := newTestServer(t)
	var last *httptest.ResponseRecorder
	for i := 0; i < apiRatePerMinute+1; i++ {
		last = ts.call(t, "GET", "/api/v1/me", ts.admin, nil)
	}
	if last.Code != http.StatusTooManyRequests {
		t.Fatalf("last request = %d, want 429", last.Code)
	}
	if last.Header().Get("Retry-After") == "" {
		t.Fatal("429 has no Retry-After")
	}
}

func TestLoginRateLimit(t *testing.T) {
	ts := newTestServer(t)
	var last *httptest.ResponseRecorder
	for i := 0; i < loginRatePerMinute+1; i++ {
		req := httptest.NewRequest("POST", "/admin/login", strings.NewReader("token=bad"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		ts.server.Handler().ServeHTTP(rec, req)
		last = rec
	}
	if last.Code != http.StatusTooManyRequests {
		t.Fatalf("last login = %d, want 429", last.Code)
	}
}

func TestSecurityAndRequestIDHeaders(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.call(t, "GET", "/api/v1/info", "", nil)
	if rec.Header().Get("X-Request-ID") == "" {
		t.Fatal("missing request ID")
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing nosniff")
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src") {
		t.Fatal("missing CSP")
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing no-store")
	}
}

func TestPublicInfoDoesNotExposeMonitoring(t *testing.T) {
	ts := newTestServer(t)
	for _, token := range []string{"", ts.admin} {
		rec := ts.call(t, "GET", "/api/v1/info", token, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("info status = %d", rec.Code)
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		keys := make([]string, 0, len(body))
		for key := range body {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if got, want := strings.Join(keys, ","), "api,capabilities,cursor,kind,name,schema_version,version"; got != want {
			t.Fatalf("public info fields = %s, want %s", got, want)
		}
	}
}

func TestNoTokenInLogs(t *testing.T) {
	st := newTestServer(t)
	var buf strings.Builder
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	cfg := DefaultConfig()
	cfg.DataDir = t.TempDir()
	srv, err := New(cfg, st.store, logger)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/v1/entries", nil)
	req.Header.Set("Authorization", "Bearer "+st.admin)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("request = %d", rec.Code)
	}
	if strings.Contains(buf.String(), st.admin) {
		t.Fatal("log contains the plaintext token")
	}
	id := rec.Header().Get("X-Request-ID")
	if id == "" || !strings.Contains(buf.String(), "request_id="+id) || !strings.Contains(buf.String(), "actor") {
		t.Fatalf("log does not identify request %q: %s", id, buf.String())
	}
}

func TestRequestLogMatchesResponseID(t *testing.T) {
	st := newTestServer(t)
	var buf strings.Builder
	cfg := DefaultConfig()
	cfg.DataDir = t.TempDir()
	srv, err := New(cfg, st.store, slog.New(slog.NewJSONHandler(&buf, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path, token, route string
		status                   int
		errorEnvelope            bool
	}{
		{"public", "/api/v1/info?secret=querysentinel", "", "/api/v1/info", http.StatusOK, false},
		{"unauthorized", "/api/v1/entries?secret=querysentinel", "", "/api/v1/entries", http.StatusUnauthorized, true},
		{"missing entry", "/api/v1/entries/pathsentinel?secret=querysentinel", st.admin, "/api/v1/entries/{id}", http.StatusNotFound, true},
		{"unmatched", "/not-a-route/pathsentinel?secret=querysentinel", "", "(unmatched)", http.StatusNotFound, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf.Reset()
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			id := rec.Header().Get("X-Request-ID")
			var log struct {
				Message   string `json:"msg"`
				RequestID string `json:"request_id"`
				Path      string `json:"path"`
			}
			if err := json.Unmarshal([]byte(buf.String()), &log); err != nil {
				t.Fatalf("parse request log: %v", err)
			}
			if id == "" || log.Message != "request" || log.RequestID != id || log.Path != tc.route {
				t.Fatalf("header ID %q, log = %+v, want route %q", id, log, tc.route)
			}
			if strings.Contains(buf.String(), st.admin) || strings.Contains(buf.String(), "querysentinel") || strings.Contains(buf.String(), "pathsentinel") {
				t.Fatal("request log includes a credential, query or path parameter")
			}
			if tc.errorEnvelope {
				var body api.ErrorResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.RequestID != id {
					t.Fatalf("error request ID = %q, header = %q: %v", body.Error.RequestID, id, err)
				}
			}
		})
	}
}

func TestGracefulShutdown(t *testing.T) {
	st := newTestServer(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	cfg := DefaultConfig()
	cfg.Listen = addr
	cfg.DataDir = t.TempDir()
	srv, err := New(cfg, st.store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ctx) }()
	client := &http.Client{Timeout: 200 * time.Millisecond}
	ready := false
	for i := 0; i < 50; i++ {
		resp, err := client.Get("http://" + addr + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				ready = true
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ready {
		t.Fatal("server did not become ready")
	}
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not shut down")
	}
}
