package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/lifecycle"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// lifecycleRow is one row as eol.network sends it, with invented content.
func lifecycleRow(id, sale, support string) string {
	return fmt.Sprintf(`{"vendor_slug":"example","vendor_name":"Example","product_id":%q,"product_name":"Example switch",
		"product_type":"chassis","applicable_series":["SW series"],"series_slug":"sw-series","lifecycle_status":"supported",
		"end_of_sale_date":%q,"last_date_of_support":%q,"source":{"document_id":"EOL-1","title":"End of sale of the SW series",
		"fetched_at":"2026-11-07T20:12:53Z"},"extra":{},"known_exploited_cves":[{"cveID":"CVE-2026-0001"}]}`, id, sale, support)
}

// enableLifecycle turns lookups on against a fake source and returns a count
// of what the source was asked.
func enableLifecycle(t *testing.T, ts *testServer, log io.Writer, answer http.HandlerFunc) *int {
	t.Helper()
	asked := 0
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		answer(w, r)
	}))
	t.Cleanup(source.Close)
	ts.server.lifecycle = lifecycle.New(ts.store, lifecycle.Options{BaseURL: source.URL, Logger: slog.New(slog.NewTextHandler(log, nil))})
	ts.server.WithClock(func() time.Time { return testClock })
	return &asked
}

