package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func entryGetCommand() *Command {
	return &Command{
		Name:    "entry get",
		Summary: "Read entries by ID or slug, or select them with filters",
		Usage: "entry get [<id|slug>...] [--type <type>]... [--tag <tag>]... [--all-tags] [--key <name>=<value>]... " +
			"[--query <text>] [--sort type|title|updated] [--limit <n>] [--emit <name>] [--table]",
		Output: "records",
		Roles:  []string{"source"},
		Args:   CompleteEntry,
		Flags: []Flag{
			{Name: "type", Value: "<type>", Help: "Entries of this type; several OR together", Repeat: true, Complete: CompleteType},
			{Name: "tag", Value: "<tag>", Help: "Entries with this tag; several OR together", Repeat: true, Complete: CompleteTag},
			{Name: "all-tags", Help: "Entries with every --tag, not any"},
			{Name: "key", Value: "<name>=<value>", Help: "Entries with this exact key value; values of one key OR, keys AND", Repeat: true},
			{Name: "query", Value: "<text>", Help: "Full-text search over titles, summaries, content, tags and keys"},
			{Name: "sort", Value: "<order>", Help: "type (then slug, the default), title, or updated (newest first)"},
			{Name: "limit", Value: "<n>", Help: "At most this many entries"},
			{Name: "emit", Value: "<name>", Help: "Print each entry through its type's emit; kb-entry is the record itself", Complete: CompleteEmit},
			{Name: "table", Help: "On a terminal, a table even for one entry"},
		},
		Notes: "Names an entry by ID or slug, or selects entries with filters; name entries or filter them, not both. " +
			"With neither, every published entry. Each entry named but not found is a problem, and the others still " +
			"come out. Reads the local database. Prints kb-entry records, or with --emit the type's projection, such " +
			"as finding. On a terminal one entry is shown in detail, with its Markdown, and several as a table. The " +
			"default emit is the defaults.emit setting.",
		Run: runEntryGet,
	}
}

// selectionFlags are entry get's filters: given any, it selects rather
// than names.
var selectionFlags = []string{"type", "tag", "all-tags", "key", "query", "sort", "limit"}

func runEntryGet(c *Context) int {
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
	entries, failed, code := c.readSelection(s, f)
	if code != ExitOK {
		return code
	}
	emit := c.Flags.String("emit")
	if emit == "" {
		emit = c.defaultEmit()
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
func (c *Context) readSelection(s *source, f entryFilter) ([]*domain.Entry, bool, int) {
	failed := false
	var entries []*domain.Entry
	if len(c.Args) > 0 {
		seen := map[string]bool{}
		for _, ref := range c.Args {
			e, p, err := s.entry(ref)
			if err != nil {
				return nil, false, c.Fail(err)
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
			return nil, false, c.Fail(err)
		}
	}
	return entries, failed, ExitOK
}

// entryFilter reads entry get's filters, or reports a usage error.
func (c *Context) entryFilter() (entryFilter, int) {
	f := entryFilter{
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
	case "", SortType, SortTitle, SortUpdated:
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
	st := c.Out.Style()
	c.Out.Detail(func(rec map[string]any) string { return c.entryView(s, e, st, rec) })
}

// entryPreview is the picker's view of the focused entry. It uses the same
// detail view as entry get, without colour, cut to the picker's window.
func (c *Context) entryPreview(s *source, e *domain.Entry, width, height int) string {
	rec := map[string]any{}
	if data, err := json.Marshal(e); err == nil {
		_ = json.Unmarshal(data, &rec)
	}
	text := c.entryView(s, e, Style{Width: width}, rec)
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	limit := height
	if limit <= 0 {
		limit = 20
	}
	if len(lines) > limit {
		more := len(lines) - limit + 1
		lines = append(lines[:limit-1], fmt.Sprintf("… %d more lines", more))
	}
	for i, line := range lines {
		if width > 0 {
			lines[i] = cut(line, width)
		}
	}
	return strings.Join(lines, "\n")
}

// entryView renders the terminal detail for one entry.
func (c *Context) entryView(s *source, e *domain.Entry, st Style, rec map[string]any) string {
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
	return EntryDetailLinked(st, rec, rendered, slugs)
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
			"the change's message. Reads the local database's history.",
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
	entry, p, err := s.entry(ref)
	if err != nil {
		return c.Fail(err)
	}
	if p != nil {
		c.Problem(*p)
		return ExitProblems
	}
	revisions, err := s.db.st.History(c.Ctx, entry.ID, limit)
	if errors.Is(err, store.ErrNotFound) {
		c.Problem(*s.missing("entry", ref))
		return ExitProblems
	}
	if err != nil {
		return c.Fail(err)
	}
	for _, r := range revisions {
		if c.Out.Record(r) != nil || c.Out.Broken() {
			break
		}
	}
	return ExitOK
}
