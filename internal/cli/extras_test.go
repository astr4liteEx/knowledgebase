package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func applyChange(t *testing.T, te *testEnv, id string) {
	t.Helper()
	mustRun(t, te, ExitOK, "change", "apply", id)
}

func TestEntryExtrasRoundTrip(t *testing.T) {
	k := newKBServer(t)
	e := noteEntry(1, "deploy-notes", "Deploy notes", "Deploy on Fridays.")
	e.Content["x-detail"] = map[string]any{"nested": []any{"a", 7}}
	e.Extra = map[string]json.RawMessage{"x-team": json.RawMessage(`{"keep":true,"owners":["ana"]}`)}
	k.add(e)
	te := k.clientEnv(t)

	got := records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]
	if team := got["x-team"].(map[string]any); team["keep"] != true {
		t.Fatalf("top-level extra after add = %v", got["x-team"])
	}
	if detail := got["content"].(map[string]any)["x-detail"].(map[string]any); detail["nested"].([]any)[0] != "a" {
		t.Fatalf("content extra after add = %v", detail)
	}

	listed := records(t, mustRun(t, te, ExitOK, "entry", "extras", "deploy-notes").stdout)
	if len(listed) != 2 {
		t.Fatalf("extras listing = %v", listed)
	}
	if listed[0]["scope"] != "entry" || listed[0]["name"] != "x-team" || listed[1]["scope"] != "content" || listed[1]["name"] != "x-detail" {
		t.Fatalf("extras listing order = %v", listed)
	}

	// Staging an extras edit shows the top-level member in the diff: this is
	// the review path that used to hide a top-level deletion.
	r := mustRun(t, te, ExitOK, "entry", "extras", "deploy-notes",
		"--set", `x-reviewer={"name":"ana"}`, "--set", `content.x-more=[1,2]`)
	change := readyChange(t, r.stdout)
	diff := records(t, mustRun(t, te, ExitOK, "change", "diff", change["id"].(string)).stdout)[0]
	fields := diff["ops"].([]any)[0].(map[string]any)["fields"].([]any)
	seen := map[string]bool{}
	for _, raw := range fields {
		seen[raw.(map[string]any)["name"].(string)] = true
	}
	if !seen["x-reviewer"] || !seen["content.x-more"] {
		t.Fatalf("diff lacks extras: %v", fields)
	}
	applyChange(t, te, change["id"].(string))

	got = records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]
	if got["x-team"].(map[string]any)["keep"] != true || got["x-reviewer"].(map[string]any)["name"] != "ana" {
		t.Fatalf("top-level extras after edit = %v", got)
	}
	content := got["content"].(map[string]any)
	if content["x-detail"] == nil || content["x-more"] == nil {
		t.Fatalf("content extras after edit = %v", content)
	}

	// A normal field edit keeps every extra.
	r = mustRun(t, te, ExitOK, "entry", "set", "deploy-notes", "content.body", "Deploy on Mondays.")
	applyChange(t, te, readyChange(t, r.stdout)["id"].(string))
	got = records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]
	content = got["content"].(map[string]any)
	if got["x-team"] == nil || got["x-reviewer"] == nil || content["x-detail"] == nil || content["x-more"] == nil {
		t.Fatalf("extras lost on entry set: %v", got)
	}

	// Removing one extra leaves the others.
	r = mustRun(t, te, ExitOK, "entry", "extras", "deploy-notes", "--unset", "content.x-more")
	applyChange(t, te, readyChange(t, r.stdout)["id"].(string))
	got = records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]
	if got["content"].(map[string]any)["x-more"] != nil || got["x-team"] == nil {
		t.Fatalf("extras after unset = %v", got)
	}

	mustRun(t, te, ExitUsage, "entry", "extras", "deploy-notes", "--set", `x-kb-used=["poc"]`)
	mustRun(t, te, ExitUsage, "entry", "set", "deploy-notes", "x-kb-used", `["poc"]`)
	mustRun(t, te, ExitUsage, "entry", "add", "--type", "note", "--title", "N", "--extra", `x-kb-used=["poc"]`)
}

func TestEmitProjectsEntryAndContentExtras(t *testing.T) {
	k := newKBServer(t)
	e := finding(1, "reflected-xss", "Reflected cross-site scripting", "high", nil, nil)
	e.Content["x-detail"] = map[string]any{"nested": map[string]any{"n": json.Number("7")}}
	e.Extra = map[string]json.RawMessage{"x-team": json.RawMessage(`{"keep":true}`)}
	k.add(e)
	te := k.clientEnv(t)

	rec := records(t, mustRun(t, te, ExitOK, "entry", "get", "reflected-xss", "--emit", "finding").stdout)[0]
	extras, ok := rec["x-extras"].(map[string]any)
	if !ok {
		t.Fatalf("emit has no x-extras: %v", rec)
	}
	if extras["entry"].(map[string]any)["x-team"].(map[string]any)["keep"] != true {
		t.Fatalf("emit top-level extras = %v", extras)
	}
	content := extras["content"].(map[string]any)
	if content["x-detail"].(map[string]any)["nested"].(map[string]any)["n"] != float64(7) {
		t.Fatalf("emit content extras = %v", content)
	}
	if _, ok := rec["x-kb-used"]; ok {
		t.Fatalf("emit leaked the used marker: %v", rec)
	}
}

