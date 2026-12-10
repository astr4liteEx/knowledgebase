package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Tables draws records for a person at a terminal, in report's and scanparse's
// style: rounded grey borders, bold headers, the terminal's own colours, and
// one column per table cut with … to fit the width. Tables are only ever
// drawn from records already encoded as JSON Lines, so what a pipe gets and
// what a terminal shows cannot drift apart. A kind with no table is shown as
// its record line after the tables, so nothing piped in is lost.
type Tables struct {
	rows map[string][][]cell
	// vertical holds one field and value table per record of a vertical
	// kind, so two version records never merge into one table.
	vertical map[string][][][]cell
	counts   map[string]int
	others   []string
	total    int
	single   map[string]any
}

// NewTables starts an empty set of tables.
func NewTables() *Tables {
	return &Tables{rows: map[string][][]cell{}, vertical: map[string][][][]cell{}, counts: map[string]int{}}
}

type paint int

const (
	paintPlain paint = iota
	paintSeverity
	paintStatus
)

type cell struct {
	text  string
	paint paint
}

type column struct {
	header string
	value  func(map[string]any) string
	paint  paint
	// cut marks prose that is shortened first when the table is wider than
	// the terminal: 1 first, then 2. Identifiers such as slugs are cut only
	// when that is not enough.
	cut   int
	right bool
}

type kindTable struct {
	kind string
	cols []column
	// vertical draws each record as a two-column field and value table,
	// for one-record kinds with many members.
	vertical bool
}

func col(header, path string) column { return column{header: header, value: field(path)} }

// cutCol is a column cut first, cutCol2 one cut second.
func cutCol(header, path string) column {
	return column{header: header, value: field(path), cut: 1}
}

func cutCol2(header, path string) column {
	return column{header: header, value: field(path), cut: 2}
}

func numCol(header, path string) column {
	return column{header: header, value: field(path), right: true}
}

// kindTables are the kinds knowledgebase draws, in the order their tables appear.
var kindTables = []kindTable{
	{kind: "kb-entry", cols: []column{
		col("TYPE", "type"), col("SLUG", "slug"), cutCol("TITLE", "title"),
		{header: "TAGS", value: joined("tags"), cut: 2},
		{header: "STATUS", value: entryStatus, paint: paintStatus},
		{header: "UPDATED", value: date("updated_at")},
	}},
	{kind: "kb-change", cols: []column{
		col("ID", "id"), {header: "STATUS", value: field("status"), paint: paintStatus},
		cutCol2("AUTHOR", "author.name"), {header: "OPS", value: count("ops"), right: true},
		cutCol("MESSAGE", "message"), {header: "UPDATED", value: date("updated_at")},
	}},
	{kind: "kb-revision", cols: []column{
		{header: "SEQ", value: field("sequence"), right: true}, {header: "REV", value: shortRev("rev")},
		col("CHANGE", "change_id"), cutCol2("AUTHOR", "author.name"),
		{header: "WHEN", value: field("created_at")}, cutCol("MESSAGE", "message"),
	}},
	{kind: "kb-log", cols: []column{
		numCol("SEQ", "sequence"), col("WHEN", "time"), cutCol2("AUTHOR", "author.name"),
		col("ACTION", "action"), col("ENTRY", "slug"), cutCol("MESSAGE", "message"),
	}},
	{kind: "kb-type", cols: []column{
		col("NAME", "name"), cutCol("TITLE", "title"), cutCol2("GROUP", "group"),
		{header: "FIELDS", value: count("fields"), right: true},
		{header: "KEYS", value: names("keys"), cut: 2}, col("CHECKS", "checks.set"),
	}},
	{kind: "kb-key", cols: []column{
		col("NAME", "name"), cutCol("TITLE", "title"), cutCol2("INPUT", "input"),
		col("NORMALIZE", "normalize"), cutCol2("PATTERN", "pattern"),
	}},
	{kind: "kb-lifecycle", cols: []column{
		col("VENDOR", "vendor"), col("PRODUCT", "product_id"),
		{header: "STATUS", value: field("status"), paint: paintStatus},
		col("END OF SALE", "end_of_sale"), col("END OF SUPPORT", "end_of_support"),
	}},
	{kind: "kb-sync", cols: []column{
		numCol("CURSOR", "cursor"), numCol("TYPES", "types"), numCol("KEYS", "keys"),
		numCol("ENTRIES", "entries"), numCol("DELETED", "deleted"), col("FULL", "full"),
	}},
	{kind: "kb-server-info", cols: []column{
		col("NAME", "name"), col("VERSION", "version"), numCol("API", "api"),
		numCol("SCHEMA", "schema_version"), numCol("CURSOR", "cursor"), {header: "CAPABILITIES", value: joined("capabilities"), cut: 1},
	}},
	{kind: "kb-status", vertical: true},
	{kind: "kb-cache", vertical: true},
	{kind: "kb-config", cols: []column{
		col("KEY", "key"), cutCol("VALUE", "value"), col("SOURCE", "source"),
	}},
	{kind: "kb-render", cols: []column{
		col("ENTRY", "entry_id"), col("FORMAT", "format"), {header: "CONTENT", value: firstLine("content"), cut: 1},
	}},
	{kind: "kb-export", cols: []column{
		col("EXPORTED", "exported_at"), col("SERVER", "server.version"), numCol("CURSOR", "cursor"),
		numCol("TYPES", "counts.types"), numCol("KEYS", "counts.keys"), numCol("ENTRIES", "counts.entries"),
	}},
	{kind: "finding", cols: []column{
		cutCol("TITLE", "title"), {header: "SEVERITY", value: field("severity"), paint: paintSeverity},
		{header: "TARGETS", value: targets, cut: 2}, col("SLUG", "x-kb.slug"),
	}},
	{kind: "command", cols: []column{
		col("NAME", "name"), {header: "SOURCE", value: commandSource}, cutCol("SUMMARY", "summary"),
	}},
	{kind: "version", vertical: true},
}

