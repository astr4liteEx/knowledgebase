package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderDocuments(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	mustRun(t, te, ExitOK, "sync")

	r := mustRun(t, te, ExitOK, "render", "--type", "command", "--format", "navi")
	want := "% git\n# Show the current branch\ngit branch --show-current\n\n% git, web\n# show the log as a graph\ngit log --graph --oneline\n"
	if r.stdout != want {
		t.Fatalf("navi = %q, want %q", r.stdout, want)
	}
	if r.stderr != "" {
		t.Fatalf("navi stderr = %q", r.stderr)
	}

	r = mustRun(t, te, ExitOK, "render", "--type", "command", "--format", "arsenal")
	for _, want := range []string{
		"- name: \"Show the current branch\"",
		"  description: \"Show the current branch.\"",
		"  command: \"git branch --show-current\"",
		"  tags: [git]",
		"- name: \"show the log as a graph\"",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("arsenal lacks %q:\n%s", want, r.stdout)
		}
	}

	// The default is the type's default, markdown.
	r = mustRun(t, te, ExitOK, "render", "reflected-xss")
	for _, want := range []string{
		"# Reflected cross-site scripting",
		"## Severity",
		"high",
		"## Remediation",
		"How to remediate reflected cross-site scripting.",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("markdown lacks %q:\n%s", want, r.stdout)
		}
	}

	// json is the record view.
	r = mustRun(t, te, ExitOK, "render", "--type", "command", "--format", "json")
	recs := records(t, r.stdout)
	if len(recs) != 2 || recs[0]["kind"] != "kb-entry" || recs[0]["slug"] != "git-branch-show" {
		t.Fatalf("json = %v", recs)
	}
}

func TestRenderJSONRecords(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	mustRun(t, te, ExitOK, "sync")

	r := mustRun(t, te, ExitOK, "--json", "render", "--type", "command", "--format", "navi")
	recs := records(t, r.stdout)
	if len(recs) != 2 || recs[0]["kind"] != "kb-render" || recs[0]["format"] != "navi" {
		t.Fatalf("kb-render records = %v", recs)
	}
	if recs[0]["entry_id"] != entryID(4) || !strings.Contains(recs[0]["content"].(string), "# Show the current branch") {
		t.Fatalf("first record = %v", recs[0])
	}

	// A selection-scope document is one record, named by the first entry.
	r = mustRun(t, te, ExitOK, "--json", "render", "--type", "command", "--format", "arsenal")
	recs = records(t, r.stdout)
	if len(recs) != 1 || recs[0]["entry_id"] != entryID(4) {
		t.Fatalf("arsenal record = %v", recs)
	}

	// --json on json is still the entry records.
	r = mustRun(t, te, ExitOK, "--json", "render", "--type", "command", "--format", "json")
	if recs := records(t, r.stdout); len(recs) != 2 || recs[0]["kind"] != "kb-entry" {
		t.Fatalf("json --json = %v", recs)
	}
}

func TestRenderMixedTypes(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	mustRun(t, te, ExitOK, "sync")

	// Both defaults are markdown, so a mixed selection renders per entry.
	r := mustRun(t, te, ExitOK, "render", "--type", "command", "--type", "report-finding")
	if !strings.Contains(r.stdout, "# Show the current branch") || !strings.Contains(r.stdout, "# Reflected cross-site scripting") {
		t.Fatalf("mixed markdown:\n%s", r.stdout)
	}
	// --format json works across types.
	r = mustRun(t, te, ExitOK, "render", "--type", "command", "--type", "report-finding", "--format", "json")
	if recs := records(t, r.stdout); len(recs) != 5 {
		t.Fatalf("mixed json = %d records\n%s", len(recs), r.stdout)
	}
	// A selection-scope format across types is a usage error.
	if r := te.run("render", "--type", "command", "--type", "report-finding", "--format", "arsenal"); r.code != ExitUsage {
		t.Fatalf("mixed arsenal = %+v", r)
	}
	// A format only one type has is a render problem, and no document is
	// written; the problem records are the only output.
	r = te.run("render", "--type", "command", "--type", "report-finding", "--format", "navi")
	if r.code != ExitProblems || !hasProblem(records(t, r.stdout), "render", "no renderer") {
		t.Fatalf("mixed navi = %+v", r)
	}
}

