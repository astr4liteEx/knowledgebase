package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

const (
	sourceName = domain.LifecycleSourceName
	sourceURL  = "https://eol.network"

	// DefaultUserAgent says what the request is for and nothing about who
	// runs the server. The source asks for a project name and a contact;
	// what to disclose is the operator's choice (lifecycle.user_agent).
	DefaultUserAgent = "lifecycle-lookup/1.0"

	// pageSize is the most products one query returns, and the source's own
	// default. knowledgebase never asks for a second page: a query with more products
	// than this needs narrowing, not a copy of the source's data.
	pageSize = 50

	// A row can be tens of kilobytes, nearly all of it CVE text knowledgebase drops.
	maxResponse    = 16 << 20
	maxErrorBody   = 64 << 10
	requestTimeout = 15 * time.Second
)

// Bounds on the text kept from the source.
const (
	maxProductID = 200
	maxName      = 300
	maxNotes     = 1000
	maxWord      = 64
	maxSeries    = 20
)

// The source's error codes knowledgebase acts on; its documentation calls them stable.
const (
	codeBadUserAgent   = "bad_user_agent"
	codeQuotaExhausted = "quota_exhausted"
)

// refusal is a non-2xx answer. Code is the source's error code, or empty when
// it gave none knowledgebase can repeat safely.
type refusal struct {
	status     int
	code       string
	retryAfter time.Duration
}

func (e *refusal) Error() string { return "the source refused the request" }

var errUnexpected = errors.New("the source's answer is not the expected JSON")

// search asks the source one question. It returns the products in the source's
// order, best first, and how many it has in all.
func (s *Service) search(ctx context.Context, q Query) ([]domain.Lifecycle, int, error) {
	values := url.Values{"q": {q.Text}, "per_page": {strconv.Itoa(pageSize)}}
	if q.Vendor != "" {
		values.Set("vendor", q.Vendor)
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+"/api/v1/search?"+values.Encode(), nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", s.userAgent)
	if s.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.apiKey)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, readRefusal(resp)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, 0, err
	}
	if len(body) > maxResponse {
		return nil, 0, errUnexpected
	}
	var page struct {
		Data []json.RawMessage `json:"data"`
		Meta struct {
			Total int `json:"total"`
		} `json:"meta"`
	}
	if json.Unmarshal(body, &page) != nil || page.Data == nil {
		return nil, 0, errUnexpected
	}
	records := make([]domain.Lifecycle, 0, len(page.Data))
	for _, raw := range page.Data[:min(len(page.Data), pageSize)] {
		if rec, ok := readRow(raw); ok {
			records = append(records, rec)
		}
	}
	// Rows knowledgebase can read none of are a changed format, not an empty answer,
	// which would be cached as "no record".
	if len(records) == 0 && len(page.Data) > 0 {
		return nil, 0, errUnexpected
	}
	return records, max(page.Meta.Total, len(records)), nil
}

func readRefusal(resp *http.Response) *refusal {
	e := &refusal{status: resp.StatusCode}
	if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
		e.retryAfter = time.Duration(min(n, 24*60*60)) * time.Second
	}
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if json.Unmarshal(body, &envelope) == nil && word.MatchString(envelope.Error.Code) {
		e.code = envelope.Error.Code
	}
	return e
}

// text is a member that should be a string. The source compiles some 240
// vendors' pages, so an optional member of another type is read as absent
// instead of failing the whole answer.
type text string

func (t *text) UnmarshalJSON(data []byte) error {
	var s string
	if json.Unmarshal(data, &s) == nil {
		*t = text(s)
	}
	return nil
}

// row is the part of the source's product record knowledgebase uses. The names are what
// the API sends, which is not quite what its documentation lists.
//
// known_exploited_cves is left out on purpose. The source attaches those CVEs
// by vendor or by a product pattern, not by product, so an SRX firewall
// carries a CVE that only affects EX switches.
type row struct {
	Vendor       text            `json:"vendor_slug"`
	VendorName   text            `json:"vendor_name"`
	ProductID    text            `json:"product_id"`
	Name         text            `json:"product_name"`
	Type         text            `json:"product_type"`
	Series       json.RawMessage `json:"applicable_series"`
	SeriesSlug   text            `json:"series_slug"`
	Status       text            `json:"lifecycle_status"`
	Announced    text            `json:"announcement_date"`
	EndOfSale    text            `json:"end_of_sale_date"`
	EndOfSW      text            `json:"end_of_sw_maintenance_date"`
	EndOfVuln    text            `json:"end_of_vuln_security_support_date"`
	EndOfSupport text            `json:"last_date_of_support"`
	Replacement  text            `json:"replacement_product"`
	Notes        text            `json:"notes"`
	Source       json.RawMessage `json:"source"`
	Extra        json.RawMessage `json:"extra"`
}

