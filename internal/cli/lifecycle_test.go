package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/server"
)

// lifecycleSource is a fake eol.network with invented products. Like the real
// search it finds a product when its ID and vendor hold every word of the
// query, so a query can find a product it does not name.
type lifecycleSource struct {
	mu    sync.Mutex
	asked []string
	down  bool
}

// lifecycleProducts are product ID, name, vendor, status, end of sale and end
// of support.
var lifecycleProducts = [][6]string{
	{"SW-100", "Example 100 switch, 24 ports", "example", "end_of_life", "2015-08-31", "2020-08-31"},
	{"FW-60-K8", "Example 60 firewall, 10 users", "example", "aging", "2022-10-31", "2027-10-31"},
	{"FW-60-K9", "Example 60 firewall, 50 users", "example", "supported", "2027-03-22", "2032-03-21"},
	{"AP-IW-PRO", "Sample in-wall access point", "sample", "legacy", "", ""},
}

func (s *lifecycleSource) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query().Get("q")
	s.asked = append(s.asked, q)
	if s.down {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	words := strings.FieldsFunc(strings.ToUpper(q), func(r rune) bool { return r == ' ' || r == '-' })
	var rows []string
	for _, p := range lifecycleProducts {
		if slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(strings.ToUpper(p[2]+" "+p[0]), word) }) {
			continue
		}
		dates, notes := "", ""
		if p[4] != "" {
			dates = fmt.Sprintf(`"announcement_date":"2015-02-28","end_of_sale_date":%q,"last_date_of_support":%q,`, p[4], p[5])
		} else {
			notes = `"notes":"No longer receives security updates after March 1, 2021.",`
		}
		rows = append(rows, fmt.Sprintf(`{"vendor_slug":%q,"vendor_name":%q,"product_id":%q,"product_name":%q,"product_type":"chassis",
			%s%s"applicable_series":["Series"],"series_slug":"series","lifecycle_status":%q,"replacement_product":"NEW-1",
			"source":{"document_id":"EOL-1","title":"End of sale of the series","fetched_at":"2026-11-07T20:12:53Z"}}`,
			p[2], strings.ToUpper(p[2][:1])+p[2][1:], p[0], p[1], dates, notes, p[3]))
	}
	fmt.Fprintf(w, `{"data":[%s],"families":[],"meta":{"total":%d}}`, strings.Join(rows, ","), len(rows))
}

func (s *lifecycleSource) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.asked)
}

func (s *lifecycleSource) setDown(down bool) {
	s.mu.Lock()
	s.down = down
	s.mu.Unlock()
}

func lifecycleServer(t *testing.T) (*kbServer, *lifecycleSource) {
	t.Helper()
	source := &lifecycleSource{}
	upstream := httptest.NewServer(source)
	t.Cleanup(upstream.Close)
	return newKBServer(t, func(cfg *server.Config) {
		cfg.Lifecycle.Enabled, cfg.Lifecycle.BaseURL = true, upstream.URL
	}), source
}

// advance moves the fixture server's clock.
func (k *kbServer) advance(d time.Duration) {
	k.mu.Lock()
	k.now = k.now.Add(d)
	k.mu.Unlock()
}

// recordPauses makes rate-limit waits instant: each moves the server's clock
// by the time knowledgebase would have waited.
func recordPauses(t *testing.T, k *kbServer) *[]time.Duration {
	t.Helper()
	var waits []time.Duration
	real := lifecyclePause
	lifecyclePause = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		k.advance(d)
		return nil
	}
	t.Cleanup(func() { lifecyclePause = real })
	return &waits
}

func lifecycleGoldenRuns() []goldenRun {
	get := func(args ...string) []string { return append([]string{"lifecycle", "get"}, args...) }
	return []goldenRun{
		{name: "server-lifecycle", args: get("sw-100", "FW-60")},
		{name: "server-lifecycle-tty", args: get("sw-100", "FW-60"), tty: true},
		{name: "server-lifecycle-one-tty", args: get("Example SW-100"), tty: true},
		{name: "server-lifecycle-similar-tty", args: get("AP-PRO"), tty: true},
		{name: "server-lifecycle-none", args: get("SW-900", "SW-100")},
		{name: "server-lifecycle-stdin", args: get(), stdin: "\"SW-100\"\n\nsw-100\n192.0.2.10\nsw01.example.test\nSW-900\n", code: ExitProblems},
	}
}

