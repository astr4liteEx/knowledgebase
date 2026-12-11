package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/datalock"
)

func TestBackupRestoreRoundTrip(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "keep-note", "Keep note", "The keep body."),
		noteEntry(11, "other-note", "Other note", "The other body."))
	te := k.clientEnv(t)
	backupDir := filepath.Join(t.TempDir(), "backups")
	r := mustRun(t, te, ExitOK, "backup", "--dir", backupDir)
	if !strings.Contains(r.stdout, "backup: ") || !strings.Contains(r.stdout, "sha256: ") {
		t.Fatalf("backup = %q", r.stdout)
	}
	files, err := filepath.Glob(filepath.Join(backupDir, "kb-*.sqlite"))
	if err != nil || len(files) != 1 {
		t.Fatalf("backups = %v, %v", files, err)
	}
	mustRun(t, te, ExitOK, "verify", files[0])
	if _, err := os.Stat(files[0] + ".sha256"); err != nil {
		t.Fatalf("snapshot sidecar: %v", err)
	}

	// A later entry is not in the snapshot and must disappear on restore.
	k.add(noteEntry(12, "later-note", "Later note", "Written after the backup."))
	if err := k.store.Close(); err != nil {
		t.Fatal(err)
	}
	r = mustRun(t, te, ExitOK, "restore", "--yes", files[0])
	if !strings.Contains(r.stdout, "restored: ") || !strings.Contains(r.stdout, "entries: 2") {
		t.Fatalf("restore = %q", r.stdout)
	}
	if r := mustRun(t, te, ExitOK, "entry", "get", "keep-note"); !strings.Contains(r.stdout, "keep-note") {
		t.Fatalf("restored entry = %q", r.stdout)
	}
	if r := mustRun(t, te, ExitProblems, "entry", "get", "later-note"); !strings.Contains(r.stderr, "no entry") {
		t.Fatalf("entry written after the backup survived: %+v", r)
	}
	preserved, err := filepath.Glob(filepath.Join(k.dir, "knowledgebase.sqlite.before-restore-*"))
	if err != nil || len(preserved) == 0 {
		t.Fatalf("previous database was not preserved: %v, %v", preserved, err)
	}
	// History and the oplog came back with the snapshot.
	history := records(t, mustRun(t, te, ExitOK, "entry", "history", "keep-note").stdout)
	if len(history) == 0 {
		t.Fatal("restored entry has no history")
	}
	mustRun(t, te, ExitOK, "verify")
}

func TestBackupAndRestoreRespectOneWriterLock(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "keep-note", "Keep note", "Body."))
	te := k.clientEnv(t)
	lock, err := datalock.Acquire(k.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	backupDir := filepath.Join(t.TempDir(), "backups")
	r := mustRun(t, te, ExitFailed, "backup", "--dir", backupDir)
	if !strings.Contains(r.stderr, "in use") {
		t.Fatalf("backup beside the lock = %+v", r)
	}
	if files, _ := filepath.Glob(filepath.Join(backupDir, "kb-*.sqlite")); len(files) != 0 {
		t.Fatalf("a refused backup wrote %v", files)
	}
}

func TestExportImportRoundTrip(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	exportFile := filepath.Join(t.TempDir(), "definitions.jsonl")
	r := mustRun(t, te, ExitOK, "export", exportFile)
	if !strings.Contains(r.stdout, "exported: ") || !strings.Contains(r.stdout, "entries: 5") {
		t.Fatalf("export = %q", r.stdout)
	}
	first, err := os.ReadFile(exportFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(first), `{"kind":"kb-export"`) {
		t.Fatalf("export does not start with its header: %q", first[:40])
	}

	target := t.TempDir()
	dst := newTestEnv(t)
	r = mustRun(t, dst, ExitOK, "--data", target, "import", exportFile)
	if !strings.Contains(r.stdout, "import: ") || !strings.Contains(r.stdout, "entries created: 5") {
		t.Fatalf("import = %q", r.stdout)
	}
	got := records(t, mustRun(t, dst, ExitOK, "--data", target, "entry", "get", "--limit", "10").stdout)
	if len(got) != 5 {
		t.Fatalf("imported entries = %d, want 5", len(got))
	}
	if got[0]["title"] == "" || got[0]["rev"] == "" {
		t.Fatalf("imported entry lost its title or revision: %v", got[0])
	}

	again := filepath.Join(t.TempDir(), "round.jsonl")
	mustRun(t, dst, ExitOK, "--data", target, "export", again)
	second, err := os.ReadFile(again)
	if err != nil {
		t.Fatal(err)
	}
	// The header cursor and the target's own seeded type timestamps differ;
	// every entry after them is byte-identical, revisions included.
	if before, after := exportedEntries(first), exportedEntries(second); before != after {
		t.Fatalf("entries changed after the round trip:\n%s\n---\n%s", before, after)
	}
}

