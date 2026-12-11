package cli

import (
	"sort"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// Sort orders.
const (
	SortType    = "type"
	SortTitle   = "title"
	SortUpdated = "updated"
)

// entryFilter selects entries as entry get does. Types OR together. Tags OR,
// or AND with AllTags. Key values OR within one key name and AND across
// names. Query is full text. Sort is type (type, then slug), title (title
// ignoring ASCII case, then slug) or updated (newest first, then slug).
type entryFilter struct {
	Types   []string
	Tags    []string
	AllTags bool
	Keys    []domain.KeyValue
	Query   string
	Sort    string
	Limit   int
}

// KeyNames lists the filter's key names in first-seen order, with the
// values each may take.
func (f entryFilter) KeyNames() ([]string, map[string][]string) {
	var names []string
	values := map[string][]string{}
	for _, kv := range f.Keys {
		if _, ok := values[kv.Name]; !ok {
			names = append(names, kv.Name)
		}
		values[kv.Name] = append(values[kv.Name], kv.Value)
	}
	return names, values
}

// Match reports whether e passes the type, tag and key filters. Query is
// not checked here: the store's search index answers it.
func (f entryFilter) Match(e *domain.Entry) bool {
	if len(f.Types) > 0 && !contains(f.Types, e.Type) {
		return false
	}
	if len(f.Tags) > 0 {
		hits := 0
		for _, tag := range unique(f.Tags) {
			if contains(e.Tags, tag) {
				hits++
			}
		}
		if (f.AllTags && hits != len(unique(f.Tags))) || hits == 0 {
			return false
		}
	}
	names, values := f.KeyNames()
	for _, name := range names {
		found := false
		for _, value := range values[name] {
			if contains(e.Keys[name], value) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Less orders two entries as Sort says, with SQLite's NOCASE (ASCII letters
// only) for titles.
func (f entryFilter) Less(a, b *domain.Entry) bool {
	switch f.Sort {
	case SortTitle:
		if c := compareNoCase(a.Title, b.Title); c != 0 {
			return c < 0
		}
	case SortUpdated:
		if a.UpdatedAt != b.UpdatedAt {
			return a.UpdatedAt > b.UpdatedAt
		}
	default:
		if a.Type != b.Type {
			return a.Type < b.Type
		}
	}
	return a.Slug < b.Slug
}

// SortEntries orders entries in place as Sort says.
func (f entryFilter) SortEntries(entries []*domain.Entry) {
	sort.SliceStable(entries, func(i, j int) bool { return f.Less(entries[i], entries[j]) })
}

func compareNoCase(a, b string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		ca, cb := fold(a[i]), fold(b[i])
		if ca != cb {
			if ca < cb {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	}
	return 0
}

func fold(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + (byte('a') - byte('A'))
	}
	return c
}

func uniqueStrings(list []string) []string { return unique(list) }

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

func unique(list []string) []string {
	seen := make(map[string]bool, len(list))
	out := make([]string, 0, len(list))
	for _, item := range list {
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}
