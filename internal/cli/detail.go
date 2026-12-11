package cli

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Detail builds a detail view: what a terminal shows for one entry or one
// change instead of a table (.design/16-prototypes.md). Text from data is
// cleaned; prose wraps at 80 columns, or the terminal's width when it is
// narrower.
type Detail struct {
	st Style
	b  strings.Builder
}

// NewDetail starts a detail view drawn with st.
func NewDetail(st Style) *Detail { return &Detail{st: st} }

// Title is the view's first line, in bold.
func (d *Detail) Title(text string) { d.b.WriteString(d.st.Bold(Clean(text)) + "\n") }

// Meta is a line of facts joined by dim middle dots, as report draws one;
// empty parts are left out. Parts are already safe to print: data cleaned,
// state words styled (Style.Status cleans its word), so Meta changes
// neither.
func (d *Detail) Meta(parts ...string) {
	var kept []string
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			kept = append(kept, p)
		}
	}
	if len(kept) > 0 {
		d.b.WriteString(strings.Join(kept, d.st.Dim(" · ")) + "\n")
	}
}

// Field is a "label: value" line. An empty value is left out.
func (d *Detail) Field(label, value string) {
	if value = Clean(value); value == "" {
		return
	}
	d.b.WriteString(d.st.Dim(label+":") + " " + value + "\n")
}

// Line is one plain line, already styled by the caller.
func (d *Detail) Line(text string) { d.b.WriteString(text + "\n") }

// Blank is an empty line between parts.
func (d *Detail) Blank() { d.b.WriteString("\n") }

// Section is a heading for the part that follows.
func (d *Detail) Section(name string) { d.b.WriteString(d.st.Bold(Clean(name)) + "\n") }

// Text is prose: cleaned, wrapped, with its paragraphs kept.
func (d *Detail) Text(text string) {
	text = strings.TrimRight(cleanBlock(text), "\n")
	if text == "" {
		return
	}
	d.b.WriteString(wrap(text, d.st.wrapWidth()) + "\n")
}

// Document is a rendered document, such as an entry's Markdown, shown as it
// is apart from cleaning.
func (d *Detail) Document(text string) {
	text = strings.TrimRight(cleanBlock(text), "\n")
	if text != "" {
		d.b.WriteString(text + "\n")
	}
}

// Diff is one diff line: + green, - red, anything else plain. The marker
// stays, so the diff reads without colour.
func (d *Detail) Diff(sign byte, text string) {
	line := string(sign) + " " + Clean(text)
	switch sign {
	case '+':
		line = d.st.paint(sgrGreen, line)
	case '-':
		line = d.st.paint(sgrRed, line)
	}
	d.b.WriteString("  " + line + "\n")
}

// Check is one check run: its name, its status in colour and a note such
// as the duration. The status is coloured before it is padded, so the
// colour is found and never runs into the padding.
func (d *Detail) Check(name, status, note string) {
	gap := strings.Repeat(" ", max(9-displayWidth(Clean(status)), 0))
	d.b.WriteString("  " + pad(Clean(name), 12) + " " + d.st.Status(status) + gap + " " + d.st.Dim(Clean(note)) + "\n")
}

// String is the finished view.
func (d *Detail) String() string { return d.b.String() }

// EntryDetail is the terminal view of one kb-entry record: title, type,
// slug and status, tags, keys and links, then the rendered document (from
// the type's markdown renderer) or, without one, the summary.
func EntryDetail(st Style, rec map[string]any, rendered string) string {
	return EntryDetailLinked(st, rec, rendered, nil)
}

// EntryDetailLinked is EntryDetail with each link target shown by the slug
// slugs gives for its ID, where it gives one.
func EntryDetailLinked(st Style, rec map[string]any, rendered string, slugs map[string]string) string {
	d := NewDetail(st)
	d.Title(render(rec["title"]))
	status := render(rec["status"])
	if status == "" {
		status = "published"
	}
	d.Meta(Clean(render(rec["type"])), Clean(render(rec["slug"])), st.Status(status))
	d.Field("tags", render(rec["tags"]))
	if keys, ok := rec["keys"].(map[string]any); ok && len(keys) > 0 {
		var parts []string
		for _, name := range sortedKeys(keys) {
			parts = append(parts, name+" "+render(keys[name]))
		}
		d.Field("keys", strings.Join(parts, "; "))
	}
	if links, ok := rec["links"].([]any); ok && len(links) > 0 {
		var parts []string
		for _, l := range links {
			if obj, ok := l.(map[string]any); ok {
				target := render(obj["target"])
				if slug := slugs[target]; slug != "" {
					target = slug
				}
				parts = append(parts, render(obj["relation"])+" → "+target)
			}
		}
		d.Field("links", strings.Join(parts, ", "))
	}
	if change := render(rec["pending_change"]); change != "" {
		d.Field("pending change", change)
	}
	d.Blank()
	if rendered != "" {
		d.Document(rendered)
	} else {
		d.Text(render(rec["summary"]))
	}
	return d.String()
}

