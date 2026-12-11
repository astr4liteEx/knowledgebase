package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/datalock"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

const authoringTypeYAML = `
name: local-note
title: Local note
description: A type authored through the solo CLI.
x-owner: local-team
fields:
  - name: body
    type: markdown
    required: true
    x-unit: paragraph
keys:
  - name: cve
    required: false
    x-key: binding
relations:
  - name: related
    target_types: []
    x-relation: see-also
render:
  markdown:
    scope: entry
    template: |
      # {{ .entry.title }}

      {{ .entry.content.body }}
    x-render: markdown
emit:
  - name: finding
    kind: finding
    description: A finding-shaped projection.
    template: '{"kind":"finding","title":{{printf "%q" .entry.title}}}'
    x-emit: finding
checks:
  inherit: true
  x-checks: local
`

func localDataDir(t *testing.T, te *testEnv) string {
	t.Helper()
	return filepath.Join(te.vars["HOME"], "kbdata")
}

func TestTypeAuthoringLocalRoundTrip(t *testing.T) {
	te := newTestEnv(t)
	dir := localDataDir(t, te)
	file := te.writeFile(filepath.Join(te.vars["HOME"], "local-note.yaml"), authoringTypeYAML, 0o600)

	r := mustRun(t, te, ExitOK, "--data", dir, "type", "set", file)
	recs := records(t, r.stdout)
	if len(recs) != 1 || recs[0]["kind"] != "kb-type" || recs[0]["name"] != "local-note" {
		t.Fatalf("type set = %v", recs)
	}
	if recs[0]["rev"] == "" || recs[0]["rev"] == nil {
		t.Fatalf("type set has no rev: %v", recs[0])
	}
	if recs[0]["x-owner"] != "local-team" {
		t.Fatalf("type extras = %v", recs[0])
	}
	fields := recs[0]["fields"].([]any)
	if fields[0].(map[string]any)["x-unit"] != "paragraph" {
		t.Fatalf("field extras = %v", fields[0])
	}
	emits := recs[0]["emits"].([]any)
	if emits[0].(map[string]any)["x-emit"] != "finding" {
		t.Fatalf("emit extras = %v", emits[0])
	}
	keys := recs[0]["keys"].([]any)
	if keys[0].(map[string]any)["x-key"] != "binding" {
		t.Fatalf("key binding extras = %v", keys[0])
	}
	relations := recs[0]["relations"].([]any)
	if relations[0].(map[string]any)["x-relation"] != "see-also" {
		t.Fatalf("relation extras = %v", relations[0])
	}
	renderers := recs[0]["renderers"].(map[string]any)
	if renderers["markdown"].(map[string]any)["x-render"] != "markdown" {
		t.Fatalf("renderer extras = %v", renderers)
	}
	checks := recs[0]["checks"].(map[string]any)
	if checks["x-checks"] != "local" {
		t.Fatalf("check extras = %v", checks)
	}
	if info, err := os.Stat(filepath.Join(dir, localDatabaseName)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("database mode = %v, %v", info, err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("data directory mode = %v, %v", info, err)
	}

	r = mustRun(t, te, ExitOK, "--data", dir, "type", "get", "local-note")
	got := records(t, r.stdout)
	if len(got) != 1 || got[0]["rev"] != recs[0]["rev"] || got[0]["x-owner"] != "local-team" {
		t.Fatalf("type get = %v", got)
	}

	r = mustRun(t, te, ExitOK, "--data", dir, "type", "get", "local-note", "--format", "yaml")
	for _, want := range []string{"name: local-note", "x-owner: local-team", "x-unit: paragraph", "x-emit: finding"} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("type YAML lacks %q:\n%s", want, r.stdout)
		}
	}

	mustRun(t, te, ExitOK, "--data", dir, "type", "remove", "--yes", "local-note")
	r = mustRun(t, te, ExitProblems, "--data", dir, "type", "get", "local-note")
	if !strings.Contains(r.stderr, "not registered") {
		t.Fatalf("removed type = %+v", r)
	}
}

