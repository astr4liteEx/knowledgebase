package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

const (
	softwareSourceURL = "https://endoflife.date"
	softwareMaxBody   = 32 << 20
	softwareTimeout   = 25 * time.Second
)

// SoftwareService keeps one complete endoflife.date dataset. Requests to the
// source never contain software queries. The gate serialises refresh and
// protects the parsed in-memory copy and backoff.
type SoftwareService struct {
	Now           func() time.Time
	store         *store.Store
	log           *slog.Logger
	http          *http.Client
	baseURL       string
	userAgent     string
	gate          chan struct{}
	loaded        bool
	aliasesLoaded bool
	aliases       []domain.LifecycleAlias
	dataset       *softwareDataset
	fetched       time.Time
	paused        time.Time
}

func NewSoftware(st *store.Store, opts Options) *SoftwareService {
	base := strings.TrimRight(opts.BaseURL, "/")
	if base == "" {
		base = softwareSourceURL
	}
	ua := opts.UserAgent
	if ua == "" {
		ua = DefaultUserAgent
	}
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &SoftwareService{
		Now: time.Now, store: st, baseURL: base, userAgent: ua, log: log,
		gate: make(chan struct{}, 1),
		http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

type softwareDataset struct {
	SchemaVersion string            `json:"schema_version"`
	GeneratedAt   string            `json:"generated_at"`
	Total         int               `json:"total"`
	Products      []softwareProduct `json:"result"`
}

type softwareProduct struct {
	Name        string                     `json:"name"`
	Label       string                     `json:"label"`
	Identifiers []softwareIdentifier       `json:"identifiers"`
	Labels      map[string]json.RawMessage `json:"labels"`
	Releases    []softwareRelease          `json:"releases"`
}

type softwareIdentifier struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	// Local marks an identifier added from knowledgebase's alias table rather than one
	// the source supplied. It lets an answer say that an alias resolved it.
	Local bool `json:"-"`
}

type softwareRelease map[string]json.RawMessage

func rawString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}

var sourceVersion = regexp.MustCompile(`^1\.[0-9]+\.[0-9]+$`)

var evidenceFields = []string{
	"releaseDate", "isLts", "ltsFrom", "isEoas", "eoasFrom", "isEol", "eolFrom",
	"isDiscontinued", "discontinuedFrom", "isEoes", "eoesFrom", "isMaintained", "latest",
}

// parseDataset validates all the fields used for matching and evidence before
// a dataset can replace the working cache. Unknown fields are ignored, as
// minor API versions may add fields; a different major version is refused.
func parseDataset(data []byte) (*softwareDataset, error) {
	var d softwareDataset
	if json.Unmarshal(data, &d) != nil || !sourceVersion.MatchString(d.SchemaVersion) ||
		len(d.Products) == 0 || d.Total != len(d.Products) {
		return nil, errUnexpected
	}
	if _, err := time.Parse(time.RFC3339, d.GeneratedAt); err != nil {
		return nil, errUnexpected
	}
	seen := map[string]bool{}
	for _, p := range d.Products {
		if !productIDPattern.MatchString(p.Name) || seen[p.Name] || p.Label == "" || len(p.Label) > 1000 ||
			p.Identifiers == nil || p.Labels == nil || len(p.Releases) == 0 {
			return nil, errUnexpected
		}
		seen[p.Name] = true
		for _, ident := range p.Identifiers {
			if ident.Type == "" || ident.ID == "" || len(ident.ID) > 2048 {
				return nil, errUnexpected
			}
		}
		for _, key := range []string{"eoas", "eol", "eoes", "discontinued"} {
			raw, ok := p.Labels[key]
			if !ok || !nullableString(raw, false) {
				return nil, errUnexpected
			}
		}
		for _, raw := range p.Labels {
			if !nullableString(raw, false) {
				return nil, errUnexpected
			}
		}
		releases := map[string]bool{}
		for _, r := range p.Releases {
			name, label := rawString(r["name"]), rawString(r["label"])
			if name == "" || label == "" || len(name) > 200 || len(label) > 1000 || releases[name] {
				return nil, errUnexpected
			}
			releases[name] = true
			for _, key := range []string{"releaseDate", "ltsFrom", "eolFrom"} {
				if raw, ok := r[key]; !ok || !nullableString(raw, true) || (key == "releaseDate" && string(raw) == "null") {
					return nil, errUnexpected
				}
			}
			for _, key := range []string{"isLts", "isEol", "isMaintained"} {
				if raw, ok := r[key]; !ok || !nullableBool(raw) {
					return nil, errUnexpected
				}
			}
			for _, pair := range [][2]string{{"isEoas", "eoasFrom"}, {"isEoes", "eoesFrom"}, {"isDiscontinued", "discontinuedFrom"}} {
				b, hasBool := r[pair[0]]
				date, hasDate := r[pair[1]]
				if hasBool != hasDate || (hasBool && (!nullableBool(b) || !nullableString(date, true))) {
					return nil, errUnexpected
				}
			}
			latest, ok := r["latest"]
			if !ok || !validLatest(latest) {
				return nil, errUnexpected
			}
		}
	}
	return &d, nil
}