var (
	word       = regexp.MustCompile(`^[a-z_]{1,40}$`)
	slug       = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)
	seriesSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,199}$`)
)

// readRow turns one of the source's rows into a record, without the members
// that depend on the query or the clock. It refuses a row without a usable
// vendor and product ID.
func readRow(raw json.RawMessage) (domain.Lifecycle, bool) {
	var r row
	if json.Unmarshal(raw, &r) != nil {
		return domain.Lifecycle{}, false
	}
	id := clean(string(r.ProductID))
	if id == "" || utf8.RuneCountInString(id) > maxProductID || !slug.MatchString(string(r.Vendor)) {
		return domain.Lifecycle{}, false
	}
	var source struct {
		Document  text `json:"document_id"`
		Title     text `json:"title"`
		FetchedAt text `json:"fetched_at"`
	}
	var extra struct {
		Replacement text `json:"replacement_product"`
	}
	var series []text
	// These stay empty when the source sends another shape.
	_ = json.Unmarshal(r.Source, &source)
	_ = json.Unmarshal(r.Extra, &extra)
	_ = json.Unmarshal(r.Series, &series)

	rec := domain.Lifecycle{
		Kind: domain.KindLifecycle, SchemaVersion: domain.SchemaVersion,
		Vendor: string(r.Vendor), VendorName: clip(r.VendorName, maxWord), ProductID: id,
		Name: clip(r.Name, maxName), ProductType: clip(r.Type, maxWord),
		Status:    status(r.Status),
		Announced: date(r.Announced), EndOfSale: date(r.EndOfSale),
		EndOfSoftwareMaintenance: date(r.EndOfSW), EndOfSecuritySupport: date(r.EndOfVuln),
		EndOfSupport: date(r.EndOfSupport),
		Replacement:  clip(r.Replacement, maxName), Notes: clip(r.Notes, maxNotes),
		Source: domain.LifecycleSource{
			Name: sourceName, URL: pageURL(string(r.Vendor), string(r.SeriesSlug), id),
			Document: clip(source.Document, maxWord), Title: clip(source.Title, maxName),
		},
	}
	if rec.Replacement == "" {
		rec.Replacement = clip(extra.Replacement, maxName)
	}
	if rec.Source.Title == rec.ProductID || rec.Source.Title == rec.Name {
		// A vendor with one table for everything has no notice to name.
		rec.Source.Title = ""
	}
	for _, name := range series[:min(len(series), maxSeries)] {
		if name := clip(name, maxName); name != "" {
			rec.Series = append(rec.Series, name)
		}
	}
	if t, err := time.Parse(time.RFC3339, string(source.FetchedAt)); err == nil {
		rec.Source.CollectedAt = t.UTC().Format(time.RFC3339)
	}
	if rec.Vendor == "fortinet" {
		// For Fortinet the source files the Last Service Extension Date
		// here: the last day to extend a support contract, a year before
		// support ends. It says nothing about software maintenance.
		rec.EndOfSoftwareMaintenance = ""
	}
	return rec, true
}

// status is the source's word. aging and approaching_eol only say how near the
// support date is, which the date says better and a cache would get wrong.
func status(t text) string {
	switch s := string(t); {
	case s == "aging" || s == "approaching_eol":
		return domain.LifecycleSupported
	case word.MatchString(s):
		return s
	}
	return domain.LifecycleUnknown
}

func date(t text) string {
	if _, err := time.Parse(time.DateOnly, string(t)); err != nil {
		return ""
	}
	return string(t)
}

// clean makes the source's text one printable line.
func clean(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
}

// clip is clean text of at most n characters, ending in … when it was cut.
func clip(t text, n int) string {
	s := clean(string(t))
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
}

// pageURL is the source's page for a product, which cites the vendor's notice.
// A slash in a product ID stays a slash in the path.
func pageURL(vendor, series, id string) string {
	if !seriesSlug.MatchString(series) {
		return sourceURL + "/" + vendor
	}
	parts := strings.Split(id, "/")
	for i, part := range parts {
		parts[i] = strings.ReplaceAll(url.QueryEscape(part), "+", "%20")
	}
	return sourceURL + "/" + vendor + "/" + series + "/" + strings.Join(parts, "/")
}