func TestKeyAuthoringLocal(t *testing.T) {
	te := newTestEnv(t)
	dir := localDataDir(t, te)
	keyFile := te.writeFile(filepath.Join(te.vars["HOME"], "example-key.json"),
		`{"kind":"kb-key","schema_version":1,"name":"example.thing","title":"Example thing","input":"thing","normalize":"lower","pattern":"^[a-z0-9-]+$","x-owner":"local-team"}`, 0o600)

	r := mustRun(t, te, ExitOK, "--data", dir, "key", "set", keyFile)
	recs := records(t, r.stdout)
	if len(recs) != 1 || recs[0]["kind"] != "kb-key" || recs[0]["x-owner"] != "local-team" {
		t.Fatalf("key set = %v", recs)
	}
	rev := recs[0]["rev"].(string)
	if rev == "" {
		t.Fatal("key set has no rev")
	}
	r = mustRun(t, te, ExitOK, "--data", dir, "key", "get", "example.thing")
	if got := records(t, r.stdout); len(got) != 1 || got[0]["rev"] != rev {
		t.Fatalf("key get = %v", got)
	}

	// The revision guard refuses a second write that did not read the key.
	r = mustRun(t, te, ExitProblems, "--data", dir, "key", "set", keyFile)
	if !strings.Contains(r.stderr, "--if-rev") {
		t.Fatalf("stale key = %+v", r)
	}

	// A key bound to a type cannot be deleted.
	typeFile := te.writeFile(filepath.Join(te.vars["HOME"], "bound.yaml"), "name: bound-note\ntitle: Bound note\nfields:\n  - name: body\n    type: text\nkeys:\n  - name: example.thing\n", 0o600)
	mustRun(t, te, ExitOK, "--data", dir, "type", "set", typeFile)
	r = mustRun(t, te, ExitProblems, "--data", dir, "key", "remove", "--yes", "example.thing")
	if !strings.Contains(r.stderr, "still used") {
		t.Fatalf("bound key remove = %+v", r)
	}
	mustRun(t, te, ExitOK, "--data", dir, "type", "remove", "--yes", "bound-note")
	mustRun(t, te, ExitOK, "--data", dir, "key", "remove", "--yes", "example.thing")
	mustRun(t, te, ExitProblems, "--data", dir, "key", "get", "example.thing")
}

func TestTypeSetDryRunAndTemplateValidation(t *testing.T) {
	te := newTestEnv(t)
	dir := localDataDir(t, te)
	file := te.writeFile(filepath.Join(te.vars["HOME"], "dry.yaml"), "name: dry-note\ntitle: Dry note\nfields:\n  - name: body\n    type: text\n    x-note: kept\n", 0o600)

	// A dry run never creates the database.
	mustRun(t, te, ExitFailed, "--data", dir, "type", "set", "--dry-run", file)
	if _, err := os.Stat(filepath.Join(dir, localDatabaseName)); !os.IsNotExist(err) {
		t.Fatalf("dry run created the database: %v", err)
	}

	seed := te.writeFile(filepath.Join(te.vars["HOME"], "seed.yaml"), "name: seed-note\ntitle: Seed note\nfields:\n  - name: body\n    type: text\n", 0o600)
	mustRun(t, te, ExitOK, "--data", dir, "type", "set", seed)
	r := mustRun(t, te, ExitOK, "--data", dir, "type", "set", "--dry-run", file)
	recs := records(t, r.stdout)
	fields := recs[0]["fields"].([]any)
	if len(recs) != 1 || recs[0]["rev"] != nil || fields[0].(map[string]any)["x-note"] != "kept" {
		t.Fatalf("dry run = %v", recs)
	}

	bad := te.writeFile(filepath.Join(te.vars["HOME"], "bad-emit.yaml"), "name: bad-emit\ntitle: Bad emit\nfields:\n  - name: body\n    type: text\nemit:\n  - name: finding\n    kind: finding\n    template: '{{ .entry.title'\n", 0o600)
	r = mustRun(t, te, ExitProblems, "--data", dir, "type", "set", bad)
	if !strings.Contains(r.stderr, "does not parse") {
		t.Fatalf("bad emit = %+v", r)
	}
	r = mustRun(t, te, ExitProblems, "--data", dir, "type", "get", "bad-emit")
	if !strings.Contains(r.stderr, "not registered") {
		t.Fatalf("bad emit was stored: %+v", r)
	}
}

