package cache

import (
	"context"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// LookupBatch is the most values one SQLite lookup query takes. The default
// keeps a 100,000-value run to ten indexed queries, under SQLite's variable
// limit; tests lower it to run several.
var LookupBatch = 10000

// Lookup returns the published entries carrying each requested key value,
// filtered by type. Values with no entry are absent from the map; the caller
// treats that as no match. It reads entry_keys, so a pending overlay is not
// part of the answer: the client applies its own changes.
func (c *Cache) Lookup(ctx context.Context, keyName string, values []string, typeName string) (map[string][]*domain.Entry, error) {
	out := make(map[string][]*domain.Entry)
	unique := uniqueValues(values)
	batch := LookupBatch
	if batch <= 0 {
		batch = 10000
	}
	for start := 0; start < len(unique); start += batch {
		end := start + batch
		if end > len(unique) {
			end = len(unique)
		}
		chunk := unique[start:end]
		query := "SELECT ek.value, e.data FROM entry_keys ek JOIN entries e ON e.id = ek.entry_id " +
			"WHERE e.status = 'published' AND ek.key_name = ? AND ek.value IN (" + placeholders(len(chunk)) + ")"
		args := make([]any, 0, len(chunk)+2)
		args = append(args, keyName)
		for _, value := range chunk {
			args = append(args, value)
		}
		if typeName != "" {
			query += " AND e.type = ?"
			args = append(args, typeName)
		}
		query += " ORDER BY ek.value, e.slug, e.id"
		rows, err := c.db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, classify(c.path, err)
		}
		for rows.Next() {
			var value, data string
			if err := rows.Scan(&value, &data); err != nil {
				rows.Close()
				return nil, classify(c.path, err)
			}
			entry, err := decodeEntry(c.path, data)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out[value] = append(out[value], entry)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, classify(c.path, err)
		}
	}
	return out, nil
}

// uniqueValues keeps the first occurrence of each value, so the lookup
// sends each value once.
func uniqueValues(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
