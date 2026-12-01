package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func liveClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := New(Options{URL: srv.URL, Token: "kb_abcdefgh_secret", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLiveParsesEvents(t *testing.T) {
	c := liveClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/live" || r.Header.Get("Authorization") != "Bearer kb_abcdefgh_secret" ||
			r.Header.Get("Last-Event-ID") != "abc-7" || r.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("request %s %v", r.URL.Path, r.Header)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "retry: 3000\n\n: ping\n\nevent: sync\nid: abc-8\ndata: {\"cursor\":9}\n\n"+
			"event: change\r\nid: abc-9\r\ndata: {\"id\":\r\ndata: \"chg_x\"}\r\n\r\ndata: plain\n\n")
	})
	stream, err := c.Live(context.Background(), "abc-7", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	want := []LiveEvent{
		{Name: "sync", ID: "abc-8", Data: []byte(`{"cursor":9}`)},
		{Name: "change", ID: "abc-9", Data: []byte("{\"id\":\n\"chg_x\"}")},
		{Name: "message", Data: []byte("plain")},
	}
	for _, w := range want {
		got, err := stream.Next()
		if err != nil || got.Name != w.Name || got.ID != w.ID || string(got.Data) != string(w.Data) {
			t.Fatalf("event = %+v %q, %v; want %+v %q", got, got.Data, err, w, w.Data)
		}
	}
	if _, err := stream.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("end of stream = %v", err)
	}
}

func TestLiveRefusals(t *testing.T) {
	c := liveClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"code":"rate","message":"too many open live streams"}}`)
	})
	_, err := c.Live(context.Background(), "", time.Second)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests || apiErr.RetryAfter != 30*time.Second {
		t.Fatalf("refused stream = %v", err)
	}
	// A server without live updates answers something that is not a stream.
	old := liveClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html></html>")
	})
	if _, err := old.Live(context.Background(), "", time.Second); err == nil || !strings.Contains(err.Error(), "not an event stream") {
		t.Fatalf("not a stream = %v", err)
	}
}

func TestLiveSilentStreamEnds(t *testing.T) {
	release := make(chan struct{})
	c := liveClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: ready\nid: abc-1\ndata: {}\n\n")
		http.NewResponseController(w).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	stream, err := c.Live(context.Background(), "", 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if ev, err := stream.Next(); err != nil || ev.Name != "ready" {
		t.Fatalf("first event = %+v, %v", ev, err)
	}
	start := time.Now()
	if _, err := stream.Next(); !errors.Is(err, ErrLiveSilent) {
		t.Fatalf("silent stream = %v", err)
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Fatalf("a silent stream took %s to end", waited)
	}
}

func TestLiveHeadersAreTimed(t *testing.T) {
	release := make(chan struct{})
	c := liveClient(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	c.timeout = 100 * time.Millisecond
	_, err := c.Live(context.Background(), "", time.Minute)
	var netErr *NetError
	if !errors.As(err, &netErr) || !strings.Contains(err.Error(), "no answer within") {
		t.Fatalf("a server that never answers = %v", err)
	}
}

func TestLiveRefusesHugeLines(t *testing.T) {
	c := liveClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: "+strings.Repeat("x", maxLiveLine+10)+"\n\n")
	})
	stream, err := c.Live(context.Background(), "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if _, err := stream.Next(); err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Fatalf("huge line = %v", err)
	}
}
