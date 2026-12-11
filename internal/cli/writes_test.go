package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// readyChange is the one kb-change record a write printed.
func readyChange(t *testing.T, out string) map[string]any {
	t.Helper()
	recs := records(t, out)
	if len(recs) != 1 || recs[0]["kind"] != "kb-change" {
		t.Fatalf("wanted one kb-change record, got %v", recs)
	}
	return recs[0]
}

// noteID is a fixture note's entry ID.
func noteID(n int) string { return entryID(n) }

// hasProblem reports whether a problem record has the rule and message.
func hasProblem(recs []map[string]any, rule, match string) bool {
	for _, rec := range recs {
		if rec["kind"] != "problem" || rec["rule"] != rule {
			continue
		}
		if message, _ := rec["message"].(string); strings.Contains(message, match) {
			return true
		}
	}
	return false
}

// changeCount is how many changes the fixture server holds.
func changeCount(t *testing.T, k *kbServer) int {
	t.Helper()
	changes, err := k.store.ListChanges(context.Background(), store.ChangeFilter{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	return len(changes)
}

func TestEntrySetProposalApprove(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Deploy on Fridays."))
	te := k.clientEnv(t)

	// A proposed edit is a change; --wait follows it to ready.
	r := mustRun(t, te, ExitOK, "entry", "set", "--wait", "--message", "Deploy on Mondays",
		"deploy-notes", "content.body", "Deploy on Mondays.")
	change := readyChange(t, r.stdout)
	if change["status"] != "staged" || change["message"] != "Deploy on Mondays" {
		t.Fatalf("change = %v", change)
	}
	id, _ := change["id"].(string)
	if !domain.IsChangeID(id) {
		t.Fatalf("change id = %q", id)
	}
	ops, _ := change["ops"].([]any)
	if len(ops) != 1 {
		t.Fatalf("ops = %v", ops)
	}
	op := ops[0].(map[string]any)
	if op["op"] != "set" || op["base_rev"] == "" {
		t.Fatalf("op = %v", op)
	}
	// Until it is applied, a read shows the published entry.
	before := records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]
	if body := before["content"].(map[string]any)["body"]; body != "Deploy on Fridays." {
		t.Fatalf("published body = %v", body)
	}
	// The local author approves; the entry is published.
	applied := mustRun(t, te, ExitOK, "change", "apply", id)
	appliedRecs := records(t, applied.stdout)
	if len(appliedRecs) != 1 || appliedRecs[0]["status"] != "applied" {
		t.Fatalf("approve = %v", appliedRecs)
	}
	after := records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]
	if after["status"] != "published" || after["content"].(map[string]any)["body"] != "Deploy on Mondays." {
		t.Fatalf("after approval = %v", after)
	}
	if r := mustRun(t, te, ExitOK, "status"); !strings.Contains(r.stdout, `"open_changes":0`) {
		t.Fatalf("status after approval = %s", r.stdout)
	}
	got := mustRun(t, te, ExitOK, "change", "get", id)
	if recs := records(t, got.stdout); len(recs) != 1 || recs[0]["status"] != "applied" {
		t.Fatalf("change get = %v", recs)
	}
}

