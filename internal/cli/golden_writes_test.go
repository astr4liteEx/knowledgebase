package cli

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/cache"
	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// serverIDs masks the token and request IDs the fixture mints at random, so
// a golden is stable across runs.
var serverIDs = regexp.MustCompile(`\b(tok|req)_[0-9a-hjkmnp-tv-z]{26}`)

// chgID is a fixed change ID for the write goldens.
func chgID(n int) string { return fmt.Sprintf("chg_01jd%022d", n) }

// serverWriteGoldenRuns exercise the write and review commands against the
// fixture server and one local pending change.
func serverWriteGoldenRuns() []goldenRun {
	return []goldenRun{
		{name: "server-change-get", args: []string{"change", "get", chgID(102)}},
		{name: "server-change-get-tty", args: []string{"change", "get", chgID(102)}, tty: true},
		{name: "server-change-list-tty", args: []string{"change", "get"}, tty: true},
		{name: "server-entry-pending", args: []string{"entry", "get", "deploy-notes"}},
		{name: "server-entry-pending-tty", args: []string{"entry", "get", "deploy-notes"}, tty: true},
		{name: "server-entry-published-only", args: []string{"entry", "get", "--published-only", "deploy-notes"}},
		{name: "server-change-unknown", args: []string{"change", "get", chgID(199)}, code: ExitProblems},
		{name: "server-entry-set-unknown-path", args: []string{"entry", "set", "deploy-notes", "bogus", "x"}, code: ExitUsage},
		{name: "server-entry-remove-referenced", args: []string{"entry", "remove", "--yes", "gone"}, code: ExitProblems},
		{name: "server-change-reject-no-reason", args: []string{"change", "reject", chgID(102)}, code: ExitUsage},
	}
}

// serverWriteGoldenOutputs builds a world with one ready change and one
// blocked change, keeps the ready one in the client's cache as a pending
// change, and runs the write goldens.
func serverWriteGoldenOutputs(t *testing.T) map[string][2]string {
	t.Helper()
	ctx := context.Background()
	k := newKBServer(t)
	k.add(noteEntry(10, "deploy-notes", "Deploy notes", "Deploy on Fridays."),
		noteEntry(11, "keep", "Keep", "Keep me."),
		noteEntry(12, "gone", "Gone", "Remove me."),
		noteEntry(13, "referrer", "Referrer", "I point at gone.",
			domain.Link{Relation: "related", Target: noteID(12)}))
	k.strictNoteType(t)
	te := k.clientEnv(t)
	author := domain.Author{ID: k.clientMeta.ID, Name: k.clientMeta.Name}

	// A ready set of the note's body.
	before, err := k.store.Entry(ctx, "deploy-notes")
	if err != nil {
		t.Fatal(err)
	}
	after := entryCopy(before)
	after.Content["body"] = "Deploy on Mondays."
	ready := k.seedChange(t, author, change.CreateRequest{
		ID: chgID(101), Message: "Deploy on Mondays",
		Ops: []change.InputOp{{Op: domain.OpSet, EntryID: before.ID, BaseRev: before.Rev, Entry: after}},
	}, domain.ChangeReady)
	// A blocked add: the strict type requires the must-have tag.
	strict := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: "kb_01jd0000000000000000000100", Type: "strict-note", Slug: "untagged-note",
		Title: "Untagged note", Content: map[string]any{"body": "A note without the tag."},
		Tags: []string{}, Keys: map[string][]string{}, Links: []domain.Link{},
	}
	k.seedChange(t, author, change.CreateRequest{
		ID: chgID(102), Message: "Add untagged note",
		Ops: []change.InputOp{{Op: domain.OpAdd, EntryID: strict.ID, Entry: strict}},
	}, domain.ChangeBlocked)

	// The ready change is what the client has locally.
	ch, err := cache.Open(te.cachePath())
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.PutPendingChange(ctx, k.url, ready); err != nil {
		t.Fatal(err)
	}
	ch.Close()

	out := map[string][2]string{}
	for _, run := range serverWriteGoldenRuns() {
		te.env.StdoutTTY, te.env.StderrTTY, te.env.Width = run.tty, run.tty, 0
		delete(te.vars, "NO_COLOR")
		if run.tty {
			te.env.Width = 100
			te.vars["NO_COLOR"] = "1"
		}
		r := te.run(run.args...)
		if r.code != run.code {
			t.Fatalf("%s: exit %d, want %d\nstdout:\n%s\nstderr:\n%s", run.name, r.code, run.code, r.stdout, r.stderr)
		}
		mask := strings.NewReplacer(k.url, "@server", te.vars["HOME"], "@home")
		out[run.name] = [2]string{serverIDs.ReplaceAllString(mask.Replace(r.stdout), "${1}_..."),
			serverIDs.ReplaceAllString(mask.Replace(r.stderr), "${1}_...")}
	}
	return out
}

// seedChange creates a change through the service and waits for status.
func (k *kbServer) seedChange(t *testing.T, author domain.Author, req change.CreateRequest, status domain.ChangeStatus) *domain.Change {
	t.Helper()
	ctx := context.Background()
	if _, err := k.service.Create(ctx, req, author); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		change, err := k.service.Get(ctx, req.ID)
		if err == nil && change.Status == status {
			return change
		}
		if time.Now().After(deadline) {
			got := "no answer"
			if err == nil {
				got = string(change.Status)
			}
			t.Fatalf("change %s is %s, want %s", req.ID, got, status)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestServerWriteGoldenRuns(t *testing.T) {
	got := serverWriteGoldenOutputs(t)
	for _, run := range serverWriteGoldenRuns() {
		outPath, errPath := goldenFiles(run)
		if want := readGolden(t, outPath); got[run.name][0] != want {
			t.Errorf("stdout differs from %s; rerun with UPDATE_GOLDEN=1 and review the diff\n--- got ---\n%s\n--- want ---\n%s", outPath, got[run.name][0], want)
		}
		if want := readGolden(t, errPath); got[run.name][1] != want {
			t.Errorf("stderr differs from %s; rerun with UPDATE_GOLDEN=1 and review the diff\n--- got ---\n%s\n--- want ---\n%s", errPath, got[run.name][1], want)
		}
	}
}

func TestUpdateServerWriteGoldenRuns(t *testing.T) {
	if os.Getenv("UPDATE_GOLDEN") == "" {
		t.Skip("set UPDATE_GOLDEN=1 to rewrite internal/cli/testdata/golden")
	}
	got := serverWriteGoldenOutputs(t)
	for _, run := range serverWriteGoldenRuns() {
		outPath, errPath := goldenFiles(run)
		writeGolden(t, outPath, got[run.name][0])
		writeGolden(t, errPath, got[run.name][1])
	}
}

// serverWriteGoldenFiles are the write goldens' JSON Lines files.
func serverWriteGoldenFiles() []string {
	var out []string
	for _, run := range serverWriteGoldenRuns() {
		if path, _ := goldenFiles(run); strings.HasSuffix(path, ".jsonl") {
			out = append(out, path)
		}
	}
	return out
}
