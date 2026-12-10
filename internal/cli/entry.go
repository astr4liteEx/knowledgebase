package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/cache"
	"github.com/astr4liteEx/knowledgebase/internal/client"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func entryGetCommand() *Command {
	return &Command{
		Name:    "entry get",
		Summary: "Read entries by ID or slug, or select them with filters",
		Usage: "entry get [<id|slug>...] [--type <type>]... [--tag <tag>]... [--all-tags] [--key <name>=<value>]... " +
			"[--query <text>] [--status pending] [--include-pending|--published-only] [--sort type|title|updated] " +
			"[--limit <n>] [--emit <name>] [--table]",
		Output: "records",
		Roles:  []string{"source"},
		Args:   CompleteEntry,
		Flags: []Flag{
			{Name: "type", Value: "<type>", Help: "Entries of this type; several OR together", Repeat: true, Complete: CompleteType},
			{Name: "tag", Value: "<tag>", Help: "Entries with this tag; several OR together", Repeat: true, Complete: CompleteTag},
			{Name: "all-tags", Help: "Entries with every --tag, not any"},
			{Name: "key", Value: "<name>=<value>", Help: "Entries with this exact key value; values of one key OR, keys AND", Repeat: true},
			{Name: "query", Value: "<text>", Help: "Full-text search over titles, summaries, content, tags and keys"},
			{Name: "status", Value: "<status>", Help: "Only entries in this state; pending is the client's own open changes", Complete: CompleteStatus},
			{Name: "include-pending", Help: "Include the client's own pending entries, marked (the default)"},
			{Name: "published-only", Help: "Leave the client's own pending entries out"},
			{Name: "sort", Value: "<order>", Help: "type (then slug, the default), title, or updated (newest first)"},
			{Name: "limit", Value: "<n>", Help: "At most this many entries"},
			{Name: "emit", Value: "<name>", Help: "Print each entry through its type's emit; kb-entry is the record itself", Complete: CompleteEmit},
			{Name: "table", Help: "On a terminal, a table even for one entry"},
		},
		Notes: "Names an entry by ID or slug, or selects entries with filters; name entries or filter them, not both. " +
			"With neither, every published entry. Each entry named but not found is a problem, and the others still " +
			"come out. Online (the default) the server answers and the entries are written through to the cache; with " +
			"--offline the cache answers, as the last knowledgebase sync left it. The client's own open changes are applied on top " +
			"and marked pending, with a warning naming them; --published-only leaves them out and --status pending " +
			"shows only them. Prints kb-entry records, or with --emit the type's projection, such as finding. On a " +
			"terminal one entry is shown in detail, with its Markdown, and several as a table. The default emit is the " +
			"defaults.emit setting.",
		Run: runEntryGet,
	}
}

// selectionFlags are entry get's filters: given any, it selects rather
// than names.
var selectionFlags = []string{"type", "tag", "all-tags", "key", "query", "status", "sort", "limit"}

func runEntryGet(c *Context) int {
	status := c.Flags.String("status")
	if status != "" && status != string(domain.StatusPending) {
		return c.Usage("--status is pending: the client knows only its own pending entries")
	}
	if c.Flags.Bool("include-pending") && c.Flags.Bool("published-only") {
		return c.Usage("--include-pending and --published-only say opposite things")
	}
	if status != "" && c.Flags.Bool("published-only") {
		return c.Usage("--status pending and --published-only say opposite things")
	}
	f, code := c.entryFilter()
	if code != ExitOK {
		return code
	}
	if len(c.Args) > 0 {
		for _, name := range selectionFlags {
			if c.Flags.Has(name) {
				return c.Usage("name entries or select them with --%s, not both", name)
			}
		}
	}
	s, code := c.source()
	if s == nil {
		return code
	}
	defer s.close()
	if code != ExitOK {
		return code
	}
	s.publishedOnly = c.Flags.Bool("published-only")
	s.pendingOnly = status == string(domain.StatusPending)
	entries, failed, code := c.readSelection(s, f)
	if code != ExitOK {
		return code
	}
	if !s.publishedOnly && !s.pendingOnly {
		c.warnPending(entries)
	}
	emit := c.Flags.String("emit")
	if emit == "" {
		emit = s.cfg.Get("defaults.emit")
	}
	if emit != "" && emit != domain.KindEntry {
		if c.emitEntries(s, entries, emit) {
			failed = true
		}
	} else {
		if c.Out.Tables() && len(entries) == 1 && !c.Flags.Bool("table") {
			c.entryDetail(s, entries[0])
		}
		for _, e := range entries {
			if c.Out.Record(e) != nil || c.Out.Broken() {
				break
			}
		}
	}
	if failed {
		return ExitProblems
	}
	return ExitOK
}