func TestEntrySetDryRunSendsNothing(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Deploy on Fridays."))
	te := k.clientEnv(t)

	r := mustRun(t, te, ExitOK, "entry", "set", "--dry-run", "deploy-notes", "content.body", "A draft.")
	change := readyChange(t, r.stdout)
	if change["status"] != "staged" {
		t.Fatalf("dry run status = %v", change["status"])
	}
	op := change["ops"].([]any)[0].(map[string]any)
	if op["base_rev"] == "" || op["after"].(map[string]any)["content"].(map[string]any)["body"] != "A draft." {
		t.Fatalf("dry run op = %v", op)
	}
	if r.stderr != "" {
		t.Fatalf("dry run stderr = %q", r.stderr)
	}
	// Nothing reached the server: no new change, and the entry is as it was.
	beforeCount := changeCount(t, k)
	changes, err := k.store.ListChanges(context.Background(), store.ChangeFilter{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != beforeCount {
		t.Fatalf("dry run stored %d changes, had %d", len(changes), beforeCount)
	}
	entry, err := k.store.Entry(context.Background(), "deploy-notes")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Content["body"] != "Deploy on Fridays." {
		t.Fatalf("dry run changed the entry: %v", entry.Content)
	}
}

func TestEntryAddPipedRecordsOneChange(t *testing.T) {
	k := newKBServer(t)
	te := k.clientEnv(t)
	te.stdin = strings.NewReader(
		`{"kind":"kb-entry","schema_version":1,"type":"note","slug":"note-one","title":"Note one","content":{"body":"One."},"tags":[],"keys":{},"links":[]}` + "\n" +
			`{"kind":"kb-entry","schema_version":1,"type":"note","slug":"note-two","title":"Note two","content":{"body":"Two."},"tags":["two"],"keys":{},"links":[]}` + "\n" +
			`{"kind":"kb-entry","schema_version":1,"type":"note","slug":"note-three","title":"Note three","content":{"body":"Three."},"tags":[],"keys":{},"links":[]}` + "\n")
	r := mustRun(t, te, ExitOK, "entry", "add", "--wait")
	change := readyChange(t, r.stdout)
	ops, _ := change["ops"].([]any)
	if len(ops) != 3 || change["status"] != "staged" {
		t.Fatalf("add change = %v", change)
	}
	ids := map[string]bool{}
	for _, raw := range ops {
		op := raw.(map[string]any)
		if op["op"] != "add" {
			t.Fatalf("op = %v", op)
		}
		after := op["after"].(map[string]any)
		id, _ := after["id"].(string)
		if !domain.IsEntryID(id) {
			t.Fatalf("added entry id = %q", id)
		}
		ids[id] = true
	}
	if len(ids) != 3 {
		t.Fatalf("ids = %v", ids)
	}
	adm := k.adminEnv(t)
	mustRun(t, adm, ExitOK, "change", "apply", change["id"].(string))
	r = mustRun(t, te, ExitOK, "entry", "get", "--type", "note")
	if n := len(records(t, r.stdout)); n != 3 {
		t.Fatalf("after add: %d note entries\n%s", n, r.stdout)
	}

	// Flags build one entry.
	r = mustRun(t, te, ExitOK, "entry", "add", "--type", "note", "--title", "Flag note", "--tag", "flags",
		"--field", "body=From flags.", "--wait")
	change = readyChange(t, r.stdout)
	after := change["ops"].([]any)[0].(map[string]any)["after"].(map[string]any)
	if after["slug"] != "flag-note" || after["content"].(map[string]any)["body"] != "From flags." {
		t.Fatalf("flag entry = %v", after)
	}
}

func TestEntrySetStaleBaseAndTwoPendingEdits(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Deploy on Fridays."))
	te := k.clientEnv(t)

	// --if-rev refuses a moved entry before anything is sent.
	before := records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]
	rev := before["rev"].(string)
	k.update(noteID(10), func(e *domain.Entry) { e.Content["body"] = "Deploy on Saturdays." })
	r := te.run("entry", "set", "--if-rev", rev, "deploy-notes", "content.body", "Mine.")
	if r.code != ExitProblems || !strings.Contains(r.stderr, "run knowledgebase sync and make the change again") {
		t.Fatalf("stale --if-rev = %+v", r)
	}
	if recs := records(t, r.stdout); len(recs) != 1 || recs[0]["rule"] != "rev" {
		t.Fatalf("stale problem = %v", recs)
	}

	// Two pending edits base on the same published entry. The first to be
	// approved wins; the second is stale and writes nothing.
	one := readyChange(t, mustRun(t, te, ExitOK, "entry", "set", "--wait", "deploy-notes", "content.body", "First.").stdout)
	two := readyChange(t, mustRun(t, te, ExitOK, "entry", "set", "--wait", "deploy-notes", "content.body", "Second.").stdout)
	adm := k.adminEnv(t)
	mustRun(t, adm, ExitOK, "change", "apply", one["id"].(string))
	applied := adm.run("change", "apply", two["id"].(string))
	if applied.code != ExitProblems || !strings.Contains(applied.stderr, "is stale") {
		t.Fatalf("approving the stale change = %+v", applied)
	}
	if recs := records(t, applied.stdout); len(recs) != 1 || recs[0]["rule"] != "rev" {
		t.Fatalf("stale approval problem = %v", recs)
	}
	got := records(t, mustRun(t, adm, ExitOK, "change", "get", two["id"].(string)).stdout)[0]
	if got["status"] != "stale" {
		t.Fatalf("second change = %v", got)
	}
	entry := records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]
	if entry["content"].(map[string]any)["body"] != "First." {
		t.Fatalf("published body = %v", entry["content"])
	}
}