// ChangeDetail is the terminal view of one kb-change record: its ID,
// status, author and time, message, a field diff per op and its checks.
func ChangeDetail(st Style, rec map[string]any) string {
	return changeDetail(st, rec, true, true, "")
}

// ChangeDiffDetail is ChangeDetail with the diff only.
func ChangeDiffDetail(st Style, rec map[string]any) string {
	return changeDetail(st, rec, true, false, "")
}

// ChangeChecksDetail is ChangeDetail with the checks only.
func ChangeChecksDetail(st Style, rec map[string]any) string {
	return changeDetail(st, rec, false, true, "")
}

// ChangeDetailWithText is ChangeDetail with the server's unified diff in
// place of the field-by-field one.
func ChangeDetailWithText(st Style, rec map[string]any, text string) string {
	return changeDetail(st, rec, true, true, text)
}

func changeDetail(st Style, rec map[string]any, diff, checks bool, textDiff string) string {
	d := NewDetail(st)
	d.Title("Change " + render(rec["id"]))
	forced := ""
	if f, _ := rec["forced"].(bool); f {
		forced = st.Status("forced")
	}
	d.Meta(st.Status(render(rec["status"])), forced, Clean(render(lookup(rec, "author.name"))), Clean(render(rec["updated_at"])))
	if msg := render(rec["message"]); msg != "" {
		d.Line(`"` + Clean(msg) + `"`)
	}
	if reason := render(rec["force_reason"]); reason != "" {
		d.Field("force reason", reason)
	}
	if note := render(rec["review_note"]); note != "" {
		d.Field("review note", note)
	}
	if diff {
		if textDiff != "" {
			d.Blank()
			d.Section("diff")
			for _, line := range strings.Split(textDiff, "\n") {
				if line == "" {
					continue
				}
				switch line[0] {
				case '+':
					d.Line("  " + st.paint(sgrGreen, Clean(line)))
				case '-':
					d.Line("  " + st.paint(sgrRed, Clean(line)))
				default:
					d.Line("  " + Clean(line))
				}
			}
		} else {
			changeOps(d, st, rec)
		}
	}
	if checks {
		changeChecks(d, rec)
	}
	return d.String()
}

// changeOps is the field-by-field diff of each op.
func changeOps(d *Detail, st Style, rec map[string]any) {
	ops, _ := rec["ops"].([]any)
	for _, raw := range ops {
		op, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		before, _ := op["before"].(map[string]any)
		after, _ := op["after"].(map[string]any)
		subject := after
		if subject == nil {
			subject = before
		}
		d.Blank()
		d.Line(Clean(render(op["op"])) + " " + Clean(render(subject["type"])) + " " + st.Bold(Clean(render(subject["slug"]))))
		for _, line := range opDiff(before, after) {
			d.Line("  " + Clean(line.path))
			if line.before != "" {
				d.Diff('-', line.before)
			}
			if line.after != "" {
				d.Diff('+', line.after)
			}
		}
	}
}

// changeChecks lists each check run.
func changeChecks(d *Detail, rec map[string]any) {
	checks, ok := rec["checks"].([]any)
	if !ok || len(checks) == 0 {
		return
	}
	d.Blank()
	d.Section("checks")
	for _, raw := range checks {
		run, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		note := ""
		var messages []string
		if problems, ok := run["problems"].([]any); ok && len(problems) > 0 {
			note = fmt.Sprintf("%d %s", len(problems), plural(len(problems), "problem"))
			for _, raw := range problems {
				if problem, ok := raw.(map[string]any); ok {
					if message := render(problem["message"]); message != "" {
						messages = append(messages, message)
					}
				}
			}
		}
		if errText := render(run["error"]); errText != "" {
			note = errText
		}
		d.Check(render(run["name"]), render(run["status"]), note)
		for _, message := range messages {
			d.Line("    " + d.st.Dim(Clean(message)))
		}
	}
}

