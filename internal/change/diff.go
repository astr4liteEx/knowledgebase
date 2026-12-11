package change

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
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
				for _, field := range DiffEntries(nil, op.After) {
					fmt.Fprintf(&text, "+%s: %s\n", field.Name, renderValue(field.After))
				}
			}
		case domain.OpRemove:
			opDiff.Removed = op.Before
			if op.Before != nil {
				fmt.Fprintf(&text, "--- %s\n", op.Before.Slug)
				for _, field := range DiffEntries(op.Before, nil) {
					fmt.Fprintf(&text, "-%s: %s\n", field.Name, renderValue(field.Before))
				}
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

// DiffEntries compares two entry snapshots member by member. A nil snapshot
// is an empty entry, so an add lists every member it sets and a remove every
// member it clears.
func DiffEntries(before, after *domain.Entry) []FieldDiff {
	if before == nil && after == nil {
		return nil
	}
	if before == nil {
		before = &domain.Entry{}
	}
	if after == nil {
		after = &domain.Entry{}
	}
	return diffEntries(before, after)
}

func diffEntries(before, after *domain.Entry) []FieldDiff {
	if before == nil || after == nil {
		return nil
	}
	var out []FieldDiff
	add := func(name string, a, b any) {
		ja, _ := json.Marshal(a)
		jb, _ := json.Marshal(b)
		// Absent, null, empty string, list and map are the same "nothing".
		if string(ja) != string(jb) && !(emptyJSON(ja) && emptyJSON(jb)) {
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
	extras := map[string]bool{}
	for name := range before.Extra {
		extras[name] = true
	}
	for name := range after.Extra {
		extras[name] = true
	}
	extraNames := make([]string, 0, len(extras))
	for name := range extras {
		extraNames = append(extraNames, name)
	}
	sort.Strings(extraNames)
	for _, name := range extraNames {
		add(name, rawJSON(before.Extra[name]), rawJSON(after.Extra[name]))
	}
	return out
}

// rawJSON decodes a stored extension member so a diff prints its value, not
// an opaque RawMessage. A missing member is nil, the same "nothing" as the
// other absent members.
func rawJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return string(raw)
	}
	return value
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

func emptyJSON(data []byte) bool {
	switch string(data) {
	case "null", `""`, "[]", "{}":
		return true
	}
	return false
}

// DiffLine is one line of a line diff: Kind is " " (unchanged), "-" (only
// before) or "+" (only after).
type DiffLine struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// maxDiffCells bounds the longest-common-subsequence table. Larger inputs are
// shown as a whole replacement rather than spending unbounded memory.
const maxDiffCells = 4_000_000

// LineDiff compares two texts line by line using a longest common
// subsequence, after trimming the common prefix and suffix. The result is
// deterministic for the same inputs.
func LineDiff(before, after string) []DiffLine {
	a, b := splitDiffLines(before), splitDiffLines(after)
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	out := make([]DiffLine, 0, len(a)+len(b))
	for _, line := range a[:prefix] {
		out = append(out, DiffLine{Kind: " ", Text: line})
	}
	midA, midB := a[prefix:len(a)-suffix], b[prefix:len(b)-suffix]
	out = append(out, lcsDiff(midA, midB)...)
	for _, line := range a[len(a)-suffix:] {
		out = append(out, DiffLine{Kind: " ", Text: line})
	}
	return out
}

func lcsDiff(a, b []string) []DiffLine {
	out := make([]DiffLine, 0, len(a)+len(b))
	if (len(a)+1)*(len(b)+1) > maxDiffCells {
		for _, line := range a {
			out = append(out, DiffLine{Kind: "-", Text: line})
		}
		for _, line := range b {
			out = append(out, DiffLine{Kind: "+", Text: line})
		}
		return out
	}
	width := len(b) + 1
	table := make([]int32, (len(a)+1)*width)
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				table[i*width+j] = table[(i+1)*width+j+1] + 1
			} else if down, right := table[(i+1)*width+j], table[i*width+j+1]; down >= right {
				table[i*width+j] = down
			} else {
				table[i*width+j] = right
			}
		}
	}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			out = append(out, DiffLine{Kind: " ", Text: a[i]})
			i++
			j++
		case table[(i+1)*width+j] >= table[i*width+j+1]:
			out = append(out, DiffLine{Kind: "-", Text: a[i]})
			i++
		default:
			out = append(out, DiffLine{Kind: "+", Text: b[j]})
			j++
		}
	}
	for ; i < len(a); i++ {
		out = append(out, DiffLine{Kind: "-", Text: a[i]})
	}
	for ; j < len(b); j++ {
		out = append(out, DiffLine{Kind: "+", Text: b[j]})
	}
	return out
}

func splitDiffLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}