func TestEntryRemoveConfirmationAndCleanup(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "keep", "Keep", "Keep me."),
		noteEntry(11, "gone", "Gone", "Remove me.", domain.Link{Relation: "related", Target: noteID(10)}),
		noteEntry(12, "referrer", "Referrer", "I point at gone and keep.",
			domain.Link{Relation: "related", Target: noteID(10)}, domain.Link{Relation: "related", Target: noteID(11)}),
		noteEntry(14, "solo", "Solo", "Nobody points here."))
	te := k.clientEnv(t)

	// Off a terminal, --yes is required.
	if r := te.run("entry", "remove", "gone"); r.code != ExitUsage || !strings.Contains(r.stderr, "--yes") {
		t.Fatalf("remove without --yes = %+v", r)
	}
	// A referenced entry is refused, naming the referrer.
	r := te.run("entry", "remove", "--yes", "gone")
	if r.code != ExitProblems || !strings.Contains(r.stderr, "referrer/related") || !strings.Contains(r.stderr, "--cleanup") {
		t.Fatalf("referenced remove = %+v", r)
	}
	if recs := records(t, r.stdout); len(recs) != 1 || recs[0]["rule"] != "link" {
		t.Fatalf("referenced problem = %v", recs)
	}
	// --cleanup adds the referrer's link removal to the same change.
	change := readyChange(t, mustRun(t, te, ExitOK, "entry", "remove", "--yes", "--cleanup", "--wait", "gone").stdout)
	ops := change["ops"].([]any)
	if len(ops) != 2 {
		t.Fatalf("cleanup ops = %v", ops)
	}
	if ops[0].(map[string]any)["op"] != "set" || ops[1].(map[string]any)["op"] != "remove" {
		t.Fatalf("cleanup op order = %v", ops)
	}
	adm := k.adminEnv(t)
	mustRun(t, adm, ExitOK, "change", "apply", change["id"].(string))
	if r := te.run("entry", "get", "gone"); r.code != ExitProblems || !strings.Contains(r.stderr, "no entry gone") {
		t.Fatalf("removed entry = %+v", r)
	}
	referrer := records(t, mustRun(t, te, ExitOK, "entry", "get", "referrer").stdout)[0]
	links, _ := referrer["links"].([]any)
	if len(links) != 1 || links[0].(map[string]any)["target"] != noteID(10) {
		t.Fatalf("referrer links = %v", links)
	}

	// A terminal asks; a no changes nothing.
	te.env.StdinTTY, te.env.StderrTTY = true, true
	te.stdin = strings.NewReader("n\n")
	r = te.run("entry", "remove", "solo")
	if r.code != ExitProblems || !strings.Contains(r.stderr, "nothing removed") {
		t.Fatalf("declined remove = %+v", r)
	}
}

