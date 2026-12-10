package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/cache"
	"github.com/astr4liteEx/knowledgebase/internal/client"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	kbrender "github.com/astr4liteEx/knowledgebase/internal/render"
	"github.com/astr4liteEx/knowledgebase/internal/search"
)

// Problem rules knowledgebase's reads add to domain's.
const (
	// RuleNotSynced: --offline asked the cache for something it does not
	// hold; knowledgebase sync, or an online read, fills it.
	RuleNotSynced = "not-synced"
	// RuleCache: the cache file is damaged.
	RuleCache = "cache"
)

// readThroughWait bounds how long an online read waits to write through a
// cache another knowledgebase holds: the read is the point, so it warns and goes on.
const readThroughWait = time.Second

// source is where a read command reads (.design/11-client-cache-and-sync.md):
// the server, with what it answers written through to the cache, or with
// --offline the cache alone. Online, it never falls back to the cache: an
// unreachable server is exit 3, and stale data must be asked for.
type source struct {
	c       *Context
	cfg     *Config
	offline bool
	// url is the server; offline, the configured one, which may be empty.
	url string
	api *client.Client
	// cache is open offline; online it opens on the first write-through.
	cache     *cache.Cache
	cachePath string
	// noCache stops write-through after the first failure, which was
	// warned about once.
	noCache bool
	// types holds each type read, and typeMiss each one not found, so a
	// command asks for a type once. keys is the same for key definitions.
	types    map[string]*domain.Type
	typeMiss map[string]*domain.Problem
	keys     map[string]*domain.KeyDef
	keyMiss  map[string]*domain.Problem
	// overlay is the client's own open changes applied to this read, built
	// once. publishedOnly leaves it out; pendingOnly keeps only what it
	// touches. They are entry get's --published-only and --status pending.
	overlay       *cache.Overlay
	overlayLoaded bool
	publishedOnly bool
	pendingOnly   bool
}

// source opens the command's source, or reports why it cannot and returns
// the exit code.
func (c *Context) source() (*source, int) {
	cfg, err := c.Config()
	if err != nil {
		return nil, c.Fail(err)
	}
	s := &source{c: c, cfg: cfg, offline: c.Offline, cachePath: cfg.Get("cache.path"),
		types: map[string]*domain.Type{}, typeMiss: map[string]*domain.Problem{},
		keys: map[string]*domain.KeyDef{}, keyMiss: map[string]*domain.Problem{}}
	if s.offline {
		s.url = cfg.Get("server.url")
		return s, s.openOffline()
	}
	if s.api, err = c.Client(true); err != nil {
		return nil, c.Fail(err)
	}
	s.url = s.api.BaseURL()
	return s, ExitOK
}

func (s *source) close() {
	if s.cache != nil {
		s.cache.Close()
	}
}

// openOffline opens the cache an offline read needs, checks it belongs to
// the configured server and says how old it is.
func (s *source) openOffline() int {
	c := s.c
	var err error
	if s.cache, err = cache.OpenExisting(s.cachePath); err != nil {
		return c.Fail(offlineCacheError(err))
	}
	if err := s.cache.CheckServer(c.Ctx, s.url); err != nil {
		return c.Fail(err)
	}
	state, err := s.cache.State(c.Ctx)
	if err != nil {
		return c.Fail(offlineCacheError(err))
	}
	if state.LastSync.IsZero() {
		c.Diag.Warnf("the cache was never synced and holds only what online reads kept; run knowledgebase sync")
	} else {
		c.Diag.Notef("cache is %s old; run knowledgebase sync for the latest entries", age(c.Env.Now().Sub(state.LastSync)))
	}
	return ExitOK
}

// offlineCacheError adds the way out to a cache that cannot be read.
func offlineCacheError(err error) error {
	switch {
	case errors.Is(err, cache.ErrNoCache):
		return fmt.Errorf("%v: --offline reads the cache, so run knowledgebase sync first", err)
	case errors.Is(err, cache.ErrCorrupt):
		return fmt.Errorf("%v: run knowledgebase sync --full to rebuild it", err)
	}
	return err
}