func lifecycleGoldenOutputs(t *testing.T) map[string][2]string {
	t.Helper()
	k, _ := lifecycleServer(t)
	te := k.clientEnv(t)
	out := map[string][2]string{}
	for _, run := range lifecycleGoldenRuns() {
		// Far enough apart to stay under the source's limit.
		k.advance(2 * time.Minute)
		te.stdin = strings.NewReader(run.stdin)
		te.env.StdoutTTY, te.env.StderrTTY, te.env.Width = run.tty, run.tty, 0
		delete(te.vars, "NO_COLOR")
		if run.tty {
			te.env.Width = 80
			te.vars["NO_COLOR"] = "1"
		}
		r := te.run(run.args...)
		if r.code != run.code {
			t.Fatalf("%s: exit %d, want %d\nstdout:\n%s\nstderr:\n%s", run.name, r.code, run.code, r.stdout, r.stderr)
		}
		mask := strings.NewReplacer(k.url, "@server", te.vars["HOME"], "@home")
		out[run.name] = [2]string{mask.Replace(r.stdout), mask.Replace(r.stderr)}
	}
	return out
}

func TestLifecycleGoldenRuns(t *testing.T) {
	got := lifecycleGoldenOutputs(t)
	for _, run := range lifecycleGoldenRuns() {
		outPath, errPath := goldenFiles(run)
		if os.Getenv("UPDATE_GOLDEN") != "" {
			writeGolden(t, outPath, got[run.name][0])
			writeGolden(t, errPath, got[run.name][1])
		}
		for i, path := range []string{outPath, errPath} {
			if want := readGolden(t, path); got[run.name][i] != want {
				t.Errorf("output differs from %s; rerun with UPDATE_GOLDEN=1 and review the diff\n--- got ---\n%s\n--- want ---\n%s", path, got[run.name][i], want)
			}
		}
	}
}

// lifecycleGoldenFiles are the lifecycle goldens' JSON Lines files.
func lifecycleGoldenFiles() []string {
	var out []string
	for _, run := range lifecycleGoldenRuns() {
		if path, _ := goldenFiles(run); strings.HasSuffix(path, ".jsonl") {
			out = append(out, path)
		}
	}
	return out
}

func TestLifecycleAsksTheSourceOnce(t *testing.T) {
	k, source := lifecycleServer(t)
	te := k.clientEnv(t)
	first := te.run("lifecycle", "get", "SW-100")
	if first.code != ExitOK || first.stderr != "" || len(records(t, first.stdout)) != 1 {
		t.Fatalf("first = %+v", first)
	}
	// Another client, the same question: the server's cache answers, and two
	// runs on the same data are byte-identical.
	second := k.adminEnv(t).run("lifecycle", "get", "SW-100")
	if second != first || source.count() != 1 {
		t.Fatalf("second = %+v after %d requests", second, source.count())
	}
	// The client keeps nothing.
	if _, err := os.Stat(te.cachePath()); !os.IsNotExist(err) {
		t.Fatalf("lifecycle get touched the client cache: %v", err)
	}
}

func TestLifecycleStrictAndStale(t *testing.T) {
	k, source := lifecycleServer(t)
	te := k.clientEnv(t)
	if r := te.run("--strict", "lifecycle", "get", "SW-100"); r.code != ExitOK {
		t.Fatalf("exact match under --strict = %+v", r)
	}
	for _, model := range []string{"FW-60", "SW-900"} {
		if r := te.run("--strict", "lifecycle", "get", model); r.code != ExitProblems {
			t.Errorf("%s under --strict = exit %d, want %d", model, r.code, ExitProblems)
		}
	}
	source.setDown(true)
	k.advance(30 * 24 * time.Hour)
	r := te.run("lifecycle", "get", "SW-100")
	if recs := records(t, r.stdout); r.code != ExitOK || len(recs) != 1 || recs[0]["stale"] != true ||
		!strings.Contains(r.stderr, "this answer is from 2026-11-28") {
		t.Fatalf("stale answer = %+v", r)
	}
	if r = te.run("lifecycle", "get", "SW-200"); r.code != ExitFailed || r.stdout != "" || !strings.Contains(r.stderr, "eol.network did not answer") {
		t.Fatalf("uncached while the source is down = %+v", r)
	}
}

// A list longer than the source's limit is finished, not abandoned.
func TestLifecycleWaitsOutTheLimit(t *testing.T) {
	k, source := lifecycleServer(t)
	waits := recordPauses(t, k)
	var models strings.Builder
	for i := range 25 {
		fmt.Fprintf(&models, "SW-%d\n", 200+i)
	}
	te := k.clientEnv(t)
	te.stdin = strings.NewReader(models.String())
	r := te.run("lifecycle", "get")
	if r.code != ExitOK || len(records(t, r.stdout)) != 25 || source.count() != 25 {
		t.Fatalf("exit %d, %d records, %d requests\n%s", r.code, len(records(t, r.stdout)), source.count(), r.stderr)
	}
	if len(*waits) != 2 || (*waits)[0] != 65*time.Second || strings.Count(r.stderr, "going on in 1m5s") != 2 {
		t.Fatalf("waits = %v\n%s", *waits, r.stderr)
	}
}

