package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

var testNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

// switchRow is a row as the source sends one, with invented content: the
// members knowledgebase reads, some it does not, and the bulky CVE text it drops.
const switchRow = `{
  "vendor": "example", "vendor_slug": "example", "vendor_name": "Example",
  "product_id": "SW-100/24", "product_name": "Example 100 switch, 24 ports",
  "category": "hardware", "product_type": "chassis",
  "applicable_series": ["SW-100 series"], "series_slug": "sw-100-series",
  "announcement_date": "2021-05-01", "end_of_sale_date": "2022-05-01", "last_order_date": "2022-05-01",
  "end_of_sw_maintenance_date": "2023-05-01", "end_of_vuln_security_support_date": "2027-04-01",
  "last_date_of_support": "2027-05-01", "replacement_product": "SW-200/24",
  "lifecycle_status": "approaching_eol", "is_generic_name": false,
  "source": {"document_id": "EOL-1", "title": "End of sale of the Example 100 series",
    "fetched_at": "2026-11-07T21:12:53+01:00", "content_sha256": "00"},
  "extra": {"description": "Example", "last_ship_date": "2022-07-30"},
  "known_exploited_cves": [{"cveID": "CVE-2026-0001", "product": "Example OS", "_correlations": [{"all": true}]}]
}`

// fake is the source: it answers each query with the rows set for it and
// counts what it is asked.
type fake struct {
	t      *testing.T
	server *httptest.Server

	mu       sync.Mutex
	requests []*http.Request
	rows     map[string][]string
	totals   map[string]int
	// answer, when set, replaces the rows.
	answer http.HandlerFunc
}

