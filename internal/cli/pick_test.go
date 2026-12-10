package cli

import (
	"bytes"
	"fmt"
	"net/http"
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
	mustRun(t, te, ExitOK, "sync")

	pickerInput(te, "/TLS web\n1\n")
	online := mustRun(t, te, ExitOK, "entry", "pick", "--type", "report-finding")
	recs := records(t, online.stdout)
	if len(recs) != 1 || recs[0]["slug"] != "tls-weak-protocols" || strings.Contains(online.stdout, "Entries ") {
		t.Fatalf("online selection = %+v", online)
	}
	if !strings.Contains(online.stderr, "Entries 1–3 of 3") || !strings.Contains(online.stderr, "Entries 1–1 of 1") {
		t.Fatalf("menu/filter = %q", online.stderr)
	}
	pickerInput(te, "/TLS web\n1\n")
	offline := mustRun(t, te, ExitOK, "--offline", "entry", "pick", "--type", "report-finding")
	if online.stdout != offline.stdout || !strings.Contains(offline.stderr, "cache is") {
		t.Fatalf("offline selection = %+v; online = %+v", offline, online)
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

	// Online does not silently fall back when the server is unavailable.
	k.failWith(func(*http.Request) bool { return true })
	pickerInput(te, "1\n")
	down := mustRun(t, te, ExitFailed, "entry", "pick")
	if down.stdout != "" || !strings.Contains(down.stderr, "injected failure") {
		t.Fatalf("server failure = %+v", down)
	}
	pickerInput(te, "/TLS web\n1\n")
	offline = mustRun(t, te, ExitOK, "--offline", "entry", "pick", "--type", "report-finding")
	if offline.stdout != online.stdout {
		t.Fatalf("offline with server unavailable = %+v", offline)
	}
}

func TestEntryPickPendingAndPublished(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Published."))
	te := k.clientEnv(t)
	mustRun(t, te, ExitOK, "sync")
	mustRun(t, te, ExitOK, "entry", "set", "deploy-notes", "content.body", "Pending.")
	te.env.Width = 18

	pickerInput(te, "1\n")
	pending := mustRun(t, te, ExitOK, "entry", "pick", "--type", "note")
	rec := records(t, pending.stdout)[0]
	if rec["status"] != "pending" || rec["content"].(map[string]any)["body"] != "Pending." ||
		!strings.Contains(pending.stderr, "[pending]") || !strings.Contains(pending.stderr, "warning: 1 entry has a pending change") {
		t.Fatalf("pending choice = %+v", pending)
	}
	pickerInput(te, "1\n")
	published := mustRun(t, te, ExitOK, "entry", "pick", "--type", "note", "--published-only")
	rec = records(t, published.stdout)[0]
	if rec["status"] != "published" || rec["content"].(map[string]any)["body"] != "Published." || strings.Contains(published.stderr, "[pending]") {
		t.Fatalf("published choice = %+v", published)
	}
	pickerInput(te, "1\n")
	only := mustRun(t, te, ExitOK, "--offline", "entry", "pick", "--status", "pending")
	if records(t, only.stdout)[0]["status"] != "pending" || strings.Contains(only.stderr, "pending change:") {
		t.Fatalf("pending-only choice = %+v", only)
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
		{"entry", "pick", "--include-pending", "--published-only"},
		{"entry", "pick", "--status", "pending", "--published-only"},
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
