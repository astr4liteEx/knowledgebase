package server

import (
	"bytes"
	"context"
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

func TestSoftwareLifecycleEndpoint(t *testing.T) {
	ts := newTestServer(t)
	var logs bytes.Buffer
	ts.server.log = slog.New(slog.NewTextHandler(&logs, nil))
	path := "/api/v1/lifecycle/software?product=tomcat&version=8.5.62"
	if rec := ts.call(t, "GET", path, ts.client, nil); rec.Code != 404 {
		t.Fatalf("disabled endpoint: %d", rec.Code)
	}
	data, err := os.ReadFile(filepath.Join("..", "lifecycle", "testdata", "software-dataset.json"))
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.URL.String() != "/api/v1/products/full" {
			t.Errorf("provider request leaked identifiers: %s", r.URL.String())
		}
		_, _ = w.Write(data)
	}))
	defer source.Close()
	ts.server.softwareLifecycle = lifecycle.NewSoftware(ts.store, lifecycle.Options{BaseURL: source.URL})
	ts.server.WithClock(func() time.Time { return testClock })
	if info := ts.call(t, "GET", "/api/v1/info", "", nil); !strings.Contains(info.Body.String(), `"lifecycle-software-v1"`) {
		t.Fatal("software capability is missing")
	}
	if rec := ts.call(t, "GET", path, "", nil); rec.Code != 401 {
		t.Fatalf("unauthenticated lookup: %d", rec.Code)
	}
	reviewer, _, err := ts.store.CreateToken(context.Background(), "reviewer", "custom", []string{store.ScopeReview}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	if rec := ts.call(t, "GET", path, reviewer, nil); rec.Code != 403 {
		t.Fatalf("lookup without read scope: %d", rec.Code)
	}
	for _, suffix := range []string{
		"&id=private", "&host=asset.example.test", "&product=other",
	} {
		rec := ts.call(t, "GET", path+suffix, ts.client, nil)
		if rec.Code != 400 || decode[api.ErrorResponse](t, rec).Error.Code != api.CodeInput {
			t.Errorf("unexpected parameter: %d %s", rec.Code, rec.Body)
		}
	}
	conflict := "/api/v1/lifecycle/software?cpe=" + url.QueryEscape("cpe:/a:apache:tomcat:8.5") + "&version=9"
	if rec := ts.call(t, "GET", conflict, ts.client, nil); rec.Code != 400 {
		t.Fatalf("conflicting version: %d", rec.Code)
	}
	if asked != 0 {
		t.Fatal("invalid or unauthorised requests reached the source")
	}
	rec := ts.call(t, "GET", path, ts.client, nil)
	answer := decode[domain.LifecycleLookup](t, rec)
	if rec.Code != 200 || answer.Outcome != "matched" || answer.Match["release"] != "cycle-prefix" || answer.Release.ID != "8.5" || asked != 1 {
		t.Fatalf("lookup: %d %s (requests %d)", rec.Code, rec.Body, asked)
	}
	if strings.Contains(rec.Body.String(), `"id":"private"`) {
		t.Fatal("server answer contains an unrelated ID")
	}
	if strings.Contains(logs.String(), "private") || strings.Contains(logs.String(), "tomcat") || strings.Contains(logs.String(), "asset.example.test") {
		t.Fatalf("query parameters leaked into server logs: %s", logs.String())
	}
}

func TestSoftwareLifecycleResolvesLocalAliases(t *testing.T) {
	ts := newTestServer(t)
	data, err := os.ReadFile(filepath.Join("..", "lifecycle", "testdata", "software-dataset.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(data)
	}))
	defer source.Close()
	if err := ts.store.ReplaceLifecycleAliases(context.Background(), []domain.LifecycleAlias{
		{Kind: domain.LifecycleAliasProduct, Alias: "example reader suite", Target: "tomcat"},
		{Kind: domain.LifecycleAliasCPE, Alias: "cpe:/a:example:tomcat-old", Target: "cpe:/a:apache:tomcat"},
	}); err != nil {
		t.Fatal(err)
	}
	ts.server.softwareLifecycle = lifecycle.NewSoftware(ts.store, lifecycle.Options{BaseURL: source.URL})
	ts.server.WithClock(func() time.Time { return testClock })
	for _, tc := range []struct {
		path, match, product string
	}{
		{"/api/v1/lifecycle/software?product=" + url.QueryEscape("Example Reader Suite") + "&version=8.5.62", "exact-alias", "tomcat"},
		{"/api/v1/lifecycle/software?cpe=" + url.QueryEscape("cpe:/a:example:tomcat-old") + "&version=8.5.62", "exact-cpe-alias", "tomcat"},
	} {
		rec := ts.call(t, "GET", tc.path, ts.client, nil)
		answer := decode[domain.LifecycleLookup](t, rec)
		if rec.Code != 200 || answer.Outcome != "matched" || answer.Match["product"] != tc.match ||
			answer.Product == nil || answer.Product.ID != tc.product {
			t.Errorf("%s: %d %+v", tc.path, rec.Code, answer)
		}
	}
	rec := ts.call(t, "GET", "/api/v1/lifecycle/software?product="+url.QueryEscape("Example Other Suite")+"&version=8.5.62", ts.client, nil)
	if answer := decode[domain.LifecycleLookup](t, rec); rec.Code != 200 || answer.Outcome != "not-found" {
		t.Fatalf("unknown alias = %d %+v", rec.Code, answer)
	}
	rec = ts.call(t, "GET", "/api/v1/lifecycle/software?product="+url.QueryEscape("Example 192.0.2.19")+"&version=8.5.62", ts.client, nil)
	if rec.Code != 400 || decode[api.ErrorResponse](t, rec).Error.Code != api.CodeInput {
		t.Fatalf("address in alias = %d %s", rec.Code, rec.Body)
	}
}

func TestSoftwareLifecycleNoCacheIsUnavailable(t *testing.T) {
	ts := newTestServer(t)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "no dataset")
	}))
	defer source.Close()
	ts.server.softwareLifecycle = lifecycle.NewSoftware(ts.store, lifecycle.Options{BaseURL: source.URL})
	rec := ts.call(t, "GET", "/api/v1/lifecycle/software?product=tomcat&version=8.5", ts.client, nil)
	if rec.Code != 503 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("failed source: %d %s", rec.Code, rec.Body)
	}
}