func newFake(t *testing.T) *fake {
	f := &fake{t: t, rows: map[string][]string{}, totals: map[string]int{}}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r)
		answer, rows := f.answer, f.rows[r.URL.Query().Get("q")]
		total, ok := f.totals[r.URL.Query().Get("q")]
		f.mu.Unlock()
		if answer != nil {
			answer(w, r)
			return
		}
		if !ok {
			total = len(rows)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"data":[%s],"families":[],"meta":{"total":%d,"family_count":0,"page":1,"per_page":50}}`,
			strings.Join(rows, ","), total)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fake) asked() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// fail makes the source refuse with an error code; an empty code is a bare
// status, as something in front of it would send.
func (f *fake) fail(status int, code, retryAfter string) {
	f.set(func(w http.ResponseWriter, _ *http.Request) {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(status)
		if code != "" {
			fmt.Fprintf(w, `{"error":{"code":%q,"message":"no"}}`, code)
		}
	})
}

func (f *fake) set(answer http.HandlerFunc) {
	f.mu.Lock()
	f.answer = answer
	f.mu.Unlock()
}

// world is a service over an empty store and the fake source, with a clock the
// test moves.
type world struct {
	*Service
	t     *testing.T
	fake  *fake
	store *store.Store
	log   *bytes.Buffer
	now   time.Time
}

func newWorld(t *testing.T, opts Options) *world {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	w := &world{t: t, fake: newFake(t), store: st, log: &bytes.Buffer{}, now: testNow}
	opts.BaseURL = w.fake.server.URL
	opts.Logger = slog.New(slog.NewTextHandler(w.log, nil))
	w.Service = New(st, opts)
	w.Now = func() time.Time { return w.now }
	return w
}

func (w *world) ask(text string) (*Answer, error) { return w.askVendor(text, "") }

func (w *world) askVendor(text, vendor string) (*Answer, error) {
	w.t.Helper()
	q, err := ParseQuery(text, vendor)
	if err != nil {
		w.t.Fatal(err)
	}
	return w.Lookup(context.Background(), q)
}

func (w *world) must(text string) *Answer {
	w.t.Helper()
	answer, err := w.ask(text)
	if err != nil {
		w.t.Fatalf("%s: %v", text, err)
	}
	return answer
}

func unavailable(t *testing.T, err error) *UnavailableError {
	t.Helper()
	var e *UnavailableError
	if !errors.As(err, &e) {
		t.Fatalf("error = %v, want an UnavailableError", err)
	}
	return e
}

func TestLookupReadsTheSourceRow(t *testing.T) {
	w := newWorld(t, Options{})
	w.fake.rows["sw-100/24"] = []string{switchRow}
	got := w.must("sw-100/24")
	want := domain.Lifecycle{
		Kind: domain.KindLifecycle, SchemaVersion: domain.SchemaVersion,
		Query: "sw-100/24", Match: domain.LifecycleExact,
		Vendor: "example", VendorName: "Example", ProductID: "SW-100/24",
		Name: "Example 100 switch, 24 ports", ProductType: "chassis", Series: []string{"SW-100 series"},
		Status: "end_of_sale", Announced: "2021-05-01", EndOfSale: "2022-05-01",
		EndOfSoftwareMaintenance: "2023-05-01", EndOfSecuritySupport: "2027-04-01", EndOfSupport: "2027-05-01",
		Replacement: "SW-200/24",
		Source: domain.LifecycleSource{
			Name: "eol.network", URL: "https://eol.network/example/sw-100-series/SW-100/24",
			Document: "EOL-1", Title: "End of sale of the Example 100 series", CollectedAt: "2026-11-07T20:12:53Z",
		},
		FetchedAt: "2026-12-08T12:00:00Z",
	}
	if len(got.Records) != 1 || got.Total != 1 || got.Stale || !got.FetchedAt.Equal(testNow) {
		t.Fatalf("answer = %+v", got)
	}
	gotJSON, _ := json.Marshal(got.Records[0])
	wantJSON, _ := json.Marshal(want)
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("record\n got %s\nwant %s", gotJSON, wantJSON)
	}
}

func TestRequestSaysOnlyWhatItMust(t *testing.T) {
	w := newWorld(t, Options{})
	w.must("Example SW 100")
	r := w.fake.requests[0]
	if r.Method != http.MethodGet || r.URL.Path != "/api/v1/search" || r.URL.RawQuery != "per_page=50&q=Example+SW+100" {
		t.Fatalf("request = %s %s", r.Method, r.URL)
	}
	if r.Header.Get("User-Agent") != DefaultUserAgent || r.Header.Get("Authorization") != "" {
		t.Fatalf("headers = %v", r.Header)
	}
	// The default identifies neither the software nor who runs it.
	if strings.Contains(strings.ToLower(DefaultUserAgent), "knowledgebase") {
		t.Fatalf("the default user agent names the deployment: %q", DefaultUserAgent)
	}

	keyed := newWorld(t, Options{UserAgent: "inventory-check (+https://ops.example.test)", APIKey: "eol_test"})
	if _, err := keyed.askVendor("SW-100", "Example"); err != nil {
		t.Fatal(err)
	}
	r = keyed.fake.requests[0]
	if r.URL.Query().Get("vendor") != "example" || r.Header.Get("Authorization") != "Bearer eol_test" ||
		r.Header.Get("User-Agent") != "inventory-check (+https://ops.example.test)" {
		t.Fatalf("keyed request = %s, %v", r.URL, r.Header)
	}
}

func TestSimilarProductsAreMarked(t *testing.T) {
	w := newWorld(t, Options{})
	w.fake.rows["SW-100"] = []string{switchRow, strings.ReplaceAll(switchRow, "SW-100/24", "SW-100/48")}
	w.fake.totals["SW-100"] = 73
	got := w.must("SW-100")
	if len(got.Records) != 2 || got.Total != 73 {
		t.Fatalf("%d records of %d, want 2 of 73", len(got.Records), got.Total)
	}
	for _, rec := range got.Records {
		if rec.Match != domain.LifecycleSimilar {
			t.Errorf("%s is %s, want similar", rec.ProductID, rec.Match)
		}
	}
	// The exact product stands alone, whatever else the search found.
	w.fake.rows["SW-100/48"] = []string{strings.ReplaceAll(switchRow, "SW-100/24", "SW-100/48"), switchRow}
	got = w.must("SW-100/48")
	if len(got.Records) != 1 || got.Total != 1 || got.Records[0].ProductID != "SW-100/48" || got.Records[0].Match != domain.LifecycleExact {
		t.Fatalf("answer = %+v", got)
	}
}

func TestAnswersAreCached(t *testing.T) {
	w := newWorld(t, Options{})
	w.fake.rows["SW-100/24"] = []string{switchRow}
	w.must("SW-100/24")
	w.now = w.now.Add(MaxAge)
	// The same question in other words of the same letters, a week later.
	got := w.must(" sw-100/24 ")
	if w.fake.asked() != 1 {
		t.Fatalf("the source was asked %d times, want once", w.fake.asked())
	}
	if got.Stale || got.Records[0].Query != "sw-100/24" || got.Records[0].FetchedAt != "2026-12-08T12:00:00Z" {
		t.Fatalf("cached answer = %+v", got)
	}
	// Having no record is an answer, and is cached like one.
	if none := w.must("SW-900"); len(none.Records) != 0 || none.Total != 0 {
		t.Fatalf("unknown product = %+v", none)
	}
	w.must("SW-900")
	if w.fake.asked() != 2 {
		t.Fatalf("the source was asked %d times, want twice", w.fake.asked())
	}
	// A vendor makes it another question.
	if _, err := w.askVendor("SW-100/24", "example"); err != nil || w.fake.asked() != 3 {
		t.Fatalf("with a vendor: %v, asked %d times", err, w.fake.asked())
	}
	// Past its age the source is asked again, and the new answer kept.
	w.now = testNow.Add(MaxAge + time.Second)
	w.fake.rows["sw-100/24"] = []string{strings.Replace(switchRow, "2027-05-01", "2028-05-01", 1)}
	for range 2 {
		if got = w.must("sw-100/24"); got.Stale || got.Records[0].EndOfSupport != "2028-05-01" {
			t.Fatalf("refreshed answer = %+v", got)
		}
	}
	if w.fake.asked() != 4 {
		t.Fatalf("the source was asked %d times, want 4", w.fake.asked())
	}
}

// A cached record must not claim support that has ended since it was fetched.
func TestCachedStatusFollowsTheClock(t *testing.T) {
	w := newWorld(t, Options{})
	w.fake.rows["SW-100/24"] = []string{strings.Replace(switchRow, "2027-05-01", "2026-12-10", 1)}
	if got := w.must("SW-100/24").Records[0].Status; got != "end_of_sale" {
		t.Fatalf("status = %s, want end_of_sale", got)
	}
	w.now = w.now.Add(3 * 24 * time.Hour)
	if got := w.must("SW-100/24").Records[0].Status; got != "end_of_life" || w.fake.asked() != 1 {
		t.Fatalf("status three days later = %s after %d requests, want end_of_life from the cache", got, w.fake.asked())
	}
}

func TestStaleAnswerBeatsNone(t *testing.T) {
	w := newWorld(t, Options{})
	w.fake.rows["SW-100/24"] = []string{switchRow}
	w.must("SW-100/24")
	w.now = w.now.Add(30 * 24 * time.Hour)
	w.fake.fail(http.StatusServiceUnavailable, "db_unavailable", "")
	got := w.must("SW-100/24")
	if !got.Stale || !got.Records[0].Stale || got.Records[0].FetchedAt != "2026-12-08T12:00:00Z" {
		t.Fatalf("answer while the source is down = %+v", got)
	}
	if e := unavailable(t, second(w.ask("SW-200"))); e.Limited || e.RetryAfter != failurePause {
		t.Fatalf("uncached query while the source is down = %+v", e)
	}
	// The outage cost one request, not one per query.
	if w.fake.asked() != 2 {
		t.Fatalf("the source was asked %d times, want 2", w.fake.asked())
	}
	w.fake.set(nil)
	w.now = w.now.Add(failurePause)
	if got := w.must("SW-100/24"); got.Stale {
		t.Fatal("the answer is still stale after the source came back")
	}
}

func second(_ *Answer, err error) error { return err }

func TestServerStaysUnderTheSourceLimit(t *testing.T) {
	for _, c := range []struct {
		name  string
		opts  Options
		limit int
	}{{"keyless", Options{}, 10}, {"with a key", Options{APIKey: "eol_test"}, 60}} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, c.opts)
			for i := range c.limit {
				w.must(fmt.Sprintf("SW-%d", 100+i))
				w.now = w.now.Add(500 * time.Millisecond)
			}
			e := unavailable(t, second(w.ask("SW-900")))
			want := window - time.Duration(c.limit)*500*time.Millisecond
			if !e.Limited || e.RetryAfter != want || w.fake.asked() != c.limit {
				t.Fatalf("query past the limit = %+v after %d requests, want a %s wait", e, w.fake.asked(), want)
			}
			// What is cached costs nothing.
			w.must("SW-100")
			w.now = w.now.Add(e.RetryAfter - time.Millisecond)
			unavailable(t, second(w.ask("SW-900")))
			w.now = w.now.Add(time.Millisecond)
			w.must("SW-900")
			if w.fake.asked() != c.limit+1 {
				t.Fatalf("the source was asked %d times, want %d", w.fake.asked(), c.limit+1)
			}
		})
	}
}

func TestSourceRefusals(t *testing.T) {
	for _, c := range []struct {
		name, code, retryAfter string
		status                 int
		limited                bool
		wait                   time.Duration
		message                string
	}{
		{"rate limit with a time", "rate_limit_ip", "42", 429, true, 42 * time.Second, "limiting requests"},
		{"rate limit without one", "rate_limit_minute", "", 429, true, time.Minute, "limiting requests"},
		{"daily quota", "quota_exhausted", "", 429, true, 12 * time.Hour, "daily quota"},
		{"absurd wait", "rate_limit_minute", "999999999", 429, true, 24 * time.Hour, "limiting requests"},
		{"bad key", "invalid_key", "", 401, false, time.Minute, "refused this server"},
		{"unverified account", "email_unverified", "", 403, false, time.Minute, "refused this server"},
		{"refused user agent", "bad_user_agent", "", 400, false, time.Minute, "refused this server"},
		{"database away", "db_unavailable", "7", 503, false, 7 * time.Second, "did not answer"},
		{"proxy error", "", "", 502, false, 30 * time.Second, "did not answer"},
		{"hostile code", "x\ninjected=1", "", 500, false, 30 * time.Second, "did not answer"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, Options{APIKey: "eol_test_secret"})
			w.fake.fail(c.status, c.code, c.retryAfter)
			e := unavailable(t, second(w.ask("SW-100")))
			if e.Limited != c.limited || e.RetryAfter != c.wait || !strings.Contains(e.Message, c.message) {
				t.Fatalf("error = %+v, want limited %t, %s, %q", e, c.limited, c.wait, c.message)
			}
			// The pause is the server's, not one query's, and it runs down.
			w.now = w.now.Add(time.Second)
			again := unavailable(t, second(w.ask("SW-200")))
			if again.RetryAfter != c.wait-time.Second || again.Message != e.Message || w.fake.asked() != 1 {
				t.Fatalf("during the pause = %+v after %d requests", again, w.fake.asked())
			}
			w.fake.set(nil)
			w.now = w.now.Add(c.wait)
			w.must("SW-100")
			log := w.log.String()
			if !strings.Contains(log, "lifecycle source failed") || strings.Contains(log, "SW-100") ||
				strings.Contains(log, "eol_test_secret") || strings.Contains(log, "injected") {
				t.Fatalf("log = %s", log)
			}
		})
	}
}

// One query the source rejects says nothing about the next.
func TestRejectedQueryPausesNothing(t *testing.T) {
	w := newWorld(t, Options{})
	w.fake.fail(http.StatusBadRequest, "query_too_short", "")
	_, err := w.ask("éé")
	var input *InputError
	if !errors.As(err, &input) {
		t.Fatalf("error = %v, want an InputError", err)
	}
	w.fake.set(nil)
	w.must("SW-100")
}

// The source drops a vendor it does not know and searches them all, so a typo
// would answer with another vendor's dates.
func TestUnknownVendorIsRefused(t *testing.T) {
	w := newWorld(t, Options{})
	w.fake.rows["SW-100/24"] = []string{switchRow}
	_, err := w.askVendor("SW-100/24", "exmaple")
	var input *InputError
	if !errors.As(err, &input) || !strings.Contains(err.Error(), `"exmaple"`) {
		t.Fatalf("error = %v, want an InputError naming the vendor", err)
	}
	if _, err := w.store.LifecycleAnswer(context.Background(), "sw-100/24", "exmaple"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the refused query was cached: %v", err)
	}
	if got, err := w.askVendor("SW-100/24", "example"); err != nil || len(got.Records) != 1 {
		t.Fatalf("right vendor = %+v, %v", got, err)
	}
}

func TestUnreadableAnswersAreNotCached(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":           `<html>checking your browser</html>`,
		"no data":            `{"meta":{"total":0}}`,
		"null data":          `{"data":null,"meta":{"total":0}}`,
		"rows without an ID": `{"data":[{"vendor_slug":"example"},{"sku":"SW-100"}],"meta":{"total":2}}`,
		"too large":          `{"data":["` + strings.Repeat("x", maxResponse) + `"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, Options{})
			w.fake.set(func(rw http.ResponseWriter, _ *http.Request) { _, _ = rw.Write([]byte(body)) })
			if e := unavailable(t, second(w.ask("SW-100"))); !strings.Contains(e.Message, "cannot read") {
				t.Fatalf("error = %+v", e)
			}
			if _, err := w.store.LifecycleAnswer(context.Background(), "sw-100", ""); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("an unreadable answer was cached: %v", err)
			}
		})
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	w := newWorld(t, Options{APIKey: "eol_test"})
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer other.Close()
	w.fake.set(func(rw http.ResponseWriter, r *http.Request) { http.Redirect(rw, r, other.URL, http.StatusFound) })
	unavailable(t, second(w.ask("SW-100")))
	if reached {
		t.Fatal("the key went to another host")
	}
}