func TestImportValidationRefusesBadExport(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	good := filepath.Join(t.TempDir(), "definitions.jsonl")
	mustRun(t, te, ExitOK, "export", good)
	data, err := os.ReadFile(good)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) < 3 {
		t.Fatalf("export has %d lines", len(lines))
	}
	broken := filepath.Join(t.TempDir(), "broken.jsonl")
	if err := os.WriteFile(broken, []byte(strings.Join(lines[:len(lines)-1], "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	dst := newTestEnv(t)
	r := mustRun(t, dst, ExitProblems, "--data", target, "import", broken)
	if !strings.Contains(r.stderr, "incomplete") && !strings.Contains(r.stderr, "counts") {
		t.Fatalf("truncated import = %+v", r)
	}
	status := mustRun(t, dst, ExitOK, "--data", target, "status")
	if !strings.Contains(status.stdout, `"exists":false`) {
		t.Fatalf("a refused import created a database: %s", status.stdout)
	}
}

func TestSearchUsesFTSText(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "canary-note", "Unrelated title", "Canary text lives here."),
		noteEntry(11, "other-note", "Other note", "Nothing to match."))
	te := k.clientEnv(t)
	recs := records(t, mustRun(t, te, ExitOK, "search", "canary").stdout)
	if len(recs) != 1 || recs[0]["slug"] != "canary-note" {
		t.Fatalf("search = %v", recs)
	}
	// The same FTS text is reached through entry get's --query.
	query := records(t, mustRun(t, te, ExitOK, "entry", "get", "--query", "canary").stdout)
	if len(query) != 1 || query[0]["id"] != recs[0]["id"] {
		t.Fatalf("entry get --query = %v", query)
	}
	if recs := records(t, mustRun(t, te, ExitOK, "search", "absent-term").stdout); len(recs) != 0 {
		t.Fatalf("absent search = %v", recs)
	}
}

func TestHistoryAndUndoOfAppliedChange(t *testing.T) {
	k := newKBServer(t)
	k.add(noteEntry(10, "keep-note", "Keep note", "Original body."))
	te := k.clientEnv(t)
	set := mustRun(t, te, ExitOK, "entry", "set", "--wait", "keep-note", "content.body", "Edited body.")
	id, _ := readyChange(t, set.stdout)["id"].(string)
	mustRun(t, te, ExitOK, "change", "apply", id)
	if recs := records(t, mustRun(t, te, ExitOK, "entry", "history", "keep-note").stdout); len(recs) != 2 {
		t.Fatalf("history after apply = %v", recs)
	}
	mustRun(t, te, ExitOK, "change", "undo", id)
	recs := records(t, mustRun(t, te, ExitOK, "entry", "get", "keep-note").stdout)
	body := recs[0]["content"].(map[string]any)["body"]
	if body != "Original body." {
		t.Fatalf("body after undo = %v", body)
	}
	if recs := records(t, mustRun(t, te, ExitOK, "entry", "history", "keep-note").stdout); len(recs) != 3 {
		t.Fatalf("history after undo = %v", recs)
	}
}

func exportedEntries(data []byte) string {
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, `"kind":"kb-entry"`) {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}