func TestForceAndReasonFlagsAreGone(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Deploy on Fridays."))
	te := k.clientEnv(t)

	before := changeCount(t, k)
	for _, args := range [][]string{
		{"entry", "set", "--force", "deploy-notes", "content.body", "X"},
		{"entry", "set", "--reason", "why", "deploy-notes", "content.body", "X"},
		{"entry", "set", "--force", "--reason", "why", "--dry-run", "deploy-notes", "content.body", "X"},
	} {
		if r := te.run(args...); r.code != ExitUsage {
			t.Fatalf("%v = %+v", args, r)
		}
	}
	if got := changeCount(t, k); got != before {
		t.Fatalf("removed force flags changed the count: %d, want %d", got, before)
	}
	if body := records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]["content"].(map[string]any)["body"]; body != "Deploy on Fridays." {
		t.Fatalf("removed force flags changed the body = %v", body)
	}
}

func TestEntryWriteProblems(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Deploy on Fridays."),
		noteEntry(11, "target", "Target", "A target."))
	te := k.clientEnv(t)

	cases := []struct {
		name  string
		args  []string
		code  int
		rule  string
		match string
	}{
		{"unknown path", []string{"entry", "set", "deploy-notes", "bogus", "x"}, ExitUsage, "", "not one entry set takes"},
		{"immutable path", []string{"entry", "set", "deploy-notes", "slug", "other"}, ExitUsage, "", "not one entry set takes"},
		{"unknown field", []string{"entry", "set", "deploy-notes", "content.nope", "x"}, ExitProblems, "schema", "unknown field"},
		{"unknown key", []string{"entry", "set", "deploy-notes", "keys.nope", "x"}, ExitProblems, "key", "not registered"},
		{"unknown relation", []string{"entry", "set", "deploy-notes", "links.nope", "target"}, ExitProblems, "link", "does not declare relation"},
		{"self link", []string{"entry", "set", "--link", "related=deploy-notes", "deploy-notes"}, ExitProblems, "link", "links to itself"},
		{"bad tag", []string{"entry", "set", "deploy-notes", "tags", "bad_tag"}, ExitProblems, "schema", "not a lower-case label"},
		{"required field", []string{"entry", "unset", "deploy-notes", "content.body"}, ExitProblems, "schema", "required field"},
		{"unset unknown field", []string{"entry", "unset", "deploy-notes", "content.nope"}, ExitProblems, "schema", "has no field"},
		{"unset unknown key", []string{"entry", "unset", "deploy-notes", "keys.nope"}, ExitProblems, "key", "does not allow key"},
		{"unset unknown relation", []string{"entry", "unset", "deploy-notes", "links.nope"}, ExitProblems, "link", "does not declare relation"},
		{"title unset", []string{"entry", "unset", "deploy-notes", "title"}, ExitUsage, "", "title cannot be unset"},
		{"unknown entry", []string{"entry", "set", "no-such-entry", "content.body", "x"}, ExitProblems, "exists", "no entry"},
		{"unknown link target", []string{"entry", "set", "deploy-notes", "links.related", "no-such-entry"}, ExitProblems, "link", "does not exist"},
		{"scalar with two values", []string{"entry", "set", "deploy-notes", "content.body", "one", "two"}, ExitUsage, "", "takes one value"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := te.run(tc.args...)
			if r.code != tc.code {
				t.Fatalf("%v = exit %d, want %d\nstdout:\n%s\nstderr:\n%s", tc.args, r.code, tc.code, r.stdout, r.stderr)
			}
			if tc.code != ExitProblems {
				if !strings.Contains(r.stderr, tc.match) {
					t.Fatalf("%v stderr = %q", tc.args, r.stderr)
				}
				return
			}
			recs := records(t, r.stdout)
			if !hasProblem(recs, tc.rule, tc.match) {
				t.Fatalf("%v problems = %v", tc.args, recs)
			}
		})
	}
	// The link target is resolved from a slug.
	change := readyChange(t, mustRun(t, te, ExitOK, "entry", "set", "deploy-notes", "links.related", "target").stdout)
	after := change["ops"].([]any)[0].(map[string]any)["after"].(map[string]any)
	links := after["links"].([]any)
	if len(links) != 1 || links[0].(map[string]any)["target"] != noteID(11) {
		t.Fatalf("resolved link = %v", links)
	}
}