// Members of an unexpected type are left out; they do not lose the record.
func TestRowsAreReadLeniently(t *testing.T) {
	rec, ok := readRow(json.RawMessage(`{"vendor_slug":"example","vendor_name":["x"],"product_id":" SW-1 \u001b[31m","product_name":7,
		"applicable_series":"SW","series_slug":"../../x","lifecycle_status":"End Of Life!","end_of_sale_date":"May 2022",
		"last_date_of_support":"2022-13-45","announcement_date":null,"source":[],"extra":{"replacement_product":"SW-2"},
		"notes":"` + strings.Repeat("n", maxNotes+50) + `"}`))
	if !ok {
		t.Fatal("the row was refused")
	}
	if rec.ProductID != "SW-1 [31m" || rec.VendorName != "" || rec.Name != "" || rec.Series != nil || rec.Status != "unknown" ||
		rec.EndOfSale != "" || rec.EndOfSupport != "" || rec.Announced != "" || rec.Source.Document != "" {
		t.Fatalf("record = %+v", rec)
	}
	if rec.Replacement != "SW-2" || len([]rune(rec.Notes)) != maxNotes || !strings.HasSuffix(rec.Notes, "…") {
		t.Fatalf("replacement %q, notes of %d characters", rec.Replacement, len([]rune(rec.Notes)))
	}
	if rec.Source.URL != "https://eol.network/example" {
		t.Fatalf("a bad series gave the URL %s", rec.Source.URL)
	}
	for _, bad := range []string{`[]`, `{}`, `{"vendor_slug":"example"}`, `{"vendor_slug":"../x","product_id":"SW-1"}`,
		`{"vendor_slug":"example","product_id":"` + strings.Repeat("x", maxProductID+1) + `"}`} {
		if _, ok := readRow(json.RawMessage(bad)); ok {
			t.Errorf("accepted %.60s", bad)
		}
	}
}

