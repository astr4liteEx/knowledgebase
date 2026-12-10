package cache

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/search"
)

// Entry reads one published entry by ID or slug. A tombstone is
// ErrDeleted; an entry the cache never held is ErrNotFound.
func (c *Cache) Entry(ctx context.Context, idOrSlug string) (*domain.Entry, error) {
	status, data, err := c.entryRow(ctx, idOrSlug)
	if err != nil {
		return nil, err
	}
	if status == string(domain.StatusDeleted) {
		return nil, ErrDeleted
	}
	return decodeEntry(c.path, data)
}

// entryRow finds an entry by ID, else by slug, preferring a published row.
func (c *Cache) entryRow(ctx context.Context, idOrSlug string) (string, string, error) {
	var status, data string
	err := c.db.QueryRowContext(ctx, "SELECT status, data FROM entries WHERE id = ?", idOrSlug).Scan(&status, &data)
	if errors.Is(err, sql.ErrNoRows) {
		err = c.db.QueryRowContext(ctx,
			"SELECT status, data FROM entries WHERE slug = ? ORDER BY status = 'published' DESC, id LIMIT 1",
			idOrSlug).Scan(&status, &data)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", classify(c.path, err)
	}
	return status, data, nil
}

func decodeEntry(path, data string) (*domain.Entry, error) {
	var e domain.Entry
	if err := json.Unmarshal([]byte(data), &e); err != nil {
		return nil, fmt.Errorf("%w: %s: an entry row: %v", ErrCorrupt, path, err)
	}
	return &e, nil
}

// Entries lists the published entries the filter selects, in its order.
func (c *Cache) Entries(ctx context.Context, f Filter) ([]*domain.Entry, error) {
	where := []string{"e.status = 'published'"}
	var args []any
	if types := unique(f.Types); len(types) > 0 {
		where = append(where, "e.type IN ("+placeholders(len(types))+")")
		args = appendStrings(args, types)
	}
	// The tag, key and search filters are subqueries on their indexes, so a
	// filter reads the rows it names rather than testing every entry.
	if tags := unique(f.Tags); len(tags) > 0 {
		if f.AllTags {
			where = append(where, "e.id IN (SELECT entry_id FROM entry_tags WHERE tag IN ("+placeholders(len(tags))+") GROUP BY entry_id HAVING COUNT(DISTINCT tag) = ?)")
			args = append(appendStrings(args, tags), len(tags))
		} else {
			where = append(where, "e.id IN (SELECT entry_id FROM entry_tags WHERE tag IN ("+placeholders(len(tags))+"))")
			args = appendStrings(args, tags)
		}
	}
	names, values := f.KeyNames()
	for _, name := range names {
		vals := unique(values[name])
		where = append(where, "e.id IN (SELECT entry_id FROM entry_keys WHERE key_name = ? AND value IN ("+placeholders(len(vals))+"))")
		args = appendStrings(append(args, name), vals)
	}
	if strings.TrimSpace(f.Query) != "" {
		if c.fts {
			where = append(where, "e.rowid IN (SELECT rowid FROM entries_fts WHERE entries_fts MATCH ?)")
			args = append(args, search.FTSQuery(f.Query))
		} else {
			term := search.LikePattern(f.Query)
			where = append(where, "(e.title LIKE ? OR e.summary LIKE ? OR e.search_body LIKE ?)")
			args = append(args, term, term, term)
		}
	}
	query := "SELECT e.data FROM entries e WHERE " + strings.Join(where, " AND ") + " ORDER BY " + f.orderSQL()
	if f.Limit > 0 {
		query += " LIMIT ?"
		args = append(args, f.Limit)
	}
	rows, err := c.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classify(c.path, err)
	}
	var datas []string
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			rows.Close()
			return nil, classify(c.path, err)
		}
		datas = append(datas, data)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, classify(c.path, err)
	}
	out := make([]*domain.Entry, 0, len(datas))
	for _, data := range datas {
		e, err := decodeEntry(c.path, data)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func appendStrings(args []any, values []string) []any {
	for _, v := range values {
		args = append(args, v)
	}
	return args
}

// Types lists the cached types by name.
func (c *Cache) Types(ctx context.Context) ([]*domain.Type, error) {
	datas, err := c.strings(ctx, "SELECT data FROM types ORDER BY name")
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Type, 0, len(datas))
	for _, data := range datas {
		var t domain.Type
		if err := json.Unmarshal([]byte(data), &t); err != nil {
			return nil, fmt.Errorf("%w: %s: a type row: %v", ErrCorrupt, c.path, err)
		}
		out = append(out, &t)
	}
	return out, nil
}

