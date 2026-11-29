package server

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
	if !strings.Contains(buf.String(), "request_id") || !strings.Contains(buf.String(), "actor") {
		t.Fatalf("log lacks request metadata: %s", buf.String())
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