func TestEntryRevert(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Version one."))
	te := k.clientEnv(t)
	adm := k.adminEnv(t)
	k.update(noteID(10), func(e *domain.Entry) { e.Content["body"] = "Version two." })

	history := records(t, mustRun(t, te, ExitOK, "entry", "history", "deploy-notes", "--limit", "10").stdout)
	if len(history) != 2 {
		t.Fatalf("history = %v", history)
	}
	first := history[len(history)-1]["rev"].(string)

	// The message is required.
	if r := adm.run("entry", "revert", "deploy-notes", first); r.code != ExitUsage || !strings.Contains(r.stderr, "--message") {
		t.Fatalf("revert without message = %+v", r)
	}
	change := readyChange(t, mustRun(t, adm, ExitOK, "entry", "revert", "--message", "Back to one", "--wait", "deploy-notes", first).stdout)
	op := change["ops"].([]any)[0].(map[string]any)
	if op["op"] != "set" || op["base_rev"] == first {
		t.Fatalf("revert op = %v", op)
	}
	mustRun(t, adm, ExitOK, "change", "apply", change["id"].(string))
	if body := records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]["content"].(map[string]any)["body"]; body != "Version one." {
		t.Fatalf("reverted body = %v", body)
	}

	// Reverting a removed entry re-adds it.
	k.remove(noteID(10))
	change = readyChange(t, mustRun(t, adm, ExitOK, "entry", "revert", "--message", "Bring it back", "--wait", "deploy-notes", first).stdout)
	if op := change["ops"].([]any)[0].(map[string]any); op["op"] != "add" {
		t.Fatalf("re-add op = %v", op)
	}
	mustRun(t, adm, ExitOK, "change", "apply", change["id"].(string))
	if body := records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]["content"].(map[string]any)["body"]; body != "Version one." {
		t.Fatalf("re-added body = %v", body)
	}
}

func TestChangeCommandsAndWaitCodes(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Deploy on Fridays."))
	te := k.clientEnv(t)
	adm := k.adminEnv(t)

	if r := te.run("change", "get", "--wait"); r.code != ExitUsage {
		t.Fatalf("wait without a change = %+v", r)
	}

	staged := readyChange(t, mustRun(t, te, ExitOK, "entry", "set", "--wait", "deploy-notes", "content.body", "Ready.").stdout)
	// A status filter lists it for the admin; the client's own list has it too.
	queue := records(t, mustRun(t, adm, ExitOK, "change", "get", "--status", "staged").stdout)
	if len(queue) != 1 || queue[0]["id"] != staged["id"] {
		t.Fatalf("staged filter = %v", queue)
	}
	own := records(t, mustRun(t, te, ExitOK, "change", "get").stdout)
	found := false
	for _, rec := range own {
		if rec["id"] == staged["id"] {
			found = true
		}
	}
	if !found {
		t.Fatalf("own changes lack the staged change = %v", own)
	}
	// Waiting on a staged change is 0; checking it again keeps it staged.
	if r := te.run("change", "get", "--wait", staged["id"].(string)); r.code != ExitOK {
		t.Fatalf("wait on staged = %+v", r)
	}
	checked := records(t, mustRun(t, adm, ExitOK, "change", "check", staged["id"].(string)).stdout)
	if len(checked) != 1 || checked[0]["status"] != "staged" {
		t.Fatalf("check = %v", checked)
	}
	applied := records(t, mustRun(t, adm, ExitOK, "change", "apply", staged["id"].(string)).stdout)
	if len(applied) != 1 || applied[0]["status"] != "applied" {
		t.Fatalf("apply = %v", applied)
	}
	// Two staged edits base on the same revision. Applying one makes the
	// other stale, and waiting on it is a problem.
	first := readyChange(t, mustRun(t, te, ExitOK, "entry", "set", "deploy-notes", "content.body", "First.").stdout)
	second := readyChange(t, mustRun(t, te, ExitOK, "entry", "set", "deploy-notes", "content.body", "Second.").stdout)
	mustRun(t, adm, ExitOK, "change", "apply", first["id"].(string))
	if r := te.run("change", "get", "--wait", second["id"].(string)); r.code != ExitProblems {
		t.Fatalf("wait on stale = %+v", r)
	}
}

