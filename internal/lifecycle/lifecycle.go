// Package lifecycle answers when a hardware product stops being sold and
// supported. It asks eol.network, a free service one person runs that compiles
// vendors' public notices, and caches each answer in the store, so a query
// goes out once and is answered locally for a week.
//
// The service's etiquette is part of this package's contract: cache, stay
// under the rate limit, back off when told to, never copy the data set. What
// it answers is untrusted text and a reference, not an authority: the vendor's
// notice is. See ADR 0023 and docs/lifecycle.md.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

const (
	// MaxAge is how long an answer is served without asking again. The
	// source's data changes weekly at best.
	MaxAge = 7 * 24 * time.Hour

	// The source allows 10 requests a minute from one address, or 60 with a
	// key. The window is a little over a minute, so that requests bunched up
	// on their way never count as one too many.
	keylessLimit = 10
	keyedLimit   = 60
	window       = 65 * time.Second

	// Pauses after a failure the source gave no time for.
	limitPause   = time.Minute
	failurePause = 30 * time.Second
)

// Options configure a service.
type Options struct {
	// UserAgent identifies the server to the source; empty is
	// DefaultUserAgent.
	UserAgent string
	// APIKey is optional. It raises the source's rate limit.
	APIKey string
	// BaseURL replaces the source's origin, for tests.
	BaseURL string
	Logger  *slog.Logger
}

// Service answers lifecycle queries from the store's cache, then the source.
// It is safe for concurrent use.
type Service struct {
	// Now is the clock; set it before the first lookup.
	Now func() time.Time

	store     *store.Store
	log       *slog.Logger
	http      *http.Client
	baseURL   string
	userAgent string
	apiKey    string
	limit     int

	// gate admits one request to the source at a time. Its holder owns the
	// fields below.
	gate   chan struct{}
	sent   []time.Time
	paused time.Time
	reason UnavailableError
}