func tableFor(kind string) (kindTable, bool) {
	for _, t := range kindTables {
		if t.kind == kind {
			return t, true
		}
	}
	return kindTable{}, false
}

// Add puts one record line in its kind's table. A line that is not a JSON
// object, or a kind with no table, is kept to show after the tables.
func (t *Tables) Add(raw []byte) {
	t.total++
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil || m == nil {
		t.others = append(t.others, Clean(string(raw)))
		return
	}
	kind, _ := m["kind"].(string)
	kt, ok := tableFor(kind)
	if !ok {
		t.others = append(t.others, Clean(string(raw)))
		return
	}
	t.counts[kind]++
	if t.total == 1 {
		t.single = m
	} else {
		t.single = nil
	}
	if kt.vertical {
		var rows [][]cell
		for _, key := range memberOrder(raw, m) {
			if key == "kind" || key == "schema_version" {
				continue
			}
			rows = append(rows, []cell{{text: Clean(key)}, {text: Clean(render(m[key])), paint: verticalPaint(key)}})
		}
		t.vertical[kind] = append(t.vertical[kind], rows)
		return
	}
	row := make([]cell, len(kt.cols))
	for i, c := range kt.cols {
		row[i] = cell{text: Clean(c.value(m)), paint: c.paint}
	}
	t.rows[kind] = append(t.rows[kind], row)
}

// Single returns the record when exactly one was added, for a detail view.
func (t *Tables) Single() map[string]any {
	if t.total != 1 || len(t.others) > 0 {
		return nil
	}
	return t.single
}

// Len is the number of records added.
func (t *Tables) Len() int { return t.total }

// Render draws every table, then the other lines.
func (t *Tables) Render(st Style) string {
	var out strings.Builder
	for _, kt := range kindTables {
		if kt.vertical {
			for _, rows := range t.vertical[kt.kind] {
				out.WriteString(drawTable(st, []string{"FIELD", "VALUE"}, rows, []int{1}, nil))
			}
			continue
		}
		rows := t.rows[kt.kind]
		if len(rows) == 0 {
			continue
		}
		headers := make([]string, len(kt.cols))
		right := make([]bool, len(kt.cols))
		var cuts []int
		for pass := 1; pass <= 2; pass++ {
			for i, c := range kt.cols {
				if c.cut == pass {
					cuts = append(cuts, i)
				}
			}
		}
		for i, c := range kt.cols {
			headers[i] = c.header
			right[i] = c.right
		}
		out.WriteString(drawTable(st, headers, rows, cuts, right))
		if n := t.counts[kt.kind]; n > 1 {
			out.WriteString(st.Dim(fmt.Sprintf("%d %s", n, plural(n, noun(kt.kind)))) + "\n")
		}
	}
	for _, line := range t.others {
		out.WriteString(line + "\n")
	}
	return out.String()
}

// minCut is the narrowest a column marked for cutting gets before other
// columns are cut; minCell is the narrowest any column gets.
const (
	minCut  = 12
	minCell = 4
)

// fitWidths narrows columns until the table fits limit columns: first the
// cut columns in order, each down to minCut, then the widest column, one
// column at a time, down to minCell. A table that cannot fit even then is
// drawn at its narrowest. limit 0 (not a terminal, or width unknown) cuts
// nothing.
func fitWidths(widths []int, cuts []int, limit int) {
	total := 1
	for _, w := range widths {
		total += w + 3
	}
	over := total - limit
	if limit <= 0 || over <= 0 {
		return
	}
	for _, i := range cuts {
		take := min(widths[i]-min(minCut, widths[i]), over)
		widths[i] -= take
		if over -= take; over == 0 {
			return
		}
	}
	for ; over > 0; over-- {
		widest := -1
		for i, w := range widths {
			if w > minCell && (widest < 0 || w > widths[widest]) {
				widest = i
			}
		}
		if widest < 0 {
			return
		}
		widths[widest]--
	}
}

