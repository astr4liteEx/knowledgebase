package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/jsonl"
	"github.com/astr4liteEx/knowledgebase/internal/server"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestStructuredLifecycleEndToEndAndPrivacy(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "lifecycle", "testdata", "software-dataset.json"))
	if err != nil {
		t.Fatal(err)
	}
	hardware := &lifecycleSource{}
	var mu sync.Mutex
	var providerPaths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		providerPaths = append(providerPaths, r.URL.String())
		mu.Unlock()
		if r.URL.Path == "/api/v1/products/full" {
			_, _ = w.Write(data)
		} else {
			hardware.ServeHTTP(w, r)
		}
	}))
	defer upstream.Close()
	k := newKBServer(t, func(cfg *server.Config) {
		cfg.Lifecycle.Enabled, cfg.Lifecycle.SoftwareEnabled = true, true
		cfg.Lifecycle.BaseURL, cfg.Lifecycle.SoftwareBaseURL = upstream.URL, upstream.URL
	})
	var clientPaths []string
	k.failWith(func(r *http.Request) bool {
		mu.Lock()
		clientPaths = append(clientPaths, r.URL.String())
		mu.Unlock()
		return r.URL.Query().Get("version") == "9.9" || r.URL.Query().Get("q") == "SW-FAIL-100"
	})
	te := k.clientEnv(t)
	te.env.StdoutTTY = true // structured answers remain machine-readable.
	te.stdin = strings.NewReader(strings.Join([]string{
		`{"kind":"kb-lifecycle-query","schema_version":1,"id":"private-id-1","type":"software","cpe":"cpe:/a:apache:tomcat","version":"8.5.62"}`,
		`{"kind":"kb-lifecycle-query","schema_version":1,"id":"private-id-2","type":"software","cpe":"cpe:/a:apache:tomcat","version":"8.5.62"}`,
		`{"kind":"kb-lifecycle-query","schema_version":1,"id":"private-id-3","type":"hardware","model":"SW-100"}`,
		`{"kind":"kb-lifecycle-query","schema_version":1,"id":"private-id-4","type":"hardware","model":"AP-PRO"}`,
		`{"kind":"kb-lifecycle-query","schema_version":1,"id":"private-id-5","type":"hardware","model":"SW-900"}`,
		`{"kind":"kb-lifecycle-query","schema_version":1,"id":"private-id-6","type":"software","product":"tomcat","version":"9.9"}`,
		`{"kind":"kb-lifecycle-query","schema_version":1,"id":"private-id-7","type":"software","product":"tomcat","version":"8.5","host":"host.example.test","ip":"192.0.2.19","path":"/scan/private","plugin_output":"secret"}`,
		`{"kind":"kb-lifecycle-query","schema_version":2,"id":"private-id-8","type":"software","product":"tomcat","version":"8.5"}`,
		`{"kind":"kb-lifecycle-query","schema_version":1,"id":"private-id-9","type":"software","cpe":"cpe:/a:apache:tomcat:8.5","version":"9"}`,
		`{"kind":"kb-lifecycle-query","schema_version":1,"id":"private-id-10","type":"hardware","model":"SW-FAIL-100"}`,
	}, "\n") + "\n")
	r := te.run("lifecycle", "get", "--queries-jsonl")
	if r.code != ExitFailed {
		t.Fatalf("mixed batch should exit 3: %+v", r)
	}
	recs := records(t, r.stdout)
	answers := []map[string]any{}
	schemas := recordSchemas(t)
	for _, rec := range recs {
		if rec["kind"] != domain.KindLifecycleAnswer {
			continue
		}
		answers = append(answers, rec)
		serialized, _ := json.Marshal(rec)
		doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(serialized)))
		if err != nil {
			t.Fatal(err)
		}
		if err := schemas[domain.KindLifecycleAnswer].Validate(doc); err != nil {
			t.Fatalf("invalid answer schema: %v\n%s", err, serialized)
		}
	}
	want := []string{"matched", "matched", "matched", "ambiguous", "not-found", "error", "error", "error", "error", "error"}
	if len(answers) != len(want) {
		t.Fatalf("got %d answers: %s", len(answers), r.stdout)
	}
	for i, outcome := range want {
		if answers[i]["id"] != fmt.Sprintf("private-id-%d", i+1) || answers[i]["outcome"] != outcome {
			t.Errorf("answer %d = %+v", i, answers[i])
		}
	}
	if strings.Contains(r.stderr, "private-id-") {
		t.Fatal("query ID leaked into diagnostics")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, path := range append(clientPaths, providerPaths...) {
		for _, forbidden := range []string{"private-id", "host.example.test", "192.0.2.19", "scan%2Fprivate", "plugin_output", "secret", "%7B"} {
			if strings.Contains(path, forbidden) {
				t.Fatalf("metadata leaked in request %q", path)
			}
		}
	}
	datasetRequests := 0
	for _, path := range providerPaths {
		if strings.HasPrefix(path, "/api/v1/products/full") {
			datasetRequests++
			if path != "/api/v1/products/full" {
				t.Fatalf("software provider got query: %s", path)
			}
		}
	}
	if datasetRequests != 1 {
		t.Fatalf("dataset downloaded %d times", datasetRequests)
	}
}