// New builds a service over the store's cache.
func New(st *store.Store, opts Options) *Service {
	s := &Service{
		Now: time.Now, store: st, log: opts.Logger,
		baseURL: strings.TrimRight(opts.BaseURL, "/"), userAgent: opts.UserAgent, apiKey: opts.APIKey,
		limit: keylessLimit, gate: make(chan struct{}, 1),
		http: &http.Client{
			// A redirect could carry the key to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if s.baseURL == "" {
		s.baseURL = sourceURL
	}
	if s.userAgent == "" {
		s.userAgent = DefaultUserAgent
	}
	if s.apiKey != "" {
		s.limit = keyedLimit
	}
	if s.log == nil {
		s.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return s
}

// Answer is what the source says about one query. No records means the source
// has none, which is not the same as a supported product: it mostly lists
// products whose end has been announced.
type Answer struct {
	// Records are the product named, or when the source does not have it, up
	// to 50 similar ones. Each says which it is.
	Records []domain.Lifecycle
	// Total is how many products match at the source.
	Total     int
	FetchedAt time.Time
	// Stale marks an answer past MaxAge, given because the source could not
	// be asked again.
	Stale bool
}

// UnavailableError means the source cannot answer now and the cache holds
// nothing to give instead.
type UnavailableError struct {
	// Message says why. It never holds the query or the key.
	Message string
	// RetryAfter is when asking again may help.
	RetryAfter time.Duration
	// Limited marks a rate limit, the server's own or the source's, rather
	// than a failure.
	Limited bool
}

func (e *UnavailableError) Error() string { return e.Message }

// Lookup answers a query from the cache while its answer is fresh, and from
// the source otherwise. An old answer is better than none: it is given, marked
// stale, when the source cannot be asked.
func (s *Service) Lookup(ctx context.Context, q Query) (*Answer, error) {
	cached, err := s.cached(ctx, q)
	if err != nil || (cached != nil && !cached.Stale) {
		return cached, err
	}
	select {
	case s.gate <- struct{}{}:
		defer func() { <-s.gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// The same question may have been answered while this one waited, or the
	// client may have gone, which the read below reports.
	cached, err = s.cached(ctx, q)
	if err != nil || (cached != nil && !cached.Stale) {
		return cached, err
	}
	// A request the source has seen is worth finishing and keeping, even
	// when the client that caused it has gone.
	answer, err := s.ask(context.WithoutCancel(ctx), q)
	var unavailable *UnavailableError
	if errors.As(err, &unavailable) && cached != nil {
		return cached, nil
	}
	return answer, err
}

// cached is the stored answer, or nil. Its records say what is true now: the
// status follows the dates, whatever it was when they were fetched.
func (s *Service) cached(ctx context.Context, q Query) (*Answer, error) {
	stored, err := s.store.LifecycleAnswer(ctx, q.key(), q.Vendor)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.present(q, stored), nil
}

func (s *Service) present(q Query, stored *store.LifecycleAnswer) *Answer {
	now := s.Now()
	answer := &Answer{
		Records: stored.Records, Total: stored.Total, FetchedAt: stored.FetchedAt,
		Stale: now.Sub(stored.FetchedAt) > MaxAge,
	}
	for i := range answer.Records {
		rec := &answer.Records[i]
		rec.Query = q.Text
		rec.Status = rec.StatusOn(now)
		rec.FetchedAt = stored.FetchedAt.UTC().Format(time.RFC3339)
		rec.Stale = answer.Stale
	}
	return answer
}

// ask puts one question to the source, within its limits, and caches the
// answer. The caller holds the gate.
func (s *Service) ask(ctx context.Context, q Query) (*Answer, error) {
	now := s.Now()
	if err := s.hold(now); err != nil {
		return nil, err
	}
	s.sent = append(s.sent, now)
	records, total, err := s.search(ctx, q)
	var refused *refusal
	if errors.As(err, &refused) && refused.status == http.StatusBadRequest && refused.code != codeBadUserAgent {
		// This query is at fault, so the others need not wait for it.
		return nil, inputf("%s does not accept that query; ask for a product ID or model", sourceName)
	}
	if err != nil {
		return nil, s.failed(now, err)
	}
	if q.Vendor != "" {
		// The source ignores a vendor it does not know and searches them
		// all, so another vendor's product means this one has no such name.
		for _, rec := range records {
			if rec.Vendor != q.Vendor {
				return nil, inputf("%s has no vendor %q; leave the vendor out, or use its short name from %s/vendors", sourceName, q.Vendor, sourceURL)
			}
		}
	}
	match := domain.LifecycleSimilar
	if same := exact(q.Text, records); len(same) > 0 {
		match, records, total = domain.LifecycleExact, same, len(same)
	}
	for i := range records {
		records[i].Query, records[i].Match = q.Text, match
		records[i].FetchedAt = now.UTC().Format(time.RFC3339)
	}
	stored := store.LifecycleAnswer{
		Query: q.key(), Vendor: q.Vendor, Records: records, Total: total,
		FetchedAt: now.UTC().Truncate(time.Second),
	}
	if err := s.store.SaveLifecycleAnswer(ctx, stored); err != nil {
		// The answer is good; only the next one will cost a request.
		s.log.Warn("lifecycle answer not cached", "error_type", fmt.Sprintf("%T", err))
	}
	return s.present(q, &stored), nil
}

// hold refuses a request that may not go out yet: the source asked for a
// pause, or the last minute's requests are used up.
func (s *Service) hold(now time.Time) error {
	if wait := s.paused.Sub(now); wait > 0 {
		reason := s.reason
		reason.RetryAfter = wait
		return &reason
	}
	for len(s.sent) > 0 && now.Sub(s.sent[0]) >= window {
		s.sent = s.sent[1:]
	}
	if len(s.sent) < s.limit {
		return nil
	}
	return &UnavailableError{
		Message:    fmt.Sprintf("knowledgebase-server has used its %d requests a minute to %s", s.limit, sourceName),
		RetryAfter: window - now.Sub(s.sent[0]), Limited: true,
	}
}

// failed pauses requests after a failure, so that a source that is down or
// refusing is not asked again for every waiting query.
func (s *Service) failed(now time.Time, err error) error {
	reason := UnavailableError{Message: sourceName + " did not answer", RetryAfter: failurePause}
	status, code := 0, ""
	var refused *refusal
	switch {
	case errors.As(err, &refused):
		status, code = refused.status, refused.code
		switch {
		case code == codeQuotaExhausted:
			midnight := now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
			reason = UnavailableError{Message: sourceName + "'s daily quota is used up", RetryAfter: midnight.Sub(now), Limited: true}
		case status == http.StatusTooManyRequests:
			reason = UnavailableError{Message: sourceName + " is limiting requests", RetryAfter: limitPause, Limited: true}
		case status == http.StatusUnauthorized || status == http.StatusForbidden || code == codeBadUserAgent:
			reason.Message = sourceName + " refused this server; its operator can find the reason in the log"
			reason.RetryAfter = limitPause
		}
		if refused.retryAfter > 0 {
			reason.RetryAfter = refused.retryAfter
		}
	case errors.Is(err, errUnexpected):
		reason.Message = sourceName + " sent an answer knowledgebase-server cannot read"
	}
	s.paused, s.reason = now.Add(reason.RetryAfter), reason
	// Neither the error's text nor the query: a transport error quotes the
	// URL.
	s.log.Warn("lifecycle source failed", "status", status, "code", code,
		"reason", reason.Message, "pause", reason.RetryAfter.Round(time.Second).String())
	return &reason
}