// Type reads one type, or ErrNotFound.
func (c *Cache) Type(ctx context.Context, name string) (*domain.Type, error) {
	var data string
	err := c.db.QueryRowContext(ctx, "SELECT data FROM types WHERE name = ?", name).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, classify(c.path, err)
	}
	var t domain.Type
	if err := json.Unmarshal([]byte(data), &t); err != nil {
		return nil, fmt.Errorf("%w: %s: type %s: %v", ErrCorrupt, c.path, name, err)
	}
	return &t, nil
}

// Keys lists the cached key definitions by name.
func (c *Cache) Keys(ctx context.Context) ([]*domain.KeyDef, error) {
	datas, err := c.strings(ctx, "SELECT data FROM keys ORDER BY name")
	if err != nil {
		return nil, err
	}
	out := make([]*domain.KeyDef, 0, len(datas))
	for _, data := range datas {
		var k domain.KeyDef
		if err := json.Unmarshal([]byte(data), &k); err != nil {
			return nil, fmt.Errorf("%w: %s: a key row: %v", ErrCorrupt, c.path, err)
		}
		out = append(out, &k)
	}
	return out, nil
}

// Key reads one key definition, or ErrNotFound.
func (c *Cache) Key(ctx context.Context, name string) (*domain.KeyDef, error) {
	var data string
	err := c.db.QueryRowContext(ctx, "SELECT data FROM keys WHERE name = ?", name).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, classify(c.path, err)
	}
	var k domain.KeyDef
	if err := json.Unmarshal([]byte(data), &k); err != nil {
		return nil, fmt.Errorf("%w: %s: key %s: %v", ErrCorrupt, c.path, name, err)
	}
	return &k, nil
}

// History reads the revisions online history reads kept for an entry,
// named by ID or slug, newest first, at most limit (0: all). An entry with
// none kept is ErrNotFound.
func (c *Cache) History(ctx context.Context, idOrSlug string, limit int) ([]domain.Revision, error) {
	id := idOrSlug
	if !domain.IsEntryID(idOrSlug) {
		err := c.db.QueryRowContext(ctx, "SELECT id FROM entries WHERE slug = ? ORDER BY status = 'published' DESC, id LIMIT 1", idOrSlug).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, classify(c.path, err)
		}
	}
	query := "SELECT data FROM revisions WHERE entry_id = ? ORDER BY sequence DESC, rev DESC"
	args := []any{id}
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	datas, err := c.strings(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if len(datas) == 0 {
		return nil, ErrNotFound
	}
	out := make([]domain.Revision, 0, len(datas))
	for _, data := range datas {
		var r domain.Revision
		if err := json.Unmarshal([]byte(data), &r); err != nil {
			return nil, fmt.Errorf("%w: %s: a revision row: %v", ErrCorrupt, c.path, err)
		}
		out = append(out, r)
	}
	return out, nil
}

// strings runs a query of one text column and collects it.
func (c *Cache) strings(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := c.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classify(c.path, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, classify(c.path, err)
		}
		out = append(out, s)
	}
	return out, classify(c.path, rows.Err())
}

// World is the cache as the published world templates resolve links in,
// for offline rendering. Lookups that fail read as absent.
func (c *Cache) World(ctx context.Context) domain.World { return cacheWorld{c: c, ctx: ctx} }

type cacheWorld struct {
	c   *Cache
	ctx context.Context
}

func (w cacheWorld) Type(name string) (*domain.Type, bool) {
	t, err := w.c.Type(w.ctx, name)
	return t, err == nil
}

func (w cacheWorld) Key(name string) (*domain.KeyDef, bool) {
	k, err := w.c.Key(w.ctx, name)
	return k, err == nil
}

// Entry finds an entry by ID; a tombstone comes back marked deleted, as the
// World contract asks.
func (w cacheWorld) Entry(id string) (*domain.Entry, bool) {
	var status, data string
	if err := w.c.db.QueryRowContext(w.ctx, "SELECT status, data FROM entries WHERE id = ?", id).Scan(&status, &data); err != nil {
		return nil, false
	}
	if status == string(domain.StatusDeleted) {
		return &domain.Entry{ID: id, Status: domain.StatusDeleted}, true
	}
	e, err := decodeEntry(w.c.path, data)
	return e, err == nil
}