// readSelection reads the entries named, or the filter's selection. It
// reports problems and returns failed for names it skipped; code is non-zero
// when the read itself could not be done. entry get and render share it.
func (c *Context) readSelection(s *source, f cache.Filter) ([]*domain.Entry, bool, int) {
	failed := false
	var entries []*domain.Entry
	if len(c.Args) > 0 {
		seen := map[string]bool{}
		for _, ref := range c.Args {
			e, p, err := s.entry(ref)
			if err != nil {
				return nil, false, c.Report(err)
			}
			if p != nil {
				c.Problem(*p)
				failed = true
				continue
			}
			if !seen[e.ID] {
				seen[e.ID] = true
				entries = append(entries, e)
			}
		}
	} else {
		var err error
		if entries, err = s.entries(f); err != nil {
			return nil, false, c.Report(err)
		}
		if s.offline {
			for _, typ := range uniqueStrings(f.Types) {
				if _, p, err := s.typeDef(typ); err != nil {
					return nil, false, c.Report(err)
				} else if p != nil {
					c.Problem(*p)
					failed = true
				}
			}
		}
	}
	if !s.offline {
		s.keepEntries(entries)
	}
	return entries, failed, ExitOK
}

// warnPending is the one line that tells a reader (or a pipeline author)
// that some of what came out is the client's own pending view, naming each
// entry and its change. --published-only and --status pending have already
// said what they want, so they do not warn.
func (c *Context) warnPending(entries []*domain.Entry) {
	var parts []string
	for _, e := range entries {
		if e.Status != domain.StatusPending {
			continue
		}
		part := e.Slug
		if change := pendingChangeOf(e); change != "" {
			part += " (" + change + ")"
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return
	}
	n := countOfPending(entries)
	const show = 5
	more := ""
	if len(parts) > show {
		more = fmt.Sprintf(", and %d more", len(parts)-show)
		parts = parts[:show]
	}
	if n == 1 {
		c.Diag.Warnf("1 entry has a pending change: %s%s", strings.Join(parts, ", "), more)
		return
	}
	c.Diag.Warnf("%d entries have pending changes: %s%s", n, strings.Join(parts, ", "), more)
}

// countOfPending is how many of the entries are pending; warnPending only
// runs when there is at least one.
func countOfPending(entries []*domain.Entry) int {
	n := 0
	for _, e := range entries {
		if e.Status == domain.StatusPending {
			n++
		}
	}
	return n
}

// pendingChangeOf reads the overlay's pending_change member.
func pendingChangeOf(e *domain.Entry) string {
	raw, ok := e.Extra["pending_change"]
	if !ok {
		return ""
	}
	var id string
	if err := json.Unmarshal(raw, &id); err != nil {
		return ""
	}
	return id
}

// entryFilter reads entry get's filters, or reports a usage error.
func (c *Context) entryFilter() (cache.Filter, int) {
	f := cache.Filter{
		Types: c.Flags.Strings("type"), AllTags: c.Flags.Bool("all-tags"),
		Query: strings.TrimSpace(c.Flags.String("query")), Sort: c.Flags.String("sort"),
	}
	if tags := c.Flags.Strings("tag"); len(tags) > 0 {
		// Tags are stored normalised; so is what is asked for.
		f.Tags = domain.NormalizeTags(tags)
		if len(f.Tags) == 0 {
			return f, c.Usage("--tag needs a tag")
		}
	}
	if f.AllTags && len(f.Tags) == 0 {
		return f, c.Usage("--all-tags needs --tag")
	}
	for _, kv := range c.Flags.Strings("key") {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || name == "" || value == "" {
			return f, c.Usage("--key takes <name>=<value>, such as cve=CVE-2024-0001")
		}
		f.Keys = append(f.Keys, domain.KeyValue{Name: name, Value: value})
	}
	switch f.Sort {
	case "", cache.SortType, cache.SortTitle, cache.SortUpdated:
	default:
		return f, c.Usage("--sort is type, title or updated")
	}
	if c.Flags.Has("limit") {
		n, err := strconv.Atoi(c.Flags.String("limit"))
		if err != nil || n < 1 {
			return f, c.Usage("--limit takes a positive number")
		}
		f.Limit = n
	}
	return f, ExitOK
}

// entryDetail shows one entry on a terminal: its facts, its links by slug
// and its type's Markdown, or its summary when that cannot be rendered.
func (c *Context) entryDetail(s *source, e *domain.Entry) {
	rendered := ""
	slugs := map[string]string{}
	w, kept, problems, err := s.world([]*domain.Entry{e}, true)
	if err == nil && len(problems) == 0 && len(kept) == 1 {
		t, _ := w.Type(e.Type)
		if doc, p := c.engine().Render(c.Ctx, w, t, kept, "markdown"); !p.HasErrors() {
			rendered = doc
		}
		for _, link := range e.Links {
			if target, ok := w.Entry(link.Target); ok && target.Status != domain.StatusDeleted {
				slugs[link.Target] = target.Slug
			}
		}
	}
	st := c.Out.Style()
	c.Out.Detail(func(rec map[string]any) string { return EntryDetailLinked(st, rec, rendered, slugs) })
}

// emitEntries prints each entry through its type's emit and reports
// whether any could not be.
func (c *Context) emitEntries(s *source, entries []*domain.Entry, emit string) bool {
	links := false
	for _, e := range entries {
		t, p, err := s.typeDef(e.Type)
		if err != nil || p != nil {
			continue // reported by world below
		}
		for _, em := range t.Emits {
			if em.Name == emit && usesLinks(em.Template) {
				links = true
			}
		}
	}
	w, kept, problems, err := s.world(entries, links)
	if err != nil {
		c.Diag.Errorf("%v", err)
		return true
	}
	failed := false
	for _, p := range problems {
		c.Problem(*p)
		failed = true
	}
	engine := c.engine()
	for _, e := range kept {
		t, _ := w.Type(e.Type)
		line, p := engine.Emit(c.Ctx, w, t, e, emit, nil)
		if p.HasErrors() {
			for _, prob := range p {
				prob.Path = s.where()
				c.Problem(prob)
			}
			failed = true
			continue
		}
		if c.Out.Raw([]byte(line)) != nil || c.Out.Broken() {
			break
		}
	}
	return failed
}

func entryHistoryCommand() *Command {
	return &Command{
		Name:    "entry history",
		Summary: "List an entry's revisions, newest first",
		Usage:   "entry history <id|slug> [--limit <n>]",
		Output:  "records",
		Roles:   []string{"source"},
		Args:    CompleteEntry,
		Flags: []Flag{
			{Name: "limit", Value: "<n>", Help: "At most this many revisions (50 by default, at most 500)"},
		},
		Notes: "Prints a kb-revision record per revision: its rev, the change that made it, the author, the time and " +
			"the change's message. Online reads are kept in the cache; knowledgebase sync does not fetch history, so --offline " +
			"shows the revisions an online read kept.",
		Run: runEntryHistory,
	}
}

func runEntryHistory(c *Context) int {
	if len(c.Args) != 1 {
		return c.Usage("name one entry")
	}
	limit := 50
	if c.Flags.Has("limit") {
		n, err := strconv.Atoi(c.Flags.String("limit"))
		if err != nil || n < 1 || n > 500 {
			return c.Usage("--limit takes a number from 1 to 500")
		}
		limit = n
	}
	s, code := c.source()
	if s == nil {
		return code
	}
	defer s.close()
	if code != ExitOK {
		return code
	}
	ref := c.Args[0]
	var revisions []domain.Revision
	if s.offline {
		var err error
		revisions, err = s.cache.History(c.Ctx, ref, limit)
		if errors.Is(err, cache.ErrNotFound) {
			c.Problem(*s.problem(RuleNotSynced, "no history of %s in the cache: it keeps what knowledgebase entry history read online", ref))
			return ExitProblems
		}
		if err != nil {
			return c.Fail(err)
		}
	} else {
		var resp struct {
			Revisions []domain.Revision `json:"revisions"`
		}
		err := s.api.Get(c.Ctx, client.Path("entries", ref, "history"), map[string][]string{"limit": {strconv.Itoa(limit)}}, &resp)
		if client.NotFound(err) {
			c.Problem(*s.missing("entry", ref))
			return ExitProblems
		}
		if err != nil {
			return c.Report(err)
		}
		revisions = resp.Revisions
		s.keepHistory(revisions)
	}
	for _, r := range revisions {
		if c.Out.Record(r) != nil || c.Out.Broken() {
			break
		}
	}
	return ExitOK
}