func nullableString(raw json.RawMessage, date bool) bool {
	if string(raw) == "null" {
		return true
	}
	var s string
	if json.Unmarshal(raw, &s) != nil || len(s) > 4096 {
		return false
	}
	if date {
		_, err := time.Parse(time.DateOnly, s)
		return err == nil
	}
	return true
}

func nullableBool(raw json.RawMessage) bool {
	return string(raw) == "true" || string(raw) == "false" || string(raw) == "null"
}

func validLatest(raw json.RawMessage) bool {
	if string(raw) == "null" {
		return true
	}
	var v map[string]json.RawMessage
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	name, okName := v["name"]
	date, okDate := v["date"]
	link, okLink := v["link"]
	return okName && string(name) != "null" && nullableString(name, false) &&
		okDate && okLink && nullableString(date, true) && nullableString(link, false)
}

// Lookup answers from the current dataset, refreshing it at most once at a
// time. A failed refresh never replaces a good dataset.
func (s *SoftwareService) Lookup(ctx context.Context, q SoftwareQuery) (*domain.LifecycleLookup, error) {
	select {
	case s.gate <- struct{}{}:
		defer func() { <-s.gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if !s.aliasesLoaded {
		aliases, err := s.store.LifecycleAliases(ctx)
		if err != nil {
			return nil, err
		}
		s.aliases, s.aliasesLoaded = aliases, true
	}
	if !s.loaded {
		data, fetched, err := s.store.LifecycleDataset(ctx)
		if err == nil {
			if parsed, err := s.prepare(data); err == nil {
				s.dataset, s.fetched = parsed, fetched
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		s.loaded = true
	}
	now := s.Now()
	if s.dataset == nil || now.Sub(s.fetched) > MaxAge {
		if !now.Before(s.paused) {
			d, data, pause, err := s.fetch(ctx)
			if err == nil {
				// Once the source has sent the dataset, finish caching it
				// even if the initiating client has disconnected.
				saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
				err = s.store.SaveLifecycleDataset(saveCtx, data, now)
				cancel()
			}
			if err == nil {
				s.dataset, s.fetched = d, now.UTC().Truncate(time.Second)
			} else {
				s.paused = now.Add(pause)
				s.log.Warn("software lifecycle refresh failed", "error_type", fmt.Sprintf("%T", err))
			}
		}
		if s.dataset == nil {
			return nil, &UnavailableError{Message: "endoflife.date dataset is unavailable", RetryAfter: max(s.paused.Sub(now), time.Second)}
		}
	}
	answer := s.dataset.match(q)
	if answer.Source == nil {
		answer.Source = &domain.LifecycleProvenance{Name: "endoflife.date", URL: softwareSourceURL + "/api/v1/products/full"}
	}
	answer.Source.GeneratedAt = s.dataset.GeneratedAt
	answer.Source.FetchedAt = s.fetched.UTC().Format(time.RFC3339)
	answer.Source.Stale = now.Sub(s.fetched) > MaxAge
	return &answer, nil
}

func (s *SoftwareService) fetch(ctx context.Context) (*softwareDataset, []byte, time.Duration, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), softwareTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+"/api/v1/products/full", nil)
	if err != nil {
		return nil, nil, failurePause, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", s.userAgent)
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, nil, failurePause, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		pause := failurePause
		if resp.StatusCode == http.StatusTooManyRequests {
			pause = limitPause
		}
		seconds, parseErr := strconv.ParseUint(resp.Header.Get("Retry-After"), 10, 64)
		if (parseErr == nil || errors.Is(parseErr, strconv.ErrRange)) && seconds > 0 {
			// Saturate only at time.Duration's limit, not at a day: a
			// longer provider-requested pause must still be honoured.
			const maxSeconds = uint64((1<<63 - 1) / int64(time.Second))
			pause = time.Duration(min(seconds, maxSeconds)) * time.Second
		} else if until, err := http.ParseTime(resp.Header.Get("Retry-After")); err == nil && until.After(s.Now()) {
			pause = until.Sub(s.Now())
		}
		return nil, nil, pause, errors.New("source refused dataset request")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, softwareMaxBody+1))
	if err != nil || len(data) > softwareMaxBody {
		return nil, nil, failurePause, errUnexpected
	}
	d, err := s.prepare(data)
	return d, data, failurePause, err
}

// prepare parses one dataset and adds knowledgebase's local aliases. Source identifiers
// stay as they came; aliases only add names, so a source rename never
// removes one.
func (s *SoftwareService) prepare(data []byte) (*softwareDataset, error) {
	d, err := parseDataset(data)
	if err != nil {
		return nil, err
	}
	d.applyAliases(s.aliases)
	return d, nil
}

// applyAliases adds the local names whose targets the dataset has. An alias
// for a product or CPE the source no longer lists is ignored, not invented.
func (d *softwareDataset) applyAliases(aliases []domain.LifecycleAlias) {
	products := map[string]*softwareProduct{}
	for i := range d.Products {
		products[d.Products[i].Name] = &d.Products[i]
	}
	for _, a := range aliases {
		switch a.Kind {
		case domain.LifecycleAliasProduct:
			p := products[a.Target]
			if p == nil || hasIdentifier(p, "alias", a.Alias) {
				continue
			}
			p.Identifiers = append(p.Identifiers, softwareIdentifier{Type: "alias", ID: a.Alias, Local: true})
		case domain.LifecycleAliasCPE:
			target, err := parseCPE(a.Target)
			if err != nil {
				continue
			}
			for i := range d.Products {
				p := &d.Products[i]
				if hasCPEKey(p, target.key) {
					if !hasIdentifier(p, "cpe", a.Alias) {
						p.Identifiers = append(p.Identifiers, softwareIdentifier{Type: "cpe", ID: a.Alias, Local: true})
					}
				}
			}
		}
	}
}

func hasIdentifier(p *softwareProduct, typ, id string) bool {
	for _, ident := range p.Identifiers {
		if ident.Type == typ && strings.EqualFold(ident.ID, id) {
			return true
		}
	}
	return false
}

func hasCPEKey(p *softwareProduct, key string) bool {
	for _, ident := range p.Identifiers {
		if ident.Type != "cpe" || ident.Local {
			continue
		}
		source, err := parseCPE(ident.ID)
		if err == nil && !source.qualified && source.version == "" && source.key == key {
			return true
		}
	}
	return false
}

func (d *softwareDataset) match(q SoftwareQuery) domain.LifecycleLookup {
	answer := domain.LifecycleLookup{Outcome: "not-found"}
	var products []*softwareProduct
	match := "exact-product"
	qualified := false
	if q.Product != "" {
		product := strings.TrimSpace(q.Product)
		for i := range d.Products {
			if strings.EqualFold(d.Products[i].Name, product) {
				products = append(products, &d.Products[i])
			}
		}
		if len(products) == 0 {
			match = "exact-alias"
			for i := range d.Products {
				p := &d.Products[i]
				for _, ident := range p.Identifiers {
					if ident.Local && ident.Type == "alias" && strings.EqualFold(ident.ID, product) {
						products = append(products, p)
						break
					}
				}
			}
		}
	} else {
		match = "exact-cpe"
		cpe, _ := parseCPE(q.CPE)
		qualified = cpe.qualified
		for i := range d.Products {
			p := &d.Products[i]
			for _, ident := range p.Identifiers {
				if ident.Type != "cpe" {
					continue
				}
				source, err := parseCPE(ident.ID)
				if err == nil && !source.qualified && source.version == "" && source.key == cpe.key {
					products = append(products, p)
					if ident.Local {
						match = "exact-cpe-alias"
					}
					break
				}
			}
		}
	}
	if len(products) == 0 {
		return answer
	}
	if len(products) > 1 || qualified {
		answer.Outcome = "ambiguous"
		for _, p := range products {
			answer.Candidates = append(answer.Candidates, domain.LifecycleCandidate{Product: &domain.LifecycleProduct{ID: p.Name, Name: p.Label}})
		}
		return answer
	}
	p := products[0]
	type releaseMatch struct {
		release softwareRelease
		how     string
		broad   bool
	}
	var matches []releaseMatch
	version := strings.ToLower(q.Version)
	for _, r := range p.Releases {
		name := strings.ToLower(rawString(r["name"]))
		var latest struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(r["latest"], &latest)
		how, broad := "", false
		switch {
		case name == version:
			how = "exact-cycle"
		case latest.Name != "" && strings.EqualFold(latest.Name, q.Version):
			how = "exact-latest"
		case strings.HasPrefix(version, name+"."):
			how = "cycle-prefix"
		case strings.HasPrefix(name, version+".") || strings.HasPrefix(name, version+"-"):
			how, broad = "version-prefix", true
		}
		if how != "" {
			matches = append(matches, releaseMatch{r, how, broad})
		}
	}
	if len(matches) == 0 {
		return answer
	}
	product := &domain.LifecycleProduct{ID: p.Name, Name: p.Label}
	answer.Source = &domain.LifecycleProvenance{Name: "endoflife.date", URL: softwareSourceURL + "/" + p.Name}
	if len(matches) > 1 || matches[0].broad {
		answer.Outcome = "ambiguous"
		for _, m := range matches {
			answer.Candidates = append(answer.Candidates, domain.LifecycleCandidate{
				Product: product, Release: rawString(m.release["name"]), Label: rawString(m.release["label"]),
			})
		}
		return answer
	}
	r := matches[0].release
	evidence := map[string]json.RawMessage{}
	for _, key := range evidenceFields {
		if value, ok := r[key]; ok {
			evidence[key] = value
		}
	}
	answer.Outcome = "matched"
	answer.Match = map[string]string{"product": match, "release": matches[0].how}
	answer.Product = product
	answer.Release = &domain.LifecycleRelease{ID: rawString(r["name"]), Label: rawString(r["label"]), SuppliedVersion: q.Version, Evidence: evidence}
	answer.Labels = p.Labels
	return answer
}