// drawTable draws one table, cutting the columns in cuts first when it is
// wider than the terminal.
func drawTable(st Style, headers []string, rows [][]cell, cuts []int, right []bool) string {
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = displayWidth(h)
	}
	for _, row := range rows {
		for i, c := range row {
			if w := displayWidth(c.text); w > widths[i] {
				widths[i] = w
			}
		}
	}
	fitWidths(widths, cuts, st.Width)
	rule := func(l, m, r string) string {
		segs := make([]string, len(widths))
		for i, w := range widths {
			segs[i] = strings.Repeat("─", w+2)
		}
		return st.Grey(l+strings.Join(segs, m)+r) + "\n"
	}
	bar := st.Grey("│")
	var out strings.Builder
	out.WriteString(rule("╭", "┬", "╮"))
	out.WriteString(bar)
	for i, h := range headers {
		out.WriteString(" " + st.Bold(pad(cut(h, widths[i]), widths[i])) + " " + bar)
	}
	out.WriteString("\n" + rule("├", "┼", "┤"))
	for _, row := range rows {
		out.WriteString(bar)
		for i, c := range row {
			text := cut(c.text, widths[i])
			gap := strings.Repeat(" ", max(widths[i]-displayWidth(text), 0))
			painted := text
			switch c.paint {
			case paintSeverity:
				painted = st.Severity(text)
			case paintStatus:
				painted = st.Status(text)
			}
			// Colour the text only, never the padding.
			if right != nil && i < len(right) && right[i] {
				out.WriteString(" " + gap + painted + " " + bar)
			} else {
				out.WriteString(" " + painted + gap + " " + bar)
			}
		}
		out.WriteString("\n")
	}
	out.WriteString(rule("╰", "┴", "╯"))
	return out.String()
}

// lookup follows a dotted path through nested objects.
func lookup(m map[string]any, path string) any {
	var v any = m
	for _, part := range strings.Split(path, ".") {
		obj, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = obj[part]
	}
	return v
}

func field(path string) func(map[string]any) string {
	return func(m map[string]any) string { return render(lookup(m, path)) }
}

// render shows a JSON value in one cell.
func render(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		if v {
			return "yes"
		}
		return "no"
	case []any:
		parts := make([]string, len(v))
		for i, p := range v {
			parts[i] = render(p)
		}
		return strings.Join(parts, ", ")
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		return string(data)
	}
}

// verticalPaint colours a field and value table's state words.
func verticalPaint(key string) paint {
	if key == "status" || key == "state" {
		return paintStatus
	}
	return paintPlain
}

// memberOrder lists a record's top-level members in the order the record
// gives them, which its owner chose, falling back to name order.
func memberOrder(raw []byte, m map[string]any) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return sortedKeys(m)
	}
	seen := map[string]bool{}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return sortedKeys(m)
		}
		key, _ := tok.(string)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return sortedKeys(m)
		}
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	return keys
}

func joined(path string) func(map[string]any) string {
	return func(m map[string]any) string { return render(lookup(m, path)) }
}

func count(path string) func(map[string]any) string {
	return func(m map[string]any) string {
		if list, ok := lookup(m, path).([]any); ok {
			return fmt.Sprint(len(list))
		}
		return ""
	}
}

// names lists the name member of each object in a list.
func names(path string) func(map[string]any) string {
	return func(m map[string]any) string {
		list, _ := lookup(m, path).([]any)
		var out []string
		for _, item := range list {
			if obj, ok := item.(map[string]any); ok {
				if name, ok := obj["name"].(string); ok {
					out = append(out, name)
				}
			}
		}
		return strings.Join(out, ", ")
	}
}

func date(path string) func(map[string]any) string {
	return func(m map[string]any) string {
		s := render(lookup(m, path))
		if len(s) >= 10 {
			return s[:10]
		}
		return s
	}
}

func shortRev(path string) func(map[string]any) string {
	return func(m map[string]any) string {
		s := render(lookup(m, path))
		s = strings.TrimPrefix(s, "sha256:")
		if len(s) > 12 {
			return s[:12] + "…"
		}
		return s
	}
}

func firstLine(path string) func(map[string]any) string {
	return func(m map[string]any) string {
		s := render(lookup(m, path))
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			return s[:i] + " …"
		}
		return s
	}
}

// entryStatus is pending for an entry from the client's own open change,
// and published otherwise.
func entryStatus(m map[string]any) string {
	if s := render(m["status"]); s != "" {
		return s
	}
	return "published"
}

func targets(m map[string]any) string {
	list, _ := m["targets"].([]any)
	var out []string
	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		target := render(obj["host"])
		if port := render(obj["port"]); port != "" {
			target += ":" + port
		}
		out = append(out, target)
	}
	return strings.Join(out, ", ")
}

func commandSource(m map[string]any) string {
	source := render(m["source"])
	if shadowed, _ := m["shadowed"].(bool); shadowed {
		source += " (shadowed)"
	}
	return source
}

func noun(kind string) string {
	switch kind = strings.TrimPrefix(kind, "kb-"); kind {
	case "log":
		return "log entry"
	case "config":
		return "setting"
	case "lifecycle":
		return "product"
	}
	return kind
}

// verbFor picks the singular or plural form of a verb.
func verbFor(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	switch {
	case strings.HasSuffix(word, "y") && !strings.HasSuffix(word, "ey"):
		return word[:len(word)-1] + "ies"
	case strings.HasSuffix(word, "s"):
		return word + "es"
	}
	return word + "s"
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
