package store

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

// EntryFilter selects entries for a list. Tags OR together; AllTags AND; a
// key filter is exact. Query is full text. Limit defaults to 100 and is capped
// at 1000.
type EntryFilter struct {
	Type           string
	Tags           []string
	AllTags        []string
	KeyName        string
	KeyValue       string
	Query          string
	Sort           string // type, title, updated
	Limit          int
	Offset         int
	IncludeDeleted bool
	// SkipCount leaves Total unset and sets More instead: for a fragment
	// that needs only the page and whether another follows, not the cost of
	// counting every match.
	SkipCount bool
}

// EntryPage is one page and the total matching count.
type EntryPage struct {
	Entries []*domain.Entry
	// Total is how many entries match the filter. It is 0 when the filter
	// asked to skip the count, which costs a scan of every match.
	Total int
	// More reports that another page follows. It is set only when the count
	// was skipped, from one row read ahead of the page.
	More bool
}

// LookupMatch is one key value and the published entries carrying it.
type LookupMatch struct {
	Value   string
	Entries []*domain.Entry
}

// TagCount is one tag and the number of published entries carrying it.
type TagCount struct {
	Tag   string
	Count int
}

// Entry returns one published entry by ID or slug.
func (s *Store) Entry(ctx context.Context, idOrSlug string) (*domain.Entry, error) {
	return s.entryBy(ctx, idOrSlug, false)
}

// EntryAny returns one entry by ID or slug, including a tombstone.
func (s *Store) EntryAny(ctx context.Context, idOrSlug string) (*domain.Entry, error) {
	return s.entryBy(ctx, idOrSlug, true)
}

func (s *Store) entryBy(ctx context.Context, idOrSlug string, anyStatus bool) (*domain.Entry, error) {
	query := "SELECT data FROM entries WHERE (id = ? OR slug = ?)"
	args := []any{idOrSlug, idOrSlug}
	if !anyStatus {
		query += " AND status = 'published'"
	}
	query += " LIMIT 1"
	var data string
	if err := s.read.QueryRowContext(ctx, query, args...).Scan(&data); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var entry domain.Entry
	if err := json.Unmarshal([]byte(data), &entry); err != nil {
		return nil, fmt.Errorf("store: decode entry %q: %w", idOrSlug, err)
	}
	return &entry, nil
}

// ListEntries returns a filtered page of published entries, or tombstones
// when IncludeDeleted is set.
func (s *Store) ListEntries(ctx context.Context, filter EntryFilter) (*EntryPage, error) {
	where := []string{"1 = 1"}
	var args []any
	if !filter.IncludeDeleted {
		where = append(where, "e.status = 'published'")
	}
	if filter.Type != "" {
		where = append(where, "e.type = ?")
		args = append(args, filter.Type)
	}
	if len(filter.Tags) > 0 {
		where = append(where, "EXISTS (SELECT 1 FROM entry_tags et WHERE et.entry_id = e.id AND et.tag IN ("+placeholders(len(filter.Tags))+"))")
		for _, tag := range filter.Tags {
			args = append(args, tag)
		}
	}
	if len(filter.AllTags) > 0 {
		where = append(where, "(SELECT COUNT(DISTINCT et.tag) FROM entry_tags et WHERE et.entry_id = e.id AND et.tag IN ("+placeholders(len(filter.AllTags))+")) = ?")
		for _, tag := range filter.AllTags {
			args = append(args, tag)
		}
		args = append(args, len(filter.AllTags))
	}
	if filter.KeyName != "" {
		where = append(where, "EXISTS (SELECT 1 FROM entry_keys ek WHERE ek.entry_id = e.id AND ek.key_name = ? AND ek.value = ?)")
		args = append(args, filter.KeyName, filter.KeyValue)
	}
	// A full-text search joins the index so the match drives the query: the
	// index yields the matching IDs once, and entries are read from there,
	// rather than the planner probing the index once per candidate row.
	join := ""
	if strings.TrimSpace(filter.Query) != "" {
		if s.fts {
			join = " JOIN entries_fts ON entries_fts.entry_id = e.id"
			where = append(where, "entries_fts MATCH ?")
			args = append(args, search.FTSQuery(filter.Query))
		} else {
			term := search.LikePattern(filter.Query)
			where = append(where, "(e.title LIKE ? OR e.summary LIKE ? OR e.search_body LIKE ?)")
			args = append(args, term, term, term)
		}
	}
	whereSQL := strings.Join(where, " AND ")
	order := "e.type, e.slug"
	switch filter.Sort {
	case "title":
		order = "e.title COLLATE NOCASE, e.slug"
	case "updated":
		order = "e.updated_at DESC, e.slug"
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	var total int
	probe := limit
	if filter.SkipCount {
		// One row past the page tells an htmx fragment or a live refresh
		// whether a next page exists without counting every match.
		probe++
	} else {
		countQuery := "SELECT COUNT(*) FROM entries e" + join + " WHERE " + whereSQL
		if err := s.read.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
			return nil, err
		}
	}
	query := "SELECT e.data FROM entries e" + join + " WHERE " + whereSQL + " ORDER BY " + order + " LIMIT ? OFFSET ?"
	queryArgs := append(append([]any(nil), args...), probe, offset)
	rows, err := s.read.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := &EntryPage{Entries: []*domain.Entry{}, Total: total}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var entry domain.Entry
		if err := json.Unmarshal([]byte(data), &entry); err != nil {
			return nil, err
		}
		page.Entries = append(page.Entries, &entry)
	}
	if filter.SkipCount && len(page.Entries) > limit {
		page.Entries = page.Entries[:limit]
		page.More = true
	}
	return page, rows.Err()
}