func TestStructuredInputErrorsAndWarningExit(t *testing.T) {
	k, _ := lifecycleServer(t)
	te := k.clientEnv(t)
	for _, tc := range []struct {
		input string
		id    any
	}{
		{`{"kind":"other","schema_version":1,"id":"q","type":"hardware","model":"SW-100"}`, "q"},
		{`{"kind":"kb-lifecycle-query","schema_version":"1","id":"q","type":"hardware","model":"SW-100"}`, "q"},
		{`{"kind":"kb-lifecycle-query","schema_version":1,"id":"q","id":"q2","type":"hardware","model":"SW-100"}`, nil},
		{`{"kind":"kb-lifecycle-query","schema_version":1,"id":"q","type":"hardware","model":"SW-100","host":"asset"}`, "q"},
		{`{"kind":"kb-lifecycle-query","schema_version":1,"id":"q","type":"hardware","model":null}`, "q"},
		{`{"kind":"kb-lifecycle-query","schema_version":1,"id":"q","type":"hardware","model":"192.0.2.1"}`, "q"},
		{`{"kind":"kb-lifecycle-query","schema_version":1,"type":"hardware","model":"SW-100"}`, nil},
		{`{"kind":"kb-lifecycle-query","schema_version":1,"id":"q"`, nil},
		{`{"kind":"kb-lifecycle-query","schema_version":2,"id":"q","type":"hardware","model":"SW-100"}`, "q"},
		{`{"kind":"kb-lifecycle-query","schema_version":1,"id":"` + string([]byte{0xff}) + `","type":"hardware","model":"SW-100"}`, nil},
	} {
		te.stdin = strings.NewReader(tc.input + "\n")
		r := te.run("lifecycle", "get", "--queries-jsonl")
		recs := records(t, r.stdout)
		if r.code != ExitProblems || len(recs) != 2 || recs[0]["outcome"] != "error" || recs[0]["id"] != tc.id || recs[1]["kind"] != "problem" {
			t.Errorf("input %s = %+v", tc.input, r)
		}
	}
	for _, strict := range []bool{false, true} {
		te.stdin = strings.NewReader(`{"kind":"kb-lifecycle-query","schema_version":1,"id":"q","type":"hardware","model":"SW-900"}` + "\n")
		args := []string{"lifecycle", "get", "--queries-jsonl"}
		if strict {
			args = append([]string{"--strict"}, args...)
		}
		r := te.run(args...)
		want := ExitOK
		if strict {
			want = ExitProblems
		}
		if r.code != want || records(t, r.stdout)[0]["outcome"] != "not-found" {
			t.Fatalf("strict %t: %+v", strict, r)
		}
	}
}