func TestLocalWriterLockAndConfig(t *testing.T) {
	te := newTestEnv(t)
	dir := localDataDir(t, te)
	file := te.writeFile(filepath.Join(te.vars["HOME"], "locked.yaml"), "name: locked-note\ntitle: Locked note\nfields:\n  - name: body\n    type: text\n", 0o600)

	lock, err := datalock.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := mustRun(t, te, ExitFailed, "--data", dir, "type", "set", file)
	if !strings.Contains(r.stderr, "in use") {
		t.Fatalf("locked write = %+v", r)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}

	// data.dir in the settings file selects the same local database without a flag.
	te.writeFile(filepath.Join(te.configDir(), "config.yaml"), "data:\n  dir: "+dir+"\n", 0o600)
	mustRun(t, te, ExitOK, "type", "set", file)
	r = mustRun(t, te, ExitOK, "type", "get", "locked-note")
	var typ domain.Type
	if err := json.Unmarshal([]byte(strings.TrimSpace(r.stdout)), &typ); err != nil {
		t.Fatal(err)
	}
	if typ.Name != "locked-note" {
		t.Fatalf("configured local read = %s", r.stdout)
	}
}

func TestLocalDataDirPrecedence(t *testing.T) {
	te := newTestEnv(t)
	a := filepath.Join(t.TempDir(), "a", "knowledgebase.sqlite")
	b := filepath.Join(t.TempDir(), "b", "knowledgebase.sqlite")
	c := filepath.Join(t.TempDir(), "c", "knowledgebase.sqlite")
	te.writeFile(filepath.Join(te.configDir(), "config.yaml"), "data:\n  dir: "+filepath.Dir(a)+"\n", 0o600)

	check := func(source, value string, args ...string) {
		t.Helper()
		cmd := append([]string{"config", "get", "data.dir"}, args...)
		r := mustRun(t, te, ExitOK, cmd...)
		rec := records(t, r.stdout)
		if len(rec) != 1 || rec[0]["value"] != value || rec[0]["source"] != source {
			t.Fatalf("config %v = %v", args, rec)
		}
	}
	check("file", filepath.Dir(a))

	one := te.writeFile(filepath.Join(te.vars["HOME"], "one.yaml"), "name: one-note\ntitle: One note\nfields: []\n", 0o600)
	mustRun(t, te, ExitOK, "type", "set", one)
	if _, err := os.Stat(a); err != nil {
		t.Fatalf("configured data.dir: %v", err)
	}

	te.vars["KNOWLEDGEBASE_DATA"] = filepath.Dir(b)
	check("env", filepath.Dir(b))
	two := te.writeFile(filepath.Join(te.vars["HOME"], "two.yaml"), "name: two-note\ntitle: Two note\nfields: []\n", 0o600)
	mustRun(t, te, ExitOK, "type", "set", two)
	if _, err := os.Stat(b); err != nil {
		t.Fatalf("KNOWLEDGEBASE_DATA: %v", err)
	}

	check("flag", filepath.Dir(c), "--data", filepath.Dir(c))
	three := te.writeFile(filepath.Join(te.vars["HOME"], "three.yaml"), "name: three-note\ntitle: Three note\nfields: []\n", 0o600)
	mustRun(t, te, ExitOK, "--data", filepath.Dir(c), "type", "set", three)
	if _, err := os.Stat(c); err != nil {
		t.Fatalf("--data: %v", err)
	}
}

func TestTypeUndoRestoresDefinitionFromOplog(t *testing.T) {
	te := newTestEnv(t)
	dir := localDataDir(t, te)
	file := te.writeFile(filepath.Join(te.vars["HOME"], "local-note.yaml"), authoringTypeYAML, 0o600)
	first := records(t, mustRun(t, te, ExitOK, "--data", dir, "type", "set", file).stdout)[0]
	rev, _ := first["rev"].(string)
	secondYAML := strings.Replace(authoringTypeYAML, "description: A type authored through the solo CLI.", "description: A changed description.", 1)
	secondFile := te.writeFile(filepath.Join(te.vars["HOME"], "local-note-2.yaml"), secondYAML, 0o600)
	mustRun(t, te, ExitOK, "--data", dir, "type", "set", "--if-rev", rev, secondFile)

	restored := records(t, mustRun(t, te, ExitOK, "--data", dir, "type", "undo", "local-note").stdout)[0]
	if restored["description"] != "A type authored through the solo CLI." {
		t.Fatalf("type undo = %v", restored)
	}
	again := records(t, mustRun(t, te, ExitOK, "--data", dir, "type", "undo", "local-note").stdout)[0]
	if again["description"] != "A changed description." {
		t.Fatalf("type undo of undo = %v", again)
	}
}