func TestLifecycleGivesUpOnALongWait(t *testing.T) {
	answers := 0
	retryAfter := "0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answers++
		if r.URL.Query().Get("q") == "SW-1" {
			fmt.Fprint(w, `{"records":[],"total":0,"fetched_at":"2026-11-28T12:00:00Z"}`)
			return
		}
		w.Header().Set("Retry-After", retryAfter)
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"code":"rate","message":"rate limit exceeded"}}`)
	}))
	defer srv.Close()
	te := newTestEnv(t)
	te.vars["KNOWLEDGEBASE_URL"], te.vars["KNOWLEDGEBASE_TOKEN"] = srv.URL, "kb_abcd1234_"+strings.Repeat("s", 32)
	waited := []time.Duration{}
	real := lifecyclePause
	lifecyclePause = func(_ context.Context, d time.Duration) error { waited = append(waited, d); return nil }
	defer func() { lifecyclePause = real }()

	// Retry-After 0 is a wait rounded down, and too short to mention.
	r := te.run("lifecycle", "get", "SW-1", "SW-2", "SW-3")
	if r.code != ExitFailed || len(waited) != lifecycleMaxTries-1 || waited[0] != time.Second || strings.Contains(r.stderr, "going on in") ||
		!strings.Contains(r.stderr, "stopped after 1 of 3 models") || !strings.Contains(r.stderr, "rate limit exceeded") {
		t.Fatalf("a limit that does not clear = %+v, waited %v", r, waited)
	}
	retryAfter, answers, waited = "43200", 0, nil
	if r = te.run("lifecycle", "get", "SW-2"); r.code != ExitFailed || answers != 1 || len(waited) != 0 || !strings.Contains(r.stderr, "retry after 12h0m0s") {
		t.Fatalf("a wait until midnight = %+v, waited %v", r, waited)
	}
}

func TestLifecycleUsageAndRefusals(t *testing.T) {
	k, source := lifecycleServer(t)
	te := k.clientEnv(t)
	te.env.StdinTTY = true
	if r := te.run("lifecycle", "get"); r.code != ExitUsage || !strings.Contains(r.stderr, "no model") {
		t.Fatalf("no model on a terminal = %+v", r)
	}
	te.env.StdinTTY = false
	if r := te.run("lifecycle", "get", "--vendor", " ", "SW-100"); r.code != ExitUsage {
		t.Fatalf("blank vendor = %+v", r)
	}
	if r := te.run("--offline", "lifecycle", "get", "SW-100"); r.code != ExitFailed || !strings.Contains(r.stderr, "no --offline mode") {
		t.Fatalf("offline = %+v", r)
	}
	// Records hold hosts and findings beside the model: nothing is sent.
	for _, input := range []string{
		`{"host":"sw01","model":"SW-100"}` + "\n",
		"SW-100\n" + `{"host":"sw01","model":"SW-100"}` + "\n",
		`["SW-100"]` + "\n",
	} {
		te.stdin = strings.NewReader(input)
		if r := te.run("lifecycle", "get"); r.code != ExitProblems || !strings.Contains(r.stderr, "jq") {
			t.Errorf("%q = %+v", input, r)
		}
	}
	// A whole scan piped in by mistake is one problem, not one a line.
	te.stdin = strings.NewReader(strings.Repeat(`{"host":"sw01","model":"SW-100"}`+"\n", 50))
	if r := te.run("lifecycle", "get"); len(records(t, r.stdout)) != 1 || !strings.Contains(r.stderr, "jq .model") {
		t.Fatalf("50 records = %+v", r)
	}
	if source.count() != 0 {
		t.Fatalf("the source was asked %v", source.asked)
	}
	te.stdin = strings.NewReader("")
	if r := te.run("lifecycle", "get"); r.code != ExitOK || r.stdout != "" || r.stderr != "" {
		t.Fatalf("empty input = %+v", r)
	}
	if r := te.run("lifecycle", "get", "--vendor", "Example", "SW-100"); r.code != ExitOK || len(records(t, r.stdout)) != 1 {
		t.Fatalf("with a vendor = %+v", r)
	}
	if r := te.run("lifecycle", "get", "--vendor", "exmaple", "SW-100"); r.code != ExitProblems || !strings.Contains(r.stderr, `no vendor "exmaple"`) {
		t.Fatalf("with a misspelt vendor = %+v", r)
	}
}

// A server with lookups off and one too old to have them look the same.
func TestLifecycleNotOffered(t *testing.T) {
	old := httptest.NewServer(http.NotFoundHandler())
	defer old.Close()
	te := newTestEnv(t)
	te.vars["KNOWLEDGEBASE_URL"], te.vars["KNOWLEDGEBASE_TOKEN"] = old.URL, "kb_abcd1234_"+strings.Repeat("s", 32)
	for name, r := range map[string]result{
		"off": newKBServer(t).clientEnv(t).run("lifecycle", "get", "SW-100"),
		"old": te.run("lifecycle", "get", "SW-100"),
	} {
		if r.code != ExitFailed || r.stdout != "" || !strings.Contains(r.stderr, "does not offer lifecycle lookups") {
			t.Errorf("%s = %+v", name, r)
		}
	}
}