func (w cacheWorld) EntryBySlug(slug string) (*domain.Entry, bool) {
	e, err := w.c.Entry(w.ctx, slug)
	return e, err == nil && e.Slug == slug
}

func (w cacheWorld) IncomingLinks(targetID string) []domain.LinkRef {
	rows, err := w.c.db.QueryContext(w.ctx, `
		SELECT l.from_id, l.relation, l.to_id FROM entry_links l
		JOIN entries e ON e.id = l.from_id AND e.status = 'published'
		WHERE l.to_id = ? ORDER BY l.from_id, l.relation`, targetID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []domain.LinkRef
	for rows.Next() {
		var ref domain.LinkRef
		if rows.Scan(&ref.FromID, &ref.Relation, &ref.Target) == nil {
			out = append(out, ref)
		}
	}
	return out
}

// Candidate is one completion word and its description.
type Candidate struct {
	Name string
	Help string
}

// TypeCandidates are the cached type names, with their titles.
func (c *Cache) TypeCandidates(ctx context.Context) ([]Candidate, error) {
	types, err := c.Types(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(types))
	for _, t := range types {
		out = append(out, Candidate{Name: t.Name, Help: t.Title})
	}
	return out, nil
}

// KeyCandidates are the cached key definitions, with their titles.
func (c *Cache) KeyCandidates(ctx context.Context) ([]Candidate, error) {
	keys, err := c.Keys(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(keys))
	for _, k := range keys {
		out = append(out, Candidate{Name: k.Name, Help: k.Title})
	}
	return out, nil
}

// TagCandidates are the tags of cached published entries, with counts.
func (c *Cache) TagCandidates(ctx context.Context) ([]Candidate, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT et.tag, COUNT(*) FROM entry_tags et
		JOIN entries e ON e.id = et.entry_id AND e.status = 'published'
		GROUP BY et.tag ORDER BY et.tag`)
	if err != nil {
		return nil, classify(c.path, err)
	}
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var tag string
		var n int
		if err := rows.Scan(&tag, &n); err != nil {
			return nil, classify(c.path, err)
		}
		out = append(out, Candidate{Name: tag, Help: fmt.Sprintf("%d %s", n, plural(n, "entry", "entries"))})
	}
	return out, classify(c.path, rows.Err())
}

// EntryCandidates are the cached published entries by slug, or by ID when
// ids is true, with their titles.
func (c *Cache) EntryCandidates(ctx context.Context, ids bool) ([]Candidate, error) {
	column := "slug"
	if ids {
		column = "id"
	}
	rows, err := c.db.QueryContext(ctx, "SELECT "+column+", title FROM entries WHERE status = 'published' ORDER BY "+column)
	if err != nil {
		return nil, classify(c.path, err)
	}
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var name, title string
		if err := rows.Scan(&name, &title); err != nil {
			return nil, classify(c.path, err)
		}
		out = append(out, Candidate{Name: name, Help: title})
	}
	return out, classify(c.path, rows.Err())
}

// FormatCandidates are the formats knowledgebase render knows: json, markdown and
// text, and every renderer a cached type defines.
func (c *Cache) FormatCandidates(ctx context.Context) ([]Candidate, error) {
	types, err := c.Types(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string][]string{"json": nil, "markdown": nil, "text": nil}
	for _, t := range types {
		for name := range t.Renderers {
			seen[name] = append(seen[name], t.Name)
		}
	}
	return describeNames(seen, map[string]string{
		"json": "kb-entry records", "markdown": "Markdown document", "text": "plain text",
	}), nil
}

// EmitCandidates are the emits knowledgebase entry get --emit knows: kb-entry, and
// every emit a cached type defines.
func (c *Cache) EmitCandidates(ctx context.Context) ([]Candidate, error) {
	types, err := c.Types(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string][]string{domain.KindEntry: nil}
	for _, t := range types {
		for _, emit := range t.Emits {
			seen[emit.Name] = append(seen[emit.Name], t.Name)
		}
	}
	return describeNames(seen, map[string]string{domain.KindEntry: "the entry record"}), nil
}

// describeNames lists names in order, each described by a fixed text or by
// the types that define it.
func describeNames(names map[string][]string, fixed map[string]string) []Candidate {
	out := make([]Candidate, 0, len(names))
	for name, types := range names {
		help := fixed[name]
		if help == "" {
			sort.Strings(types)
			help = strings.Join(types, ", ")
		}
		out = append(out, Candidate{Name: name, Help: help})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