func addOptionalNoteField(t *testing.T, k *kbServer) {
	t.Helper()
	ctx := context.Background()
	typ, err := k.store.Type(ctx, "note")
	if err != nil {
		t.Fatal(err)
	}
	typ.Fields = append(typ.Fields, domain.Field{Name: "poc", Label: "Proof of concept", Type: domain.FieldMarkdown})
	if _, err := k.store.PutType(ctx, typ, typ.Rev, store.Actor{ID: "test", Name: "test"}); err != nil {
		t.Fatal(err)
	}
}

func TestOptionalFieldUsedState(t *testing.T) {
	k := newKBServer(t)
	addOptionalNoteField(t, k)
	k.add(noteEntry(1, "deploy-notes", "Deploy notes", "Deploy on Fridays."))
	te := k.clientEnv(t)

	fields := records(t, mustRun(t, te, ExitOK, "entry", "fields", "deploy-notes").stdout)
	for _, rec := range fields {
		if rec["name"] == "poc" {
			t.Fatalf("unused optional field shown by default: %v", fields)
		}
	}
	all := records(t, mustRun(t, te, ExitOK, "entry", "fields", "--all", "deploy-notes").stdout)
	seen := map[string]map[string]any{}
	for _, rec := range all {
		seen[rec["name"].(string)] = rec
	}
	if seen["poc"] == nil || seen["poc"]["used"] != false {
		t.Fatalf("--all lacks unused poc: %v", all)
	}

	doc := mustRun(t, te, ExitOK, "render", "deploy-notes").stdout
	if strings.Contains(doc, "Proof of concept") {
		t.Fatalf("unused field rendered:\n%s", doc)
	}

	// The command adds the field to this entry only and marks it used.
	r := mustRun(t, te, ExitOK, "entry", "field", "add", "deploy-notes", "poc", "A proof body.")
	applyChange(t, te, readyChange(t, r.stdout)["id"].(string))
	got := records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]
	used, _ := got["x-kb-used"].([]any)
	if len(used) != 1 || used[0] != "poc" {
		t.Fatalf("used marker = %v", got["x-kb-used"])
	}
	if got["content"].(map[string]any)["poc"] != "A proof body." {
		t.Fatalf("poc value = %v", got["content"])
	}
	doc = mustRun(t, te, ExitOK, "render", "deploy-notes").stdout
	if !strings.Contains(doc, "Proof of concept") || !strings.Contains(doc, "A proof body.") {
		t.Fatalf("used field not rendered:\n%s", doc)
	}

	// A second entry of the type still validates without the optional field,
	// and the type keeps the definition after this entry stops using it.
	r = mustRun(t, te, ExitOK, "entry", "field", "remove", "deploy-notes", "poc")
	applyChange(t, te, readyChange(t, r.stdout)["id"].(string))
	got = records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]
	if got["content"].(map[string]any)["poc"] != nil {
		t.Fatalf("poc survived remove: %v", got["content"])
	}
	if _, ok := got["x-kb-used"]; ok {
		t.Fatalf("empty used marker stored: %v", got["x-kb-used"])
	}
	yaml := mustRun(t, te, ExitOK, "type", "get", "note", "--format", "yaml").stdout
	if !strings.Contains(yaml, "name: poc") {
		t.Fatalf("type lost the unused field definition:\n%s", yaml)
	}

	// entry set marks a field used and entry unset clears both the value and
	// the mark, so an author does not need to remember a second command.
	r = mustRun(t, te, ExitOK, "entry", "set", "deploy-notes", "content.poc", "Again.")
	applyChange(t, te, readyChange(t, r.stdout)["id"].(string))
	got = records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]
	if used, _ := got["x-kb-used"].([]any); len(used) != 1 || used[0] != "poc" {
		t.Fatalf("entry set used marker = %v", got["x-kb-used"])
	}
	r = mustRun(t, te, ExitOK, "entry", "unset", "deploy-notes", "content.poc")
	applyChange(t, te, readyChange(t, r.stdout)["id"].(string))
	got = records(t, mustRun(t, te, ExitOK, "entry", "get", "deploy-notes").stdout)[0]
	if _, ok := got["x-kb-used"]; ok {
		t.Fatalf("entry unset kept the used marker: %v", got["x-kb-used"])
	}

	mustRun(t, te, ExitUsage, "entry", "field", "add", "deploy-notes", "nope", "x")
	mustRun(t, te, ExitUsage, "entry", "field", "add", "deploy-notes", "body", "low")
	mustRun(t, te, ExitUsage, "entry", "field", "add", "deploy-notes", "x-team", "x")
}
