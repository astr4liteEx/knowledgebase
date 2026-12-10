package change_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func goldenDiff(t *testing.T) []byte {
	t.Helper()
	before := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "test-note", "Old title", []string{"web"})
	after := *before
	after.Title = "New title"
	after.Summary = "A summary."
	after.Tags = []string{"web", "xss"}
	after.Content = map[string]any{"body": "Changed body."}
	c := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		Ops: []domain.Op{{Op: domain.OpSet, EntryID: before.ID, Before: before, After: &after}},
	}
	data, err := json.MarshalIndent(change.BuildDiff(c), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(data, '\n')
}

func TestDiffGolden(t *testing.T) {
	got := goldenDiff(t)
	path := filepath.Join("testdata", "golden", "diff.json")
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("diff mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestUpdateDiffGolden(t *testing.T) {
	if os.Getenv("UPDATE_GOLDEN") == "" {
		t.Skip("set UPDATE_GOLDEN=1 to rewrite internal/change/testdata/golden")
	}
	if err := os.MkdirAll(filepath.Join("testdata", "golden"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("testdata", "golden", "diff.json"), goldenDiff(t), 0o644); err != nil {
		t.Fatal(err)
	}
}