// age is a duration as a person reads it: less than a minute, 5m, 2h, 3d.
func age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// writable is the cache to write an online read through to, opened on first
// use; nil once it has failed, after one warning. A cache bound to another
// server is never written: the client never mixes two servers' data.
func (s *source) writable() *cache.Cache {
	if s.offline || s.noCache {
		return nil
	}
	if s.cache == nil {
		c, err := cache.Open(s.cachePath)
		if err == nil {
			if err = c.CheckServer(s.c.Ctx, s.url); err != nil {
				c.Close()
			}
		}
		if err != nil {
			s.notCaching(err)
			return nil
		}
		s.cache = c
	}
	return s.cache
}

func (s *source) notCaching(err error) {
	s.noCache = true
	s.c.Diag.Warnf("not caching this read: %v", err)
}

// keep runs one write-through with a short deadline; a failure is a
// warning, never the command's failure.
func (s *source) keep(write func(context.Context, *cache.Cache) error) {
	c := s.writable()
	if c == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.c.Ctx, readThroughWait)
	defer cancel()
	if err := write(ctx, c); err != nil {
		s.notCaching(err)
	}
}

func (s *source) keepEntries(entries []*domain.Entry) {
	published := make([]*domain.Entry, 0, len(entries))
	for _, e := range entries {
		// An overlay view is not a published entry; never write it through.
		if e != nil && e.Status != domain.StatusPending {
			published = append(published, e)
		}
	}
	s.keep(func(ctx context.Context, c *cache.Cache) error { return c.PutEntries(ctx, s.url, published) })
}

func (s *source) keepTypes(types []*domain.Type) {
	s.keep(func(ctx context.Context, c *cache.Cache) error { return c.PutTypes(ctx, s.url, types) })
}

func (s *source) keepKeys(keys []*domain.KeyDef) {
	s.keep(func(ctx context.Context, c *cache.Cache) error { return c.PutKeys(ctx, s.url, keys) })
}

func (s *source) keepHistory(revisions []domain.Revision) {
	s.keep(func(ctx context.Context, c *cache.Cache) error { return c.PutHistory(ctx, s.url, revisions) })
}

// where is the path a problem about a read names: the server's URL, or
// with --offline the cache file.
func (s *source) where() string {
	if s.offline {
		return s.cachePath
	}
	return s.url
}

func (s *source) problem(rule, format string, args ...any) *domain.Problem {
	return &domain.Problem{Path: s.where(), Rule: rule, Level: domain.LevelError, Message: fmt.Sprintf(format, args...)}
}

// missing is the problem for something a read did not find: online the
// server has none; offline the cache does not hold it, which knowledgebase sync may
// change.
func (s *source) missing(what, name string) *domain.Problem {
	if s.offline {
		return s.problem(RuleNotSynced, "%s %s is not in the cache; run knowledgebase sync, or read it online", what, name)
	}
	return s.problem(domain.RuleExists, "no %s %s", what, name)
}

// pending is the overlay of the client's own open changes, built once. It
// reads the same cache the read does: offline the open cache, online the
// one written through. A cache that cannot be opened or read means no
// overlay, after the one warning writable already gave.
func (s *source) pending() *cache.Overlay {
	if s.publishedOnly {
		return nil
	}
	if s.overlayLoaded {
		return s.overlay
	}
	s.overlayLoaded = true
	c := s.cache
	if !s.offline {
		c = s.writable()
	}
	if c == nil {
		return nil
	}
	overlay, err := c.Overlay(s.c.Ctx)
	if err != nil {
		s.notCaching(err)
		return nil
	}
	s.overlay = overlay
	return overlay
}