func TestRenderOutAndErrors(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	mustRun(t, te, ExitOK, "sync")

	path := filepath.Join(te.vars["HOME"], "navi.txt")
	te.writeFile(path, "old\n", 0o600)
	r := mustRun(t, te, ExitOK, "render", "--type", "command", "--format", "navi", "--out", path)
	if r.stdout != "" || r.stderr != "" {
		t.Fatalf("--out = %+v", r)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "# Show the current branch") {
		t.Fatalf("--out content = %q", data)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("--out mode = %v, %v", info, err)
	}
	if temps, _ := filepath.Glob(filepath.Join(te.vars["HOME"], ".navi.txt.tmp-*")); len(temps) != 0 {
		t.Fatalf("temporary files left: %v", temps)
	}
	// --json writes records to the file atomically.
	recordsPath := filepath.Join(te.vars["HOME"], "navi.jsonl")
	r = mustRun(t, te, ExitOK, "--json", "render", "--type", "command", "--format", "navi", "--out", recordsPath)
	if r.stdout != "" {
		t.Fatalf("--json --out stdout = %q", r.stdout)
	}
	data, err = os.ReadFile(recordsPath)
	if err != nil {
		t.Fatal(err)
	}
	if recs := records(t, string(data)); len(recs) != 2 || recs[0]["kind"] != "kb-render" {
		t.Fatalf("--json --out = %v", recs)
	}

	// A failed render leaves the old file as it was.
	te.writeFile(path, "keep\n", 0o600)
	r = te.run("render", "--type", "command", "--format", "nope", "--out", path)
	if r.code != ExitProblems || !strings.Contains(r.stderr, "no renderer") {
		t.Fatalf("bad format = %+v", r)
	}
	if data, _ := os.ReadFile(path); string(data) != "keep\n" {
		t.Fatalf("failed render replaced the file: %q", data)
	}
	// A missing named entry is all-or-nothing too.
	r = te.run("render", "no-such-entry", "--format", "markdown")
	if r.code != ExitProblems || !hasProblem(records(t, r.stdout), "exists", "no entry") {
		t.Fatalf("missing entry = %+v", r)
	}
	// An unwritable destination is exit 3.
	r = te.run("render", "--type", "command", "--format", "navi", "--out", filepath.Join(te.vars["HOME"], "no-dir", "x"))
	if r.code != ExitFailed {
		t.Fatalf("unwritable out = %+v", r)
	}
}

func TestRenderPendingAndOffline(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	mustRun(t, te, ExitOK, "sync")

	// A pending set changes the command rendered, with one warning.
	mustRun(t, te, ExitOK, "entry", "set", "git-branch-show", "content.command", "git branch --show-current --short")
	pending := mustRun(t, te, ExitOK, "render", "git-branch-show", "--format", "navi")
	if !strings.Contains(pending.stdout, "--short") {
		t.Fatalf("pending render = %q", pending.stdout)
	}
	if !strings.Contains(pending.stderr, "has a pending change: git-branch-show") {
		t.Fatalf("pending warning = %q", pending.stderr)
	}
	published := mustRun(t, te, ExitOK, "render", "--published-only", "git-branch-show", "--format", "navi")
	if strings.Contains(published.stdout, "--short") {
		t.Fatalf("published-only render = %q", published.stdout)
	}

	// Offline equals online for the same synced state (no pending).
	te2 := k.clientEnv(t)
	mustRun(t, te2, ExitOK, "sync")
	online := mustRun(t, te2, ExitOK, "render", "--type", "command", "--format", "navi")
	offline := mustRun(t, te2, ExitOK, "--offline", "render", "--type", "command", "--format", "navi")
	if online.stdout != offline.stdout {
		t.Fatalf("offline render differs\nonline:\n%s\noffline:\n%s", online.stdout, offline.stdout)
	}
}