// Lookup returns published entries for each requested key value, in the order
// the values were given. Unknown values return an empty slice.
func (s *Store) Lookup(ctx context.Context, keyName string, values []string, typeName string) ([]LookupMatch, error) {
	matches := make([]LookupMatch, 0, len(values))
	if len(values) == 0 {
		return matches, nil
	}
	unique := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		unique = append(unique, value)
	}
	query := "SELECT ek.value, e.data FROM entry_keys ek JOIN entries e ON e.id = ek.entry_id " +
		"WHERE ek.key_name = ? AND e.status = 'published' AND ek.value IN (" + placeholders(len(unique)) + ")"
	args := []any{keyName}
	for _, value := range unique {
		args = append(args, value)
	}
	if typeName != "" {
		query += " AND e.type = ?"
		args = append(args, typeName)
	}
	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byValue := make(map[string][]*domain.Entry, len(unique))
	for rows.Next() {
		var value, data string
		if err := rows.Scan(&value, &data); err != nil {
			return nil, err
		}
		var entry domain.Entry
		if err := json.Unmarshal([]byte(data), &entry); err != nil {
			return nil, err
		}
		byValue[value] = append(byValue[value], &entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for value := range byValue {
		sort.Slice(byValue[value], func(i, j int) bool {
			if byValue[value][i].Slug != byValue[value][j].Slug {
				return byValue[value][i].Slug < byValue[value][j].Slug
			}
			return byValue[value][i].ID < byValue[value][j].ID
		})
	}
	for _, value := range unique {
		matches = append(matches, LookupMatch{Value: value, Entries: byValue[value]})
	}
	return matches, nil
}

// EntryVersion returns one stored revision's entry snapshot.
func (s *Store) EntryVersion(ctx context.Context, entryID, rev string) (*domain.Entry, error) {
	var data string
	err := s.read.QueryRowContext(ctx,
		"SELECT data FROM entry_versions WHERE entry_id = ? AND rev = ? ORDER BY sequence DESC LIMIT 1",
		entryID, rev).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var entry domain.Entry
	if err := json.Unmarshal([]byte(data), &entry); err != nil {
		return nil, err
	}
	return &entry, nil
}

// IncomingLinks returns the published links pointing at targetID.
func (s *Store) IncomingLinks(ctx context.Context, targetID string) ([]domain.LinkRef, error) {
	rows, err := s.read.QueryContext(ctx, `
		SELECT from_id, relation, to_id FROM entry_links
		WHERE to_id = ? ORDER BY from_id, relation`, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.LinkRef
	for rows.Next() {
		var ref domain.LinkRef
		if err := rows.Scan(&ref.FromID, &ref.Relation, &ref.Target); err != nil {
			return nil, err
		}
		out = append(out, ref)
	}
	return out, rows.Err()
}

// TagCounts returns tags used by published entries, ordered by tag.
func (s *Store) TagCounts(ctx context.Context) ([]TagCount, error) {
	rows, err := s.read.QueryContext(ctx, `
		SELECT et.tag, COUNT(*)
		FROM entry_tags et
		JOIN entries e ON e.id = et.entry_id
		WHERE e.status = 'published'
		GROUP BY et.tag
		ORDER BY et.tag`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TagCount
	for rows.Next() {
		var tag string
		var count int
		if err := rows.Scan(&tag, &count); err != nil {
			return nil, err
		}
		out = append(out, TagCount{Tag: tag, Count: count})
	}
	return out, rows.Err()
}

// History returns an entry's revisions, newest first. Tombstones are included.
func (s *Store) History(ctx context.Context, entryID string, limit int) ([]domain.Revision, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.read.QueryContext(ctx, `
		SELECT v.change_id, v.data, v.sequence, v.created_at,
		       COALESCE(c.author_id, ''), COALESCE(c.author_name, ''), COALESCE(c.message, '')
		FROM entry_versions v
		LEFT JOIN changes c ON c.id = v.change_id
		WHERE v.entry_id = ?
		ORDER BY v.sequence DESC, v.rev DESC
		LIMIT ?`, entryID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Revision
	for rows.Next() {
		var changeID, data, created, authorID, authorName, message string
		var sequence int64
		if err := rows.Scan(&changeID, &data, &sequence, &created, &authorID, &authorName, &message); err != nil {
			return nil, err
		}
		var entry domain.Entry
		if err := json.Unmarshal([]byte(data), &entry); err != nil {
			return nil, err
		}
		out = append(out, domain.Revision{
			Kind: domain.KindRevision, SchemaVersion: domain.SchemaVersion,
			EntryID: entryID, Rev: entry.Rev, ChangeID: changeID,
			Author:  domain.Author{ID: authorID, Name: authorName},
			Message: message, CreatedAt: created, Status: entry.Status,
			Sequence: sequence, Slug: entry.Slug, Title: entry.Title, Type: entry.Type,
		})
	}
	return out, rows.Err()
}

// ChangelogFilter selects changelog rows; its zero value selects the newest
// 100. Times are UTC RFC 3339 with Z, as the changelog stores them, and both
// bounds are inclusive. Entry matches an entry ID or slug.
type ChangelogFilter struct {
	SinceSeq  int64
	SinceTime string
	UntilTime string
	Entry     string
	Type      string
	// Limit defaults to 100 and is capped at 1000.
	Limit int
}

// Changelog returns applied change rows, newest first. It is the store side of
// `knowledgebase log`.
func (s *Store) Changelog(ctx context.Context, filter ChangelogFilter) ([]domain.LogEntry, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	query := `SELECT sequence, time, author_id, author_name, action, change_id,
	                 entry_id, slug, title, type, message, forced
	          FROM changelog`
	var where []string
	var args []any
	if filter.SinceSeq > 0 {
		where = append(where, "sequence >= ?")
		args = append(args, filter.SinceSeq)
	}
	if filter.SinceTime != "" {
		where = append(where, "time >= ?")
		args = append(args, filter.SinceTime)
	}
	if filter.UntilTime != "" {
		where = append(where, "time <= ?")
		args = append(args, filter.UntilTime)
	}
	if filter.Entry != "" {
		where = append(where, "(entry_id = ? OR slug = ?)")
		args = append(args, filter.Entry, filter.Entry)
	}
	if filter.Type != "" {
		where = append(where, "type = ?")
		args = append(args, filter.Type)
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY sequence DESC, id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.LogEntry
	for rows.Next() {
		var row domain.LogEntry
		var forced int
		row.Kind = domain.KindLog
		row.SchemaVersion = domain.SchemaVersion
		if err := rows.Scan(&row.Sequence, &row.Time, &row.Author.ID, &row.Author.Name,
			&row.Action, &row.ChangeID, &row.EntryID, &row.Slug, &row.Title, &row.Type,
			&row.Message, &forced); err != nil {
			return nil, err
		}
		row.Forced = forced != 0
		out = append(out, row)
	}
	return out, rows.Err()
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	parts := make([]string, n)
	for i := range parts {
		parts[i] = "?"
	}
	return strings.Join(parts, ",")
}

// KeyUsage counts published entries carrying one registry key.
func (s *Store) KeyUsage(ctx context.Context, name string) (int, error) {
	var count int
	err := s.read.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT ek.entry_id)
		FROM entry_keys ek
		JOIN entries e ON e.id = ek.entry_id
		WHERE ek.key_name = ? AND e.status = 'published'`, name).Scan(&count)
	return count, err
}