// entry reads one entry by ID or slug. A problem means it was not found; an
// error means the read could not be done. The client's own pending overlay
// is applied, unless the read asked for published entries only.
func (s *source) entry(ref string) (*domain.Entry, *domain.Problem, error) {
	if s.offline {
		e, err := s.cache.Entry(s.c.Ctx, ref)
		switch {
		case errors.Is(err, cache.ErrDeleted):
			return nil, s.problem(domain.RuleExists, "entry %s is deleted", ref), nil
		case errors.Is(err, cache.ErrNotFound):
			// A pending add lives only in the overlay.
			if view, ok := s.pendingAdd(ref); ok {
				return view, nil, nil
			}
			return nil, s.missing("entry", ref), nil
		case err != nil:
			return nil, nil, err
		}
		return s.overlayEntry(e)
	}
	var resp api.EntryResponse
	err := s.api.Get(s.c.Ctx, client.Path("entries", ref), nil, &resp)
	if client.NotFound(err) {
		if view, ok := s.pendingAdd(ref); ok {
			return view, nil, nil
		}
		return nil, s.missing("entry", ref), nil
	}
	if err != nil {
		return nil, nil, err
	}
	return s.overlayEntry(&resp.Entry)
}

// pendingAdd finds an entry only the overlay has.
func (s *source) pendingAdd(ref string) (*domain.Entry, bool) {
	return s.pending().Add(ref)
}

// overlayEntry applies the overlay to one published entry. A pending remove
// hides it, except from --status pending, and is a problem otherwise: the
// entry is not published and the author should know why.
func (s *source) overlayEntry(e *domain.Entry) (*domain.Entry, *domain.Problem, error) {
	view, visible := s.pending().Apply(e)
	if visible {
		return view, nil, nil
	}
	change := s.pending().Change(e.ID)
	if s.pendingOnly {
		return view, nil, nil
	}
	return nil, s.problem(domain.RuleExists, "entry %s is removed by pending change %s; pass --status pending to see it", e.Slug, change), nil
}

// entries lists the filter's selection, with the client's own pending
// overlay applied. --status pending reads only what the overlay touches;
// --published-only leaves it out entirely.
func (s *source) entries(f cache.Filter) ([]*domain.Entry, error) {
	if s.pendingOnly {
		return s.pendingEntries(f)
	}
	out, err := s.publishedEntries(f)
	if err != nil {
		return nil, err
	}
	return s.applyOverlay(out, f)
}

