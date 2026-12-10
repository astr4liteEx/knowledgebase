package lifecycle

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func softwareFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/software-dataset.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSoftwareSourceDatasetValidation(t *testing.T) {
	data := softwareFixture(t)
	if _, err := parseDataset(data); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(string(data), `"schema_version": "1.2.1"`, `"schema_version": "2.0.0"`, 1),
		strings.Replace(string(data), `"total": 5`, `"total": 2`, 1),
		strings.Replace(string(data), `"eolFrom": "2024-03-31"`, `"eolFrom": 42`, 1),
		strings.Replace(string(data), `"isEol": true`, `"isEol": "yes"`, 1),
		strings.Replace(string(data), `"releases": [`, `"wrong": [`, 1),
	} {
		if _, err := parseDataset([]byte(bad)); err == nil {
			t.Fatal("accepted malformed or incompatible dataset")
		}
	}
	// Optional live-contract check; CI and normal tests never use the network.
	if path := os.Getenv("KNOWLEDGEBASE_TEST_EOL_DATASET"); path != "" {
		live, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		dataset, err := parseDataset(live)
		if err != nil {
			t.Fatalf("current source dataset is incompatible: %v", err)
		}
		q, err := ParseSoftwareQuery("", "cpe:/a:apache:tomcat", "8.5.62")
		if err != nil {
			t.Fatal(err)
		}
		if a := dataset.match(q); a.Outcome != "matched" || a.Match["product"] != "exact-cpe" || a.Match["release"] != "cycle-prefix" || a.Release.ID != "8.5" {
			t.Fatalf("current source Tomcat lookup = %+v", a)
		}
	}
}

func TestSoftwareMatching(t *testing.T) {
	d, err := parseDataset(softwareFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, product, cpe, version, outcome, productMatch, releaseMatch string
		candidates                                                       int
	}{
		{"product", "tomcat", "", "8.5.62", "matched", "exact-product", "cycle-prefix", 0},
		{"cpe", "", "cpe:/a:apache:tomcat", "8.5.62", "matched", "exact-cpe", "cycle-prefix", 0},
		{"version in cpe", "", "cpe:2.3:a:apache:tomcat:8.5.62:*:*:*:*:*:*:*", "8.5.62", "matched", "exact-cpe", "cycle-prefix", 0},
		{"latest", "tomcat", "", "8.5.100", "matched", "exact-product", "exact-latest", 0},
		{"exact cycle", "tomcat", "", "8.5", "matched", "exact-product", "exact-cycle", 0},
		{"unknown product", "unknown", "", "1", "not-found", "", "", 0},
		{"unknown cycle", "tomcat", "", "12.1", "not-found", "", "", 0},
		{"collision", "", "cpe:/a:example:collision", "1", "ambiguous", "", "", 2},
		{"overlap", "overlap", "", "8.5.62", "ambiguous", "", "", 2},
		{"broad", "example-os", "", "11", "ambiguous", "", "", 2},
		{"editions", "example-os", "", "10.0.26300", "ambiguous", "", "", 2},
		{"cpe edition", "", "cpe:2.3:a:apache:tomcat:8.5.62:*:enterprise:*:*:*:*:*", "8.5.62", "ambiguous", "", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, err := ParseSoftwareQuery(tc.product, tc.cpe, tc.version)
			if err != nil {
				t.Fatal(err)
			}
			a := d.match(q)
			if a.Outcome != tc.outcome || a.Match["product"] != tc.productMatch || a.Match["release"] != tc.releaseMatch || len(a.Candidates) != tc.candidates {
				t.Fatalf("answer = %+v", a)
			}
			if a.Outcome == "ambiguous" && (a.Release != nil || a.Hardware != nil) {
				t.Fatal("ambiguous answer asserted lifecycle evidence")
			}
			if tc.name == "product" {
				if a.Product.ID != "tomcat" || a.Release.ID != "8.5" || a.Release.SuppliedVersion != "8.5.62" ||
					string(a.Release.Evidence["isEoes"]) != "null" || string(a.Release.Evidence["isMaintained"]) != "false" ||
					a.Release.Evidence["isEoas"] != nil || string(a.Labels["eol"]) != `"Security Support"` {
					t.Fatalf("evidence was not preserved: %+v", a)
				}
			}
		})
	}
	for _, tc := range []SoftwareQuery{
		{CPE: "cpe:/a:apache:tomcat:8.5.62", Version: "9"},
		{Product: "tomcat", CPE: "cpe:/a:apache:tomcat", Version: "8"},
		{CPE: "cpe:/a:*:tomcat", Version: "8"},
		{CPE: `cpe:/a:apache:tomcat:8%2E5`, Version: "8.5"},
		{CPE: "cpe:/a:host.example.test:tomcat", Version: "8.5"},
		{Product: "tomcat", Version: "192.0.2.19"},
		{Product: "tomcat", Version: "8.5\nplugin-output"},
	} {
		if _, err := ParseSoftwareQuery(tc.Product, tc.CPE, tc.Version); err == nil {
			t.Fatalf("accepted invalid query %+v", tc)
		}
	}
	if _, err := ParseSoftwareQuery("", "cpe:2.3:a:microsoft:.net", "8.0.1"); err != nil {
		t.Fatalf("valid dotted product CPE rejected: %v", err)
	}
}