// Where a vendor has no notice per product, the source repeats the product.
func TestNoticeTitleThatIsTheProductIsDropped(t *testing.T) {
	raw := `{"vendor_slug":"example","product_id":"FW-60","product_name":"Firewall 60","source":{"title":%q}}`
	for title, want := range map[string]string{"FW-60": "", "Firewall 60": "", "End of sale of the FW-60": "End of sale of the FW-60"} {
		if rec, ok := readRow(json.RawMessage(fmt.Sprintf(raw, title))); !ok || rec.Source.Title != want {
			t.Errorf("title %q became %q, want %q", title, rec.Source.Title, want)
		}
	}
}

// The source files Fortinet's Last Service Extension Date, a contract date, as
// the end of software maintenance.
func TestFortinetServiceDateIsDropped(t *testing.T) {
	raw := `{"vendor_slug":%q,"product_id":"FW-60","end_of_sale_date":"2021-12-29","end_of_sw_maintenance_date":"2025-12-29","last_date_of_support":"2026-12-29"}`
	fortinet, _ := readRow(json.RawMessage(fmt.Sprintf(raw, "fortinet")))
	other, _ := readRow(json.RawMessage(fmt.Sprintf(raw, "example")))
	if fortinet.EndOfSoftwareMaintenance != "" || fortinet.EndOfSupport != "2026-12-29" {
		t.Fatalf("fortinet record = %+v", fortinet)
	}
	if other.EndOfSoftwareMaintenance != "2025-12-29" {
		t.Fatalf("other vendor's record = %+v", other)
	}
}

