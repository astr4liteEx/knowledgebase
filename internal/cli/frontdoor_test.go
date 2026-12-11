package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	kbrender "github.com/astr4liteEx/knowledgebase/internal/render"
)

func TestTasksIndexCoversMainLocalTasks(t *testing.T) {
	te := newTestEnv(t)
	r := mustRun(t, te, ExitOK, "tasks")
	for _, want := range []string{
		"Find and select", "entry pick", "--multi", "--ids", "search",
		"Add or edit an entry", "entry add",
		"Author a type, key or extras", "type new", "type get", "type set",
		"key new", "key get", "key set", "entry extras", "entry fields",
		"Review and settle a change", "change apply", "change undo",
		"Back up, restore and move data", "backup", "restore", "verify", "export", "import",
		"Inspect the local database", "status",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("tasks lacks %q:\n%s", want, r.stdout)
		}
	}
	if r := mustRun(t, te, ExitOK, "tasks"); r.stderr != "" {
		t.Fatalf("tasks wrote stderr: %q", r.stderr)
	}
	if r := mustRun(t, te, ExitUsage, "tasks", "extra"); r.stdout != "" {
		t.Fatalf("tasks with an argument = %+v", r)
	}
	if r := mustRun(t, te, ExitOK, "--help"); !strings.Contains(r.stdout, "knowledgebase tasks") {
		t.Fatalf("root help does not point at tasks:\n%s", r.stdout)
	}
}

func TestTypeNewIsAParsableStarter(t *testing.T) {
	te := newTestEnv(t)
	r := mustRun(t, te, ExitOK, "type", "new", "web-note", "--title", "Web note")
	typ, err := kbrender.ParseTypeYAML([]byte(r.stdout))
	if err != nil {
		t.Fatalf("type new output does not parse: %v\n%s", err, r.stdout)
	}
	if typ.Name != "web-note" || typ.Title != "Web note" || len(typ.Fields) != 1 || typ.Fields[0].Name != "body" {
		t.Fatalf("starter type = %+v", typ)
	}
	if problems := domain.ValidateType(typ, nil); problems.HasErrors() {
		t.Fatalf("starter type does not validate: %+v", problems)
	}
	if r := mustRun(t, te, ExitUsage, "type", "new", "Not A Slug"); r.stdout != "" {
		t.Fatalf("bad type name = %+v", r)
	}
}

func TestKeyNewIsAParsableStarter(t *testing.T) {
	te := newTestEnv(t)
	r := mustRun(t, te, ExitOK, "key", "new", "nessus.plugin_id", "--title", "Nessus plugin ID")
	var key domain.KeyDef
	if err := json.Unmarshal([]byte(r.stdout), &key); err != nil {
		t.Fatalf("key new output is not a record: %v\n%s", err, r.stdout)
	}
	if key.Name != "nessus.plugin_id" || key.Title != "Nessus plugin ID" || key.Normalize != domain.NormalizeTrim {
		t.Fatalf("starter key = %+v", key)
	}
	if problems := domain.ValidateKeyDef(&key); problems.HasErrors() {
		t.Fatalf("starter key does not validate: %+v", problems)
	}
	if r := mustRun(t, te, ExitUsage, "key", "new", "Not A Key"); r.stdout != "" {
		t.Fatalf("bad key name = %+v", r)
	}
}
