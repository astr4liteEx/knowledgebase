package cli

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func pickerInput(te *testEnv, text string) {
	te.env.StdinTTY, te.env.StderrTTY = true, true
	te.stdin = strings.NewReader(text)
}

func TestEntryPickOnlineOfflineAndEmit(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)

	pickerInput(te, "/TLS web\n1\n")
	online := mustRun(t, te, ExitOK, "entry", "pick", "--type", "report-finding")
	recs := records(t, online.stdout)
	if len(recs) != 1 || recs[0]["slug"] != "tls-weak-protocols" || strings.Contains(online.stdout, "Entries ") {
		t.Fatalf("online selection = %+v", online)
	}
	if !strings.Contains(online.stderr, "Entries 1–3 of 3") || !strings.Contains(online.stderr, "Entries 1–1 of 1") {
		t.Fatalf("menu/filter = %q", online.stderr)
	}

	pickerInput(te, "/CVE-2024-0001\n1\n")
	emitted := mustRun(t, te, ExitOK, "entry", "pick", "--type", "report-finding", "--emit", "finding")
	recs = records(t, emitted.stdout)
	if len(recs) != 1 || recs[0]["kind"] != "finding" || recs[0]["title"] != "Reflected cross-site scripting" {
		t.Fatalf("finding emit = %+v", emitted)
	}
	doc := recs[0]
	if err := recordSchemas(t)["finding"].Validate(doc); err != nil {
		t.Fatalf("emitted finding does not validate: %v", err)
	}
}

func TestEntryPickPublished(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Published."))
	te := k.clientEnv(t)
	te.env.Width = 18
	pickerInput(te, "1\n")
	published := mustRun(t, te, ExitOK, "entry", "pick", "--type", "note")
	rec := records(t, published.stdout)[0]
	if rec["status"] != "published" || rec["content"].(map[string]any)["body"] != "Published." {
		t.Fatalf("published choice = %+v", published)
	}
}

func TestEntryPickCancellationAndUsage(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	for _, args := range [][]string{
		{"entry", "pick"},
		{"entry", "pick", "--json"},
	} {
		got := mustRun(t, te, ExitUsage, args...)
		if got.stdout != "" || !strings.Contains(got.stderr, "terminal stdin and stderr") {
			t.Fatalf("without terminal = %+v", got)
		}
	}
	te.env.StdinTTY = true
	if got := mustRun(t, te, ExitUsage, "entry", "pick"); got.stdout != "" || !strings.Contains(got.stderr, "terminal stdin and stderr") {
		t.Fatalf("without terminal stderr = %+v", got)
	}
	te.env.StdinTTY, te.env.StderrTTY = false, true
	if got := mustRun(t, te, ExitUsage, "entry", "pick"); got.stdout != "" || !strings.Contains(got.stderr, "terminal stdin and stderr") {
		t.Fatalf("without terminal stdin = %+v", got)
	}
	pickerInput(te, "q\n")
	if r := mustRun(t, te, ExitProblems, "entry", "pick"); r.stdout != "" || !strings.Contains(r.stderr, "selection cancelled") {
		t.Fatalf("cancel = %+v", r)
	}
	pickerInput(te, "")
	if r := mustRun(t, te, ExitProblems, "entry", "pick"); r.stdout != "" || !strings.Contains(r.stderr, "selection cancelled") {
		t.Fatalf("EOF = %+v", r)
	}
	pickerInput(te, "")
	if r := mustRun(t, te, ExitProblems, "entry", "pick", "--tag", "no-such-tag"); r.stdout != "" || !strings.Contains(r.stderr, "no entries to choose") {
		t.Fatalf("empty = %+v", r)
	}
	for _, args := range [][]string{
		{"entry", "pick", "reflected-xss"},
		{"entry", "pick", "--all-tags"},
		{"entry", "pick", "--limit", "0"},
		{"entry", "pick", "--status", "published"},
		{"entry", "pick", "--type"},
		{"entry", "pick", "--sort", "rank"},
	} {
		pickerInput(te, "")
		mustRun(t, te, ExitUsage, args...)
	}
}

