package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	kbrender "github.com/astr4liteEx/knowledgebase/internal/render"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// source is where a read command reads: the solo core's local SQLite
// database. There is no server and no second cache.
type source struct {
	c  *Context
	db *localDB
	// types holds each type read, and typeMiss each one not found, so a
	// command asks for a type once. keys is the same for key definitions.
	types    map[string]*domain.Type
	typeMiss map[string]*domain.Problem
	keys     map[string]*domain.KeyDef
	keyMiss  map[string]*domain.Problem
}

// source opens the command's local database, or reports why it cannot and
// returns the exit code.
func (c *Context) source() (*source, int) {
	db, code := c.openLocalRead()
	if db == nil {
		return nil, code
	}
	return &source{c: c, db: db,
		types: map[string]*domain.Type{}, typeMiss: map[string]*domain.Problem{},
		keys: map[string]*domain.KeyDef{}, keyMiss: map[string]*domain.Problem{}}, ExitOK
}

func (s *source) close() {
	if s.db != nil {
		s.db.close()
	}
}

// defaultEmit is the configured defaults.emit setting.
func (c *Context) defaultEmit() string {
	cfg, err := c.Config()
	if err != nil {
		return ""
	}
	return cfg.Get("defaults.emit")
}

// where is the path a problem about a read names.
func (s *source) where() string {
	if s.db == nil {
		return "knowledgebase.sqlite"
	}
	return s.db.path
}

func (s *source) problem(rule, format string, args ...any) *domain.Problem {
	return &domain.Problem{Path: s.where(), Rule: rule, Level: domain.LevelError, Message: fmt.Sprintf(format, args...)}
}

// missing is the problem for something a read did not find.
func (s *source) missing(what, name string) *domain.Problem {
	return s.problem(domain.RuleExists, "no %s %s", what, name)
}

// entry reads one published entry by ID or slug.
func (s *source) entry(ref string) (*domain.Entry, *domain.Problem, error) {
	e, err := s.db.st.Entry(s.c.Ctx, ref)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, s.missing("entry", ref), nil
	case err != nil:
		return nil, nil, err
	}
	return e, nil, nil
}

// entries lists the filter's selection from the local database. The store
// answers the type, tag, key and query parts it can; the rest is filtered
// here so several types and key filters work.
func (s *source) entries(f entryFilter) ([]*domain.Entry, error) {
	types := unique(f.Types)
	if len(types) == 0 {
		types = []string{""}
	}
	seen := map[string]bool{}
	var out []*domain.Entry
	for _, typ := range types {
		limit := f.Limit
		if limit > 0 {
			limit += len(out)
		}
		page, err := s.db.st.ListEntries(s.c.Ctx, store.EntryFilter{
			Type: typ, Tags: f.Tags, AllTags: allTags(f),
			Query: f.Query, Sort: f.Sort, Limit: limit,
		})
		if err != nil {
			return nil, err
		}
		for _, e := range page.Entries {
			if seen[e.ID] || !f.Match(e) {
				continue
			}
			seen[e.ID] = true
			out = append(out, e)
			if f.Limit > 0 && len(out) >= f.Limit {
				break
			}
		}
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
	}
	f.SortEntries(out)
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func allTags(f entryFilter) []string {
	if !f.AllTags {
		return nil
	}
	return f.Tags
}

// typeDef reads one type, once per command.
func (s *source) typeDef(name string) (*domain.Type, *domain.Problem, error) {
	if t, ok := s.types[name]; ok {
		return t, nil, nil
	}
	if p, ok := s.typeMiss[name]; ok {
		missing := *p
		return nil, &missing, nil
	}
	t, err := s.db.st.Type(s.c.Ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		p := s.missing("type", name)
		s.typeMiss[name] = p
		missing := *p
		return nil, &missing, nil
	}
	if err != nil {
		return nil, nil, err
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
	k, err := s.db.st.Key(s.c.Ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		p := s.missing("key definition", name)
		s.keyMiss[name] = p
		missing := *p
		return nil, &missing, nil
	}
	if err != nil {
		return nil, nil, err
	}
	s.keys[name] = k
	return k, nil, nil
}

// world is what templates resolve links in when knowledgebase renders the
// entries: the entries themselves, their types and, when links is set, the
// entries they link to, read from the local database once each.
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
			} else {
				w.AddEntry(&domain.Entry{ID: link.Target, Status: domain.StatusDeleted})
			}
		}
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