func TestCompletionForChangesAndStatuses(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Deploy on Fridays."))
	te := k.clientEnv(t)
	change := readyChange(t, mustRun(t, te, ExitOK, "entry", "set", "--wait", "deploy-notes", "content.body", "Ready.").stdout)
	id := change["id"].(string)

	r := mustRun(t, te, ExitOK, "__complete", "change", "get", "chg_")
	if !strings.Contains(r.stdout, id+"\tstaged") {
		t.Fatalf("change completion = %q", r.stdout)
	}
	r = mustRun(t, te, ExitOK, "__complete", "change", "get", "--status", "s")
	if !strings.Contains(r.stdout, "staged") || strings.Contains(r.stdout, "applied") {
		t.Fatalf("status completion = %q", r.stdout)
	}
}

func TestEntryAddBlockedByPolicyCheck(t *testing.T) {
	k := newKBServer(t)
	k.strictNoteType(t)
	te := k.clientEnv(t)

	r := te.run("entry", "add", "--type", "strict-note", "--title", "Untagged", "--field", "body=Body.", "--wait")
	if r.code != ExitProblems {
		t.Fatalf("blocked add = %+v", r)
	}
	recs := records(t, r.stdout)
	if len(recs) != 1 || recs[0]["status"] != "failed" {
		t.Fatalf("blocked change = %v", recs)
	}
	checks := recs[0]["checks"].([]any)
	if len(checks) != 1 || checks[0].(map[string]any)["status"] != "failed" {
		t.Fatalf("blocked checks = %v", checks)
	}
	// With the required tag it passes and waits at ready.
	r = mustRun(t, te, ExitOK, "entry", "add", "--type", "strict-note", "--title", "Tagged", "--tag", "must-have",
		"--field", "body=Body.", "--wait")
	if status := readyChange(t, r.stdout)["status"]; status != "staged" {
		t.Fatalf("tagged add = %v", status)
	}
}