func TestPickerPagesFilterAndTerminalSafety(t *testing.T) {
	var entries []*domain.Entry
	for i := 1; i <= 12; i++ {
		entries = append(entries, &domain.Entry{
			ID: entryID(i), Type: "note", Slug: fmt.Sprintf("note-%02d", i), Title: fmt.Sprintf("Note %d", i),
		})
	}
	entries[11].Title = "Final \x1b[2J\u202enote"
	var menu bytes.Buffer
	selected, err := pickEntry(strings.NewReader("11\nn\n12\n"), &menu, entries, 0)
	if err != nil || selected != entries[11] {
		t.Fatalf("paged choice = %v, %v", selected, err)
	}
	if text := menu.String(); strings.Contains(text, "\x1b") || strings.Contains(text, "\u202e") ||
		!strings.Contains(text, `\x1b`) || !strings.Contains(text, `\u202e`) ||
		!strings.Contains(text, "Choose a number on this page") {
		t.Fatalf("unsafe or incorrect menu = %q", text)
	}
	menu.Reset()
	selected, err = pickEntry(strings.NewReader("/not-here\n/\n1\n"), &menu, entries, 0)
	if err != nil || selected != entries[0] || !strings.Contains(menu.String(), "No entries match") {
		t.Fatalf("empty filter and clear = %v, %v, %q", selected, err, menu.String())
	}
	menu.Reset()
	_, err = pickEntry(strings.NewReader("1\n"), &menu, entries, 16)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(menu.String(), "\n") {
		if strings.HasPrefix(line, "1.") && displayWidth(line) > 16 {
			t.Fatalf("entry exceeds terminal width: %q", line)
		}
	}
}

// fakePicker is the seam test double: it records what the command asked for
// and returns fixed indexes without touching a terminal.
type fakePicker struct {
	choose  []int
	err     error
	called  bool
	multi   bool
	items   []pickItem
	opts    pickOptions
	preview string
}

func (f *fakePicker) Choose(_ context.Context, _ *Env, items []pickItem, opts pickOptions) ([]int, error) {
	f.called, f.multi, f.items, f.opts = true, opts.Multi, items, opts
	if len(items) > 0 && items[0].Preview != nil {
		f.preview = items[0].Preview(60, 8)
	}
	return f.choose, f.err
}

func TestEntryPickIDsIsNonInteractive(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	fake := &fakePicker{choose: []int{0}}
	te.env.Picker = fake
	r := mustRun(t, te, ExitOK, "entry", "pick", "--ids", "--type", "report-finding")
	ids := strings.Fields(r.stdout)
	if len(ids) != 3 || fake.called || strings.Contains(r.stdout, "{") {
		t.Fatalf("non-interactive --ids = %+v, picker called %v", r, fake.called)
	}
	if !strings.Contains(r.stderr, "") {
		t.Fatalf("stderr on a clean --ids run: %q", r.stderr)
	}
	if r := mustRun(t, te, ExitUsage, "entry", "pick", "--ids", "--emit", "finding"); r.stdout != "" {
		t.Fatalf("--ids with --emit = %+v", r)
	}
}

func TestEntryPickFakePickerMultiPreviewAndIDs(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	fake := &fakePicker{choose: []int{2, 0}}
	te.env.Picker = fake
	pickerInput(te, "")
	r := mustRun(t, te, ExitOK, "entry", "pick", "--type", "report-finding", "--multi", "--ids")
	if !fake.called || !fake.multi || len(fake.items) != 3 {
		t.Fatalf("picker seam = %+v", fake)
	}
	want := []string{entryID(3), entryID(1)}
	if got := strings.Fields(r.stdout); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("IDs = %v, want %v", got, want)
	}
	if strings.Contains(fake.preview, "\x1b") || !strings.Contains(fake.preview, "Reflected cross-site scripting") {
		t.Fatalf("preview = %q", fake.preview)
	}
}

func TestEntryPickLineFallbackMultiAndPreview(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	te.env.Picker = nil
	te.vars["KNOWLEDGEBASE_PICKER"] = "line"
	pickerInput(te, "v 1\n1\n3\n\n")
	r := mustRun(t, te, ExitOK, "entry", "pick", "--type", "report-finding", "--multi")
	recs := records(t, r.stdout)
	if len(recs) != 2 || recs[0]["slug"] != "reflected-xss" || recs[1]["slug"] != "tls-weak-protocols" {
		t.Fatalf("line multi = %+v", r)
	}
	for _, want := range []string{"Preview 1:", "Reflected cross-site scripting", "2 selected", "[x]"} {
		if !strings.Contains(r.stderr, want) {
			t.Fatalf("line menu lacks %q: %q", want, r.stderr)
		}
	}
}

func TestEntryPickEmitPreflightSkipsOtherTypes(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Published."))
	te := k.clientEnv(t)
	fake := &fakePicker{choose: []int{0}}
	te.env.Picker = fake
	pickerInput(te, "")
	r := mustRun(t, te, ExitOK, "entry", "pick", "--type", "note", "--type", "report-finding", "--multi", "--emit", "finding")
	if len(fake.items) != 3 {
		t.Fatalf("picker saw %d items, want the three finding-emittable entries", len(fake.items))
	}
	if !strings.Contains(r.stderr, "1 entry cannot be selected: no finding emit") {
		t.Fatalf("preflight note = %q", r.stderr)
	}
	recs := records(t, r.stdout)
	if len(recs) != 1 || recs[0]["kind"] != "finding" {
		t.Fatalf("preflighted emit = %+v", r)
	}
}