// age is a duration as a person reads it: less than a minute, 5m, 2h, 3d.
func age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// StatusDetail is the terminal view of a kb-status record, as the prototype
// draws it: one line each for the server, the cache and the pending
// changes. Paths under the home directory show as ~/...
func StatusDetail(st Style, rec map[string]any, now time.Time, getenv func(string) string) string {
	d := NewDetail(st)
	dot := st.Dim(" · ")
	line := func(label string, parts ...string) {
		var kept []string
		for _, p := range parts {
			if p != "" {
				kept = append(kept, p)
			}
		}
		d.Line(st.Bold(pad(label, 8)) + " " + strings.Join(kept, dot))
	}
	server := Clean(render(rec["server_url"]))
	if server == "" {
		server = st.Dim("none configured")
	}
	switch reachable, _ := rec["reachable"].(bool); {
	case reachable:
		line("server", server, st.Status("ok"), Clean(render(rec["server_version"])),
			"api "+Clean(render(rec["api"])), "schema "+Clean(render(rec["server_schema_version"])))
	case strings.HasPrefix(render(rec["error"]), "not asked"):
		line("server", server, st.Dim("not asked (--offline)"))
	default:
		line("server", server, st.Status("unreachable"))
	}
	synced := st.Dim("never synced")
	if last, err := time.Parse(time.RFC3339, render(rec["last_sync"])); err == nil {
		synced = "synced " + age(now.Sub(last)) + " ago"
	}
	line("cache", Clean(displayPath(render(rec["cache_path"]), getenv)), "cursor "+Clean(render(rec["cursor"])), synced)
	n, _ := strconv.Atoi(render(rec["pending_changes"]))
	line("pending", fmt.Sprintf("%d %s", n, plural(n, "change")))
	return d.String()
}

// ServerInfoDetail is the terminal view of a kb-server-info record from knowledgebase
// server info or knowledgebase server login: the server, its versions, who knowledgebase is
// logged in as and what that token can read.
func ServerInfoDetail(st Style, rec map[string]any) string {
	d := NewDetail(st)
	title := Clean(render(rec["name"])) + " " + Clean(render(rec["version"]))
	if u := render(rec["server_url"]); u != "" {
		title += " at " + Clean(u)
	}
	d.Title(title)
	d.Meta("api "+Clean(render(rec["api"])), "schema "+Clean(render(rec["schema_version"])), "cursor "+Clean(render(rec["cursor"])))
	d.Field("capabilities", render(rec["capabilities"]))
	if auth, ok := rec["auth"].(map[string]any); ok {
		d.Field("logged in as", fmt.Sprintf("%s (%s: %s)", render(auth["name"]), render(auth["role"]), render(auth["scopes"])))
	} else {
		d.Field("logged in as", "nobody")
	}
	if counts, ok := rec["counts"].(map[string]any); ok {
		d.Meta(Clean(render(counts["entries"]))+" entries", Clean(render(counts["types"]))+" types", Clean(render(counts["keys"]))+" keys")
	}
	return d.String()
}

type diffLine struct{ path, before, after string }

// opDiff lists the members that differ between two entry snapshots, as
// dotted paths with one-line before and after values.
func opDiff(before, after map[string]any) []diffLine {
	paths := map[string]bool{}
	collect := func(m map[string]any) {
		for key, v := range m {
			switch key {
			case "kind", "schema_version", "rev", "created_at", "updated_at", "status":
				continue
			}
			if obj, ok := v.(map[string]any); ok && (key == "content" || key == "keys") {
				for sub := range obj {
					paths[key+"."+sub] = true
				}
				continue
			}
			paths[key] = true
		}
	}
	collect(before)
	collect(after)
	keys := make([]string, 0, len(paths))
	for p := range paths {
		keys = append(keys, p)
	}
	sort.Strings(keys)
	var out []diffLine
	for _, p := range keys {
		b, a := render(lookup(before, p)), render(lookup(after, p))
		if before == nil {
			b = ""
		}
		if after == nil {
			a = ""
		}
		if a == b {
			continue
		}
		out = append(out, diffLine{path: p, before: oneLine(b), after: oneLine(a)})
	}
	return out
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return cut(s, 120)
}