func TestStructuredAliasesResolveThroughTheClient(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "lifecycle", "testdata", "software-dataset.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(data)
	}))
	defer source.Close()
	k := newKBServer(t, func(cfg *server.Config) {
		cfg.Lifecycle.SoftwareEnabled = true
		cfg.Lifecycle.SoftwareBaseURL = source.URL
	})
	if err := k.store.ReplaceLifecycleAliases(context.Background(), []domain.LifecycleAlias{
		{Kind: domain.LifecycleAliasProduct, Alias: "example reader suite", Target: "tomcat"},
		{Kind: domain.LifecycleAliasCPE, Alias: "cpe:/a:example:tomcat-old", Target: "cpe:/a:apache:tomcat"},
	}); err != nil {
		t.Fatal(err)
	}
	te := k.clientEnv(t)
	te.stdin = strings.NewReader(strings.Join([]string{
		`{"kind":"kb-lifecycle-query","schema_version":1,"id":"alias-product","type":"software","product":"Example Reader Suite","version":"8.5.62"}`,
		`{"kind":"kb-lifecycle-query","schema_version":1,"id":"alias-cpe","type":"software","cpe":"cpe:/a:example:tomcat-old","version":"8.5.62"}`,
	}, "\n") + "\n")
	r := te.run("lifecycle", "get", "--queries-jsonl")
	if r.code != ExitOK {
		t.Fatalf("alias run: %+v", r)
	}
	recs := records(t, r.stdout)
	if len(recs) != 2 ||
		recs[0]["outcome"] != "matched" || recs[0]["match"].(map[string]any)["product"] != "exact-alias" ||
		recs[1]["outcome"] != "matched" || recs[1]["match"].(map[string]any)["product"] != "exact-cpe-alias" {
		t.Fatalf("alias answers = %#v", recs)
	}
}

func TestStructuredOversizedLineDoesNotStopBatch(t *testing.T) {
	k, _ := lifecycleServer(t)
	te := k.clientEnv(t)
	valid := `{"kind":"kb-lifecycle-query","schema_version":1,"id":"later","type":"hardware","model":"SW-100"}`
	te.stdin = strings.NewReader(strings.Repeat("x", jsonl.MaxLine+1) + "\n" + valid + "\n")
	r := te.run("lifecycle", "get", "--queries-jsonl")
	recs := records(t, r.stdout)
	if r.code != ExitProblems || len(recs) != 3 || recs[0]["outcome"] != "error" ||
		recs[0]["id"] != nil || recs[1]["outcome"] != "matched" || recs[1]["id"] != "later" {
		t.Fatalf("oversized input prevented a later answer: %+v", r)
	}
}

func TestStructuredOpaqueUnicodeID(t *testing.T) {
	id := strings.Repeat("猫", 200)
	raw, err := json.Marshal(domain.LifecycleQuery{
		Kind: domain.KindLifecycleQuery, SchemaVersion: 1, ID: id, Type: "hardware", Model: "SW-100",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, got, err := decodeLifecycleQuery(raw)
	if err != nil || got == nil || *got != id {
		t.Fatalf("Unicode ID did not round-trip: %v", err)
	}
}

func TestStructuredSoftwareStaleAnswer(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "lifecycle", "testdata", "software-dataset.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	down, asked := false, 0
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		asked++
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(data)
	}))
	defer source.Close()
	k := newKBServer(t, func(cfg *server.Config) {
		cfg.Lifecycle.SoftwareEnabled = true
		cfg.Lifecycle.SoftwareBaseURL = source.URL
	})
	te := k.clientEnv(t)
	query := `{"kind":"kb-lifecycle-query","schema_version":1,"id":"q","type":"software","product":"tomcat","version":"8.5.62"}` + "\n"
	te.stdin = strings.NewReader(query)
	if r := te.run("lifecycle", "get", "--queries-jsonl"); r.code != ExitOK || records(t, r.stdout)[0]["outcome"] != "matched" {
		t.Fatalf("fresh query: %+v", r)
	}
	mu.Lock()
	down = true
	mu.Unlock()
	k.advance(8 * 24 * time.Hour)
	te.stdin = strings.NewReader(query)
	r := te.run("--strict", "lifecycle", "get", "--queries-jsonl")
	rec := records(t, r.stdout)[0]
	provenance, _ := rec["source"].(map[string]any)
	if r.code != ExitProblems || rec["outcome"] != "matched" || provenance["stale"] != true || !strings.Contains(r.stderr, "stale") {
		t.Fatalf("stale query: %+v", r)
	}
	mu.Lock()
	defer mu.Unlock()
	if asked != 2 {
		t.Fatalf("source called %d times", asked)
	}
}