func TestEntryLinkFlagsAndFieldFile(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Deploy on Fridays."),
		noteEntry(11, "target", "Target", "A target."),
		noteEntry(12, "target-two", "Target two", "Another target."))
	te := k.clientEnv(t)

	linkTargets := func(r result) []string {
		t.Helper()
		after := readyChange(t, r.stdout)["ops"].([]any)[0].(map[string]any)["after"].(map[string]any)
		var got []string
		for _, raw := range after["links"].([]any) {
			got = append(got, raw.(map[string]any)["target"].(string))
		}
		return got
	}
	if got := linkTargets(mustRun(t, te, ExitOK, "entry", "set", "--dry-run", "--link", "related=target", "deploy-notes")); len(got) != 1 || got[0] != noteID(11) {
		t.Fatalf("--link = %v", got)
	}
	if got := linkTargets(mustRun(t, te, ExitOK, "entry", "set", "--dry-run", "--links", "related=target,target-two", "deploy-notes")); len(got) != 2 {
		t.Fatalf("--links = %v", got)
	}
	// --unlink removes one target from an entry that has both.
	k.update(noteID(10), func(e *domain.Entry) {
		e.Links = []domain.Link{{Relation: "related", Target: noteID(11)}, {Relation: "related", Target: noteID(12)}}
	})
	if got := linkTargets(mustRun(t, te, ExitOK, "entry", "set", "--dry-run", "--unlink", "related=target", "deploy-notes")); len(got) != 1 || got[0] != noteID(12) {
		t.Fatalf("--unlink = %v", got)
	}
	if got := linkTargets(mustRun(t, te, ExitOK, "entry", "unset", "--dry-run", "--unlink", "related=target-two", "deploy-notes", "summary")); len(got) != 1 || got[0] != noteID(11) {
		t.Fatalf("unset --unlink = %v", got)
	}

	// A field read from a file.
	path := te.writeFile(filepath.Join(te.vars["HOME"], "body.md"), "From a file.\n", 0o600)
	after := readyChange(t, mustRun(t, te, ExitOK, "entry", "add", "--dry-run", "--type", "note", "--title", "From file",
		"--field-file", "body="+path).stdout)["ops"].([]any)[0].(map[string]any)["after"].(map[string]any)
	if after["content"].(map[string]any)["body"] != "From a file.\n" {
		t.Fatalf("--field-file body = %q", after["content"])
	}
	if r := te.run("entry", "add", "--type", "note", "--title", "X", "--field", "body=-"); r.code != ExitUsage {
		t.Fatalf("--field body=- = %+v", r)
	}
}

func TestEntryAddLinksWithinOneChange(t *testing.T) {
	k := newKBServer(t)
	te := k.clientEnv(t)
	te.stdin = strings.NewReader(
		`{"kind":"kb-entry","schema_version":1,"id":"` + entryID(30) + `","type":"note","slug":"parent-note","title":"Parent","content":{"body":"Parent."},"tags":[],"keys":{},"links":[]}` + "\n" +
			`{"kind":"kb-entry","schema_version":1,"id":"` + entryID(31) + `","type":"note","slug":"child-note","title":"Child","content":{"body":"Child."},"tags":[],"keys":{},"links":[{"relation":"related","target":"` + entryID(30) + `"}]}` + "\n")
	change := readyChange(t, mustRun(t, te, ExitOK, "entry", "add", "--wait").stdout)
	if ops := change["ops"].([]any); len(ops) != 2 {
		t.Fatalf("add ops = %v", ops)
	}
	adm := k.adminEnv(t)
	mustRun(t, adm, ExitOK, "change", "apply", change["id"].(string))
	child := records(t, mustRun(t, te, ExitOK, "entry", "get", "child-note").stdout)[0]
	links := child["links"].([]any)
	if len(links) != 1 || links[0].(map[string]any)["target"] != entryID(30) {
		t.Fatalf("child links = %v", links)
	}
}