func TestPageURL(t *testing.T) {
	for id, want := range map[string]string{
		"WS-C2960X-48FPD-L":  "/v/s/WS-C2960X-48FPD-L",
		"WS-C2960X-48FPDL++": "/v/s/WS-C2960X-48FPDL%2B%2B",
		"ISR4331/K9":         "/v/s/ISR4331/K9",
		"KIT=":               "/v/s/KIT%3D",
		"A B?x#y":            "/v/s/A%20B%3Fx%23y",
	} {
		got := pageURL("v", "s", id)
		if got != sourceURL+want {
			t.Errorf("pageURL(%q) = %s, want %s", id, got, want)
		}
		if u, err := url.Parse(got); err != nil || u.Path != "/v/s/"+id {
			t.Errorf("%s does not name %q: %v", got, id, err)
		}
	}
}

// Many clients asking one uncached question make one request.
func TestConcurrentLookupsShareOneRequest(t *testing.T) {
	w := newWorld(t, Options{})
	w.fake.rows["SW-100/24"] = []string{switchRow}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if got, err := w.Lookup(context.Background(), Query{Text: "SW-100/24"}); err != nil || len(got.Records) != 1 {
				t.Errorf("lookup = %+v, %v", got, err)
			}
		})
	}
	wg.Wait()
	if w.fake.asked() != 1 {
		t.Fatalf("the source was asked %d times, want once", w.fake.asked())
	}
}

func TestClientThatLeaves(t *testing.T) {
	w := newWorld(t, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	started, release := make(chan struct{}), make(chan struct{})
	w.fake.set(func(rw http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		fmt.Fprintf(rw, `{"data":[%s],"meta":{"total":1}}`, switchRow)
	})
	done := make(chan error, 1)
	go func() {
		_, err := w.Lookup(ctx, Query{Text: "SW-100/24"})
		done <- err
	}()
	<-started
	// One that leaves while it waits its turn costs the source nothing.
	waiting, leave := context.WithCancel(context.Background())
	gone := make(chan error, 1)
	go func() {
		_, err := w.Lookup(waiting, Query{Text: "SW-200"})
		gone <- err
	}()
	leave()
	if err := <-gone; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting client's error = %v", err)
	}
	// One that leaves mid-request still leaves its answer for the next.
	cancel()
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("asking client's error = %v", err)
	}
	w.fake.set(nil)
	if got := w.must("SW-100/24"); len(got.Records) != 1 || w.fake.asked() != 1 {
		t.Fatalf("answer = %+v after %d requests", got, w.fake.asked())
	}
}