func TestSoftwareProductAliasQueries(t *testing.T) {
	q, err := ParseSoftwareQuery("  Example   Reader  Suite ", "", "8.5.62")
	if err != nil || q.Product != "Example Reader Suite" {
		t.Fatalf("alias query = %#v, %v", q, err)
	}
	for _, tc := range []struct{ product, version string }{
		{"192.0.2.19", "8.5"},
		{"Example host.example.test", "8.5"},
		{"Example\x00Reader", "8.5"},
		{strings.Repeat("a", MaxQueryChars+1), "8.5"},
	} {
		if _, err := ParseSoftwareQuery(tc.product, "", tc.version); err == nil {
			t.Errorf("accepted invalid product %q", tc.product)
		}
	}
	if _, err := ParseSoftwareQuery("Example Reader", "cpe:/a:example:reader", "8.5"); err == nil {
		t.Fatal("accepted both product and CPE")
	}
}

func TestSoftwareSharedCacheAndStaleRefresh(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	data := softwareFixture(t)
	var mu sync.Mutex
	requests := 0
	bad := false
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests++
		if r.Method != "GET" || r.URL.String() != "/api/v1/products/full" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.String())
		}
		if bad {
			io.WriteString(w, `{"schema_version":"2.0.0","result":[]}`)
		} else {
			w.Write(data)
		}
	}))
	defer source.Close()
	now := testNow
	s := NewSoftware(st, Options{BaseURL: source.URL, APIKey: "never-send-this"})
	s.Now = func() time.Time { return now }
	q, _ := ParseSoftwareQuery("tomcat", "", "8.5.62")
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, err := s.Lookup(context.Background(), q)
			if err != nil || a.Outcome != "matched" || a.Source.Stale {
				t.Errorf("fresh answer = %+v, %v", a, err)
			}
		}()
	}
	wg.Wait()
	if requests != 1 {
		t.Fatalf("concurrent queries made %d requests", requests)
	}
	// A new service uses the persisted dataset without a provider call.
	s = NewSoftware(st, Options{BaseURL: source.URL})
	s.Now = func() time.Time { return now }
	if _, err := s.Lookup(context.Background(), q); err != nil || requests != 1 {
		t.Fatalf("persisted cache failed: %v, %d requests", err, requests)
	}
	mu.Lock()
	bad = true
	mu.Unlock()
	now = now.Add(MaxAge + time.Second)
	a, err := s.Lookup(context.Background(), q)
	if err != nil || !a.Source.Stale || a.Outcome != "matched" || requests != 2 {
		t.Fatalf("stale answer = %+v, %v, requests %d", a, err, requests)
	}
	if _, err := s.Lookup(context.Background(), q); err != nil || requests != 2 {
		t.Fatalf("failed refresh did not back off: %v, %d", err, requests)
	}
	raw, _, err := st.LifecycleDataset(context.Background())
	if err != nil || string(raw) != string(data) {
		t.Fatal("failed refresh replaced the good cached dataset")
	}
}

func TestSoftwareUnavailableWithoutCache(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer source.Close()
	s := NewSoftware(st, Options{BaseURL: source.URL})
	q, _ := ParseSoftwareQuery("tomcat", "", "8")
	_, err = s.Lookup(context.Background(), q)
	var unavailable *UnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("missing cache should be an error, got %v", err)
	}
}

func TestSoftwareSourceBackoff(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	asked := 0
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		w.Header().Set("Retry-After", "172800")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer source.Close()
	now := testNow
	s := NewSoftware(st, Options{BaseURL: source.URL})
	s.Now = func() time.Time { return now }
	q, _ := ParseSoftwareQuery("tomcat", "", "8.5")
	for range 2 {
		_, err := s.Lookup(context.Background(), q)
		var unavailable *UnavailableError
		if !errors.As(err, &unavailable) || unavailable.RetryAfter != 48*time.Hour {
			t.Fatalf("expected Retry-After backoff: %v", err)
		}
	}
	if asked != 1 {
		t.Fatalf("source was asked %d times during its pause", asked)
	}
	now = now.Add(48 * time.Hour)
	_, _ = s.Lookup(context.Background(), q)
	if asked != 2 {
		t.Fatalf("source was not retried after its pause: %d", asked)
	}
}