func TestEntryExtrasAuthoring(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(11, "extra-notes", "Extra notes", "A note with extras."))
	te := k.clientEnv(t)

	approve := func(id string) {
		t.Helper()
		adm := k.adminEnv(t)
		mustRun(t, adm, ExitOK, "change", "apply", id)
	}

	// Top-level and content extras can be set as JSON.
	r := mustRun(t, te, ExitOK, "entry", "set", "--wait", "extra-notes", "x-team", `{"team":"kb"}`)
	change := readyChange(t, r.stdout)
	approve(change["id"].(string))
	rec := records(t, mustRun(t, te, ExitOK, "entry", "get", "extra-notes").stdout)[0]
	if extra, _ := rec["x-team"].(map[string]any); extra["team"] != "kb" {
		t.Fatalf("top-level extra = %v", rec)
	}

	r = mustRun(t, te, ExitOK, "entry", "set", "--wait", "extra-notes", "content.x-chapter", `{"n":2}`)
	change = readyChange(t, r.stdout)
	approve(change["id"].(string))
	rec = records(t, mustRun(t, te, ExitOK, "entry", "get", "extra-notes").stdout)[0]
	if extra, _ := rec["content"].(map[string]any)["x-chapter"].(map[string]any); extra["n"] != float64(2) {
		t.Fatalf("content extra = %v", rec["content"])
	}

	// A value that is not JSON is kept as text.
	r = mustRun(t, te, ExitOK, "entry", "set", "--wait", "extra-notes", "x-note", "plain text")
	change = readyChange(t, r.stdout)
	approve(change["id"].(string))
	rec = records(t, mustRun(t, te, ExitOK, "entry", "get", "extra-notes").stdout)[0]
	if rec["x-note"] != "plain text" {
		t.Fatalf("text extra = %v", rec["x-note"])
	}

	// Flag-built entries take both extra scopes; unset clears both scopes.
	r = mustRun(t, te, ExitOK, "entry", "add", "--wait", "--type", "note", "--title", "Flag extras",
		"--field", "body=Body.", "--extra", `x-flag={"ok":true}`, "--extra", "content.x-tag=one")
	change = readyChange(t, r.stdout)
	approve(change["id"].(string))
	recs := records(t, mustRun(t, te, ExitOK, "entry", "get", "flag-extras").stdout)
	if len(recs) != 1 {
		t.Fatalf("flag extras entry = %v", recs)
	}
	if recs[0]["x-flag"] == nil || recs[0]["content"].(map[string]any)["x-tag"] != "one" {
		t.Fatalf("flag extras = %v", recs[0])
	}

	r = mustRun(t, te, ExitOK, "entry", "unset", "--wait", "flag-extras", "x-flag", "content.x-tag")
	change = readyChange(t, r.stdout)
	approve(change["id"].(string))
	rec = records(t, mustRun(t, te, ExitOK, "entry", "get", "flag-extras").stdout)[0]
	if _, ok := rec["x-flag"]; ok {
		t.Fatalf("top-level extra was not cleared: %v", rec)
	}
	if _, ok := rec["content"].(map[string]any)["x-tag"]; ok {
		t.Fatalf("content extra was not cleared: %v", rec["content"])
	}
}

func TestChangeValidateDiffApplyUndo(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Deploy on Fridays."))
	te := k.clientEnv(t)

	staged := readyChange(t, mustRun(t, te, ExitOK, "entry", "set", "--wait", "deploy-notes", "content.body", "Deploy on Mondays.").stdout)
	id := staged["id"].(string)
	if got := records(t, mustRun(t, te, ExitOK, "change", "validate", id).stdout)[0]; got["status"] != "staged" {
		t.Fatalf("validate = %v", got)
	}
	diff := records(t, mustRun(t, te, ExitOK, "change", "diff", id).stdout)[0]
	if diff["kind"] != "kb-change-diff" || diff["change_id"] != id {
		t.Fatalf("diff record = %v", diff)
	}
	if text, _ := diff["text"].(string); !strings.Contains(text, "-content.body") || !strings.Contains(text, "+content.body") {
		t.Fatalf("diff text = %q", text)
	}
	applied := records(t, mustRun(t, te, ExitOK, "change", "apply", id).stdout)[0]
	if applied["status"] != "applied" {
		t.Fatalf("apply = %v", applied)
	}
	if body := records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]["content"].(map[string]any)["body"]; body != "Deploy on Mondays." {
		t.Fatalf("body after apply = %v", body)
	}
	undone := records(t, mustRun(t, te, ExitOK, "change", "undo", id).stdout)[0]
	if undone["status"] != "applied" {
		t.Fatalf("undo = %v", undone)
	}
	if body := records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]["content"].(map[string]any)["body"]; body != "Deploy on Fridays." {
		t.Fatalf("body after undo = %v", body)
	}
	// Undo is a new change and is itself reversible.
	undoneID := undone["id"].(string)
	mustRun(t, te, ExitOK, "change", "undo", undoneID)
	if body := records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]["content"].(map[string]any)["body"]; body != "Deploy on Mondays." {
		t.Fatalf("body after undo of undo = %v", body)
	}
}