func rows(rows ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"data":[%s],"families":[],"meta":{"total":%d}}`, strings.Join(rows, ","), len(rows))
	}
}

func lifecyclePath(q string) string { return "/api/v1/lifecycle?q=" + url.QueryEscape(q) }

func TestLifecycleIsOffByDefault(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.call(t, "GET", lifecyclePath("SW-100"), ts.client, nil)
	if body := decode[api.ErrorResponse](t, rec); rec.Code != 404 || body.Error.Code != api.CodeExists || !strings.Contains(body.Error.Message, "not enabled") {
		t.Fatalf("disabled lookup = %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(ts.call(t, "GET", "/api/v1/info", "", nil).Body.String(), `"lifecycle"`) {
		t.Fatal("/info offers lifecycle lookups that are off")
	}
	enableLifecycle(t, ts, io.Discard, rows())
	if !strings.Contains(ts.call(t, "GET", "/api/v1/info", "", nil).Body.String(), `"lifecycle"`) {
		t.Fatal("/info does not offer lifecycle lookups that are on")
	}
}

func TestLifecycleNeedsRead(t *testing.T) {
	ts := newTestServer(t)
	asked := enableLifecycle(t, ts, io.Discard, rows())
	if rec := ts.call(t, "GET", lifecyclePath("SW-100"), "", nil); rec.Code != 401 {
		t.Fatalf("no token = %d", rec.Code)
	}
	review, _, err := ts.store.CreateToken(context.Background(), "reviewer", "custom", []string{store.ScopeReview}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	if rec := ts.call(t, "GET", lifecyclePath("SW-100"), review, nil); rec.Code != 403 {
		t.Fatalf("token without read = %d", rec.Code)
	}
	if *asked != 0 {
		t.Fatal("a refused request reached the source")
	}
}

// The response shape is API contract, so a golden pins it.
func TestLifecycleGolden(t *testing.T) {
	ts := newTestServer(t)
	asked := enableLifecycle(t, ts, io.Discard, rows(lifecycleRow("SW-100", "2022-05-01", "2027-05-01"), lifecycleRow("SW-100X", "2020-01-01", "2025-01-01")))
	path := filepath.Join("testdata", "golden", "lifecycle.json")
	for range 2 {
		got := runGoldenCase(t, ts, goldenCase{name: "lifecycle.json", method: "GET", path: lifecyclePath("sw-100"), token: ts.client})
		if os.Getenv("UPDATE_GOLDEN") != "" {
			if err := os.WriteFile(path, got, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("lifecycle.json mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
		}
	}
	if *asked != 1 {
		t.Fatalf("the source was asked %d times for one query asked twice", *asked)
	}
}

func TestLifecycleAnswers(t *testing.T) {
	ts := newTestServer(t)
	enableLifecycle(t, ts, io.Discard, rows(lifecycleRow("SW-100X", "2020-01-01", "2025-01-01")))
	similar := decode[api.LifecycleResponse](t, ts.call(t, "GET", lifecyclePath("SW-100"), ts.client, nil))
	if len(similar.Records) != 1 || similar.Records[0].Match != domain.LifecycleSimilar || similar.Records[0].Status != "end_of_life" {
		t.Fatalf("similar product = %+v", similar)
	}

	enableLifecycle(t, ts, io.Discard, rows())
	rec := ts.call(t, "GET", lifecyclePath("SW-900"), ts.client, nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), `{"records":[],"total":0,"fetched_at":"2026-11-28T12:00:00Z"}`) {
		t.Fatalf("no record = %d %s", rec.Code, rec.Body)
	}
}

func TestLifecycleRefusals(t *testing.T) {
	ts := newTestServer(t)
	asked := enableLifecycle(t, ts, io.Discard, rows(lifecycleRow("SW-100", "2022-05-01", "2027-05-01")))
	for _, path := range []string{"/api/v1/lifecycle", lifecyclePath("a"), lifecyclePath("192.0.2.10"), lifecyclePath("sw01.example.test"), lifecyclePath(strings.Repeat("x", 101))} {
		rec := ts.call(t, "GET", path, ts.client, nil)
		if body := decode[api.ErrorResponse](t, rec); rec.Code != 400 || body.Error.Code != api.CodeInput {
			t.Errorf("%.60s = %d %s", path, rec.Code, rec.Body)
		}
	}
	if *asked != 0 {
		t.Fatalf("refused queries reached the source %d times", *asked)
	}
	rec := ts.call(t, "GET", lifecyclePath("SW-100")+"&vendor=exmaple", ts.client, nil)
	if body := decode[api.ErrorResponse](t, rec); rec.Code != 400 || !strings.Contains(body.Error.Message, "exmaple") {
		t.Fatalf("unknown vendor = %d %s", rec.Code, rec.Body)
	}
}

func TestLifecycleSourceFailures(t *testing.T) {
	for _, c := range []struct {
		status, want     int
		retryAfter, code string
		wantRetry        string
	}{
		{429, 429, "42", api.CodeRate, "42"},
		{503, 503, "", api.CodeUnavailable, "30"},
		{401, 503, "", api.CodeUnavailable, "60"},
	} {
		ts := newTestServer(t)
		var log bytes.Buffer
		enableLifecycle(t, ts, &log, func(w http.ResponseWriter, _ *http.Request) {
			if c.retryAfter != "" {
				w.Header().Set("Retry-After", c.retryAfter)
			}
			w.WriteHeader(c.status)
		})
		rec := ts.call(t, "GET", lifecyclePath("SW-PRIVATE-100"), ts.client, nil)
		body := decode[api.ErrorResponse](t, rec)
		if rec.Code != c.want || body.Error.Code != c.code || rec.Header().Get("Retry-After") != c.wantRetry {
			t.Errorf("source %d: %d %s, Retry-After %q", c.status, rec.Code, rec.Body, rec.Header().Get("Retry-After"))
		}
		if !strings.Contains(log.String(), "lifecycle source failed") || strings.Contains(log.String(), "PRIVATE") {
			t.Errorf("source %d: log = %s", c.status, log.String())
		}
	}
}

// What people look up says something about the networks they work on, so the
// request log has the route and not the query.
func TestLifecycleQueryIsNotLogged(t *testing.T) {
	ts := newTestServer(t)
	var log bytes.Buffer
	ts.server.log = slog.New(slog.NewTextHandler(&log, nil))
	enableLifecycle(t, ts, &log, rows())
	if rec := ts.call(t, "GET", lifecyclePath("SW-PRIVATE-100"), ts.client, nil); rec.Code != 200 {
		t.Fatalf("lookup = %d", rec.Code)
	}
	if !strings.Contains(log.String(), "path=/api/v1/lifecycle ") || strings.Contains(log.String(), "PRIVATE") {
		t.Fatalf("log = %s", log.String())
	}
}
