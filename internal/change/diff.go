package change

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/astr4liteEx/kb/internal/domain"
)

// Diff is the deterministic structured diff of a change.
type Diff struct {
	Ops  []OpDiff `json:"ops"`
	Text string   `json:"text"`
}

// OpDiff is one entry's part of a diff.
type OpDiff struct {
	Op      domain.OpKind `json:"op"`
	EntryID string        `json:"entry_id"`
	Slug    string        `json:"slug,omitempty"`
	Title   string        `json:"title,omitempty"`
	Added   *domain.Entry `json:"added,omitempty"`
	Removed *domain.Entry `json:"removed,omitempty"`
	Fields  []FieldDiff   `json:"fields,omitempty"`
}

// FieldDiff is one changed member or content field.
type FieldDiff struct {
	Name   string `json:"name"`
	Before any    `json:"before,omitempty"`
	After  any    `json:"after,omitempty"`
}

// BuildDiff computes the structured diff and a unified text view.
func BuildDiff(change *domain.Change) Diff {
	diff := Diff{Ops: []OpDiff{}}
	var text strings.Builder
	for _, op := range change.Ops {
		entry := op.After
		if op.Op == domain.OpRemove {
			entry = op.Before
		}
		opDiff := OpDiff{Op: op.Op, EntryID: op.EntryID}
		if entry != nil {
			opDiff.Slug, opDiff.Title = entry.Slug, entry.Title
		}
		switch op.Op {
		case domain.OpAdd:
			opDiff.Added = op.After
			if op.After != nil {
				fmt.Fprintf(&text, "+++ %s\n", op.After.Slug)
				fmt.Fprintf(&text, "+%s\n", stringOrEmpty(op.After.Title))
			}
		case domain.OpRemove:
			opDiff.Removed = op.Before
			if op.Before != nil {
				fmt.Fprintf(&text, "--- %s\n", op.Before.Slug)
				fmt.Fprintf(&text, "-%s\n", stringOrEmpty(op.Before.Title))
			}
		case domain.OpSet:
			fields := diffEntries(op.Before, op.After)
			opDiff.Fields = fields
			text.WriteString(diffText(op.Before, op.After, fields))
		}
		diff.Ops = append(diff.Ops, opDiff)
	}
	diff.Text = text.String()
	return diff
}

func diffEntries(before, after *domain.Entry) []FieldDiff {
	if before == nil || after == nil {
		return nil
	}
	var out []FieldDiff
	add := func(name string, a, b any) {
		ja, _ := json.Marshal(a)
		jb, _ := json.Marshal(b)
		if string(ja) != string(jb) {
			out = append(out, FieldDiff{Name: name, Before: a, After: b})
		}
	}
	add("title", before.Title, after.Title)
	add("summary", before.Summary, after.Summary)
	add("tags", before.Tags, after.Tags)
	add("keys", before.Keys, after.Keys)
	add("links", before.Links, after.Links)
	names := map[string]bool{}
	for name := range before.Content {
		names[name] = true
	}
	for name := range after.Content {
		names[name] = true
	}
	content := make([]string, 0, len(names))
	for name := range names {
		content = append(content, name)
	}
	sort.Strings(content)
	for _, name := range content {
		add("content."+name, before.Content[name], after.Content[name])
	}
	return out
}

func diffText(before, after *domain.Entry, fields []FieldDiff) string {
	if before == nil || after == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", before.Slug, after.Slug)
	for _, field := range fields {
		fmt.Fprintf(&b, "-%s: %s\n+%s: %s\n", field.Name, renderValue(field.Before), field.Name, renderValue(field.After))
	}
	return b.String()
}

func renderValue(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(data)
}

func stringOrEmpty(value string) string { return value }
