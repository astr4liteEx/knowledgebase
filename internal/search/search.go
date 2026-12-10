// Package search is the full-text search that knowledgebase-server's store and knowledgebase's
// client cache share: the text an entry is indexed by and the FTS5 query a
// search becomes. Both sides index and query through these functions, so an
// offline --query over the cache finds what the same query finds online.
// See .design/11-client-cache-and-sync.md.
package search

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// Body flattens an entry's title, summary, tags, key names and values and
// content (field names and values, in name order) into the text the FTS body
// column and the LIKE fallback search.
func Body(e *domain.Entry) string {
	var parts []string
	parts = append(parts, e.Title, e.Summary)
	parts = append(parts, e.Tags...)
	for _, kv := range e.KeyValues() {
		parts = append(parts, kv.Name, kv.Value)
	}
	var keys []string
	for key := range e.Content {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		parts = append(parts, key)
		parts = append(parts, flatten(e.Content[key])...)
	}
	return strings.Join(parts, " ")
}

// Tags is the FTS tags column: the entry's tags, space separated.
func Tags(e *domain.Entry) string { return strings.Join(e.Tags, " ") }

// Keys is the FTS keys column: the entry's key values in name then value
// order, space separated.
func Keys(e *domain.Entry) string {
	var values []string
	for _, kv := range e.KeyValues() {
		values = append(values, kv.Value)
	}
	return strings.Join(values, " ")
}

// FTSQuery turns free text into a safe FTS5 conjunction of quoted terms, so
// no character the user types is read as FTS5 syntax.
func FTSQuery(q string) string {
	terms := strings.Fields(q)
	if len(terms) == 0 {
		return `""`
	}
	parts := make([]string, 0, len(terms))
	for _, term := range terms {
		term = strings.ReplaceAll(term, `"`, `""`)
		parts = append(parts, `"`+term+`"`)
	}
	return strings.Join(parts, " AND ")
}

// LikePattern is the LIKE fallback's pattern for a query when FTS5 is not
// available: the whole query as one substring.
func LikePattern(q string) string { return "%" + q + "%" }

func flatten(value any) []string {
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		return []string{v}
	case bool:
		return []string{fmt.Sprint(v)}
	case json.Number:
		return []string{v.String()}
	case float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return []string{fmt.Sprint(v)}
	case []string:
		return v
	case []any:
		var out []string
		for _, item := range v {
			out = append(out, flatten(item)...)
		}
		return out
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var out []string
		for _, key := range keys {
			out = append(out, key)
			out = append(out, flatten(v[key])...)
		}
		return out
	default:
		return []string{fmt.Sprint(v)}
	}
}