// pendingEntries reads the entries the client's open changes touch, one
// each, and filters them as the same read would.
func (s *source) pendingEntries(f cache.Filter) ([]*domain.Entry, error) {
	o := s.pending()
	if o == nil {
		return nil, nil
	}
	var out []*domain.Entry
	for _, id := range o.PendingIDs() {
		e, p, err := s.entry(id)
		if err != nil {
			return nil, err
		}
		if p != nil || e == nil || !f.Match(e) {
			continue
		}
		if f.Query != "" && !queryMatches(e, f.Query) {
			continue
		}
		out = append(out, e)
	}
	f.SortEntries(out)
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

// applyOverlay turns the published selection into what the author sees: a
// pending set replaces the content, a pending remove hides the entry, and a
// pending add joins the list. The overlay is a view, so the published
// revision is kept and the result is re-filtered and re-sorted.
func (s *source) applyOverlay(entries []*domain.Entry, f cache.Filter) ([]*domain.Entry, error) {
	o := s.pending()
	if o == nil {
		return entries, nil
	}
	out := make([]*domain.Entry, 0, len(entries)+len(o.Adds()))
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		if seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		view, visible := o.Apply(e)
		if !visible || !f.Match(view) {
			continue
		}
		if f.Query != "" && o.Has(e.ID) && !queryMatches(view, f.Query) {
			continue
		}
		out = append(out, view)
	}
	// A pending change can make an entry match a filter its published copy
	// did not, so the touched entries the selection left out are read and
	// filtered too. The adds loop below has the adds.
	isAdd := make(map[string]bool)
	for _, add := range o.Adds() {
		isAdd[add.ID] = true
	}
	for _, id := range o.PendingIDs() {
		if seen[id] || isAdd[id] {
			continue
		}
		seen[id] = true
		view, p, err := s.entry(id)
		if err != nil {
			return nil, err
		}
		if p != nil || view == nil || !f.Match(view) {
			continue
		}
		if f.Query != "" && !queryMatches(view, f.Query) {
			continue
		}
		out = append(out, view)
	}
	for _, add := range o.Adds() {
		if seen[add.ID] || !f.Match(add) {
			continue
		}
		if f.Query != "" && !queryMatches(add, f.Query) {
			continue
		}
		seen[add.ID] = true
		out = append(out, add)
	}
	f.SortEntries(out)
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

// queryMatches is the overlay's stand-in for the search index: every term
// the query words must appear in the entry's indexed text, ignoring ASCII
// case. The server or the cache answers the published entries' queries.
func queryMatches(e *domain.Entry, q string) bool {
	body := strings.ToLower(search.Body(e))
	for _, term := range strings.Fields(strings.ToLower(q)) {
		if !strings.Contains(body, term) {
			return false
		}
	}
	return true
}

// publishedEntries lists the filter's selection without the overlay. Online
// it pages through the server: once per type when several are named, since
// the API filters one, and with key filters the API cannot express applied
// to each page here.
func (s *source) publishedEntries(f cache.Filter) ([]*domain.Entry, error) {
	if s.offline {
		return s.cache.Entries(s.c.Ctx, f)
	}
	types := uniqueStrings(f.Types)
	if len(types) == 0 {
		types = []string{""}
	}
	var out []*domain.Entry
	for _, typ := range types {
		q := url.Values{}
		if typ != "" {
			q.Set("type", typ)
		}
		for _, tag := range uniqueStrings(f.Tags) {
			if f.AllTags {
				q.Add("all_tags", tag)
			} else {
				q.Add("tag", tag)
			}
		}
		// The API filters one exact key value; anything more is checked on
		// each page below.
		if len(f.Keys) == 1 {
			q.Set("key", f.Keys[0].Name)
			q.Set("value", f.Keys[0].Value)
		}
		if f.Query != "" {
			q.Set("q", f.Query)
		}
		if f.Sort != "" {
			q.Set("sort", f.Sort)
		}
		size := maxPage
		if f.Limit > 0 && f.Limit < size && len(f.Keys) <= 1 {
			size = f.Limit
		}
		q.Set("limit", strconv.Itoa(size))
		found := 0
		for {
			var page api.EntriesResponse
			if err := s.api.Get(s.c.Ctx, "/entries", q, &page); err != nil {
				return nil, err
			}
			for i := range page.Entries {
				e := &page.Entries[i]
				if !f.Match(e) {
					continue
				}
				out = append(out, e)
				if found++; f.Limit > 0 && found >= f.Limit {
					break
				}
			}
			if page.Next == nil || (f.Limit > 0 && found >= f.Limit) {
				break
			}
			q.Set("cursor", *page.Next)
		}
	}
	if len(types) > 1 {
		f.SortEntries(out)
	}
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

// maxPage is the most entries the API returns in one page; tests lower it
// to page through a few.
var maxPage = 1000

func uniqueStrings(list []string) []string {
	seen := make(map[string]bool, len(list))
	var out []string
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// typeDef reads one type, once per command. The problem it gives for a
// type not found is a copy, for the caller to point at an entry.
func (s *source) typeDef(name string) (*domain.Type, *domain.Problem, error) {
	if t, ok := s.types[name]; ok {
		return t, nil, nil
	}
	if p, ok := s.typeMiss[name]; ok {
		missing := *p
		return nil, &missing, nil
	}
	notFound := func() (*domain.Type, *domain.Problem, error) {
		p := s.missing("type", name)
		s.typeMiss[name] = p
		missing := *p
		return nil, &missing, nil
	}
	var t *domain.Type
	if s.offline {
		var err error
		t, err = s.cache.Type(s.c.Ctx, name)
		if errors.Is(err, cache.ErrNotFound) {
			return notFound()
		}
		if err != nil {
			return nil, nil, err
		}
	} else {
		var got domain.Type
		err := s.api.Get(s.c.Ctx, client.Path("types", name), nil, &got)
		if client.NotFound(err) {
			return notFound()
		}
		if err != nil {
			return nil, nil, err
		}
		t = &got
		s.keepTypes([]*domain.Type{t})
	}
	s.types[name] = t
	return t, nil, nil
}

// keyDef reads one key definition, once per command, as typeDef does.
func (s *source) keyDef(name string) (*domain.KeyDef, *domain.Problem, error) {
	if k, ok := s.keys[name]; ok {
		return k, nil, nil
	}
	if p, ok := s.keyMiss[name]; ok {
		missing := *p
		return nil, &missing, nil
	}
	notFound := func() (*domain.KeyDef, *domain.Problem, error) {
		p := s.missing("key definition", name)
		s.keyMiss[name] = p
		missing := *p
		return nil, &missing, nil
	}
	var k *domain.KeyDef
	if s.offline {
		var err error
		k, err = s.cache.Key(s.c.Ctx, name)
		if errors.Is(err, cache.ErrNotFound) {
			return notFound()
		}
		if err != nil {
			return nil, nil, err
		}
	} else {
		var got domain.KeyDef
		err := s.api.Get(s.c.Ctx, client.Path("keys", name), nil, &got)
		if client.NotFound(err) {
			return notFound()
		}
		if err != nil {
			return nil, nil, err
		}
		k = &got
		s.keepKeys([]*domain.KeyDef{k})
	}
	s.keys[name] = k
	return k, nil, nil
}

// world is what templates resolve links in when knowledgebase renders the entries: the
// entries themselves, their types and, when links is set, the entries they
// link to, read from the server (or with --offline the cache) once each. A
// link target that does not exist is left out, as a renderer expects. An
// entry whose type cannot be read gets a problem and is left out.
func (s *source) world(entries []*domain.Entry, links bool) (*domain.MapWorld, []*domain.Entry, []*domain.Problem, error) {
	w := domain.NewMapWorld()
	for _, e := range entries {
		w.AddEntry(e)
	}
	var kept []*domain.Entry
	var problems []*domain.Problem
	for _, e := range entries {
		t, p, err := s.typeDef(e.Type)
		if err != nil {
			return nil, nil, nil, err
		}
		if p != nil {
			p.XKBEntry = e.ID
			problems = append(problems, p)
			continue
		}
		w.AddType(t)
		kept = append(kept, e)
	}
	if !links {
		return w, kept, problems, nil
	}
	var fetched []*domain.Entry
	for _, e := range kept {
		for _, link := range e.Links {
			if _, ok := w.Entry(link.Target); ok {
				continue
			}
			target, p, err := s.entry(link.Target)
			if err != nil {
				return nil, nil, nil, err
			}
			if p == nil {
				w.AddEntry(target)
				fetched = append(fetched, target)
			} else {
				// Absent, and asked for once.
				w.AddEntry(&domain.Entry{ID: link.Target, Status: domain.StatusDeleted})
			}
		}
	}
	if !s.offline {
		s.keepEntries(fetched)
	}
	return w, kept, problems, nil
}

// usesLinks reports whether a template may read .links. A type's built-in
// Markdown and text renderers list linked entries; a template that never
// says "links" cannot read them, so its links need not be fetched.
func usesLinks(template string) bool {
	return template == "" || strings.Contains(template, "links")
}

// engine is the render engine knowledgebase uses, on the command's clock.
func (c *Context) engine() *kbrender.Engine { return kbrender.New().WithClock(c.Env.Now) }

// displayPath shows a path under the home directory as ~/..., as a person
// at a terminal reads it.
func displayPath(path string, getenv func(string) string) string {
	home := getenv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home != "" && (path == home || strings.HasPrefix(path, home+string(filepath.Separator))) {
		return "~" + strings.TrimPrefix(path, home)
	}
	return path
}
