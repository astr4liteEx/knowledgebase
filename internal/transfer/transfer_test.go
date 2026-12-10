package transfer

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/seedstore"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

var fixed = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func newStore(t *testing.T, seeded bool) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	st.WithClock(func() time.Time { return fixed })
	t.Cleanup(func() { st.Close() })
	if seeded {
		if err := seedstore.Ensure(context.Background(), st, store.Actor{ID: "seed", Name: "seed"}); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

// populate adds invented entries with links, keys and tags through changes.
func populate(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	finding := func(i int) *domain.Entry {
		return &domain.Entry{
			Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
			ID: fmt.Sprintf("kb_01jd%022d", i), Type: "report-finding",
			Slug: fmt.Sprintf("finding-%02d", i), Title: fmt.Sprintf("Invented finding %d", i),
			Summary: "An invented finding for the export tests.",
			Content: map[string]any{"severity": "medium", "description": "Description of app.example.test.", "remediation": "Fix it."},
			Tags:    []string{"web", fmt.Sprintf("group-%d", i%3)},
			Keys:    map[string][]string{"nessus.plugin_id": {fmt.Sprint(90000 + i)}},
		}
	}
	var ops []domain.Op
	for i := 0; i < 6; i++ {
		entry := finding(i)
		if i > 0 {
			entry.Links = []domain.Link{{Relation: "related", Target: fmt.Sprintf("kb_01jd%022d", i-1)}}
		}
		ops = append(ops, domain.Op{Op: domain.OpAdd, EntryID: entry.ID, After: entry})
	}
	change := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: "chg_01jd0000000000000000000001", Author: domain.Author{ID: "tok_t", Name: "t"},
		Message: "Add invented findings", Status: domain.ChangePending, Ops: ops,
	}
	if _, err := st.Apply(ctx, change, store.ApplyOptions{Now: fixed}); err != nil {
		t.Fatal(err)
	}
}

func TestExportImportRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := newStore(t, true)
	populate(t, src)
	var first bytes.Buffer
	header, err := Export(ctx, src, &first, fixed, "0.0.0-dev")
	if err != nil {
		t.Fatal(err)
	}
	if header.Counts.Entries != 6 || header.Counts.Types == 0 {
		t.Fatalf("header = %+v", header)
	}
	if strings.Contains(first.String(), "tok_") || strings.Contains(first.String(), "audit") {
		t.Fatal("export carries tokens or audit")
	}
	var again bytes.Buffer
	if _, err := Export(ctx, src, &again, fixed, "0.0.0-dev"); err != nil {
		t.Fatal(err)
	}
	if first.String() != again.String() {
		t.Fatal("export is not deterministic")
	}

	bundle, read, problems, err := Read(bytes.NewReader(first.Bytes()), "export.jsonl")
	if err != nil || problems.HasErrors() || read == nil {
		t.Fatalf("read = %v %v", problems, err)
	}
	// An empty data directory: no seeds, so every type and key is new.
	dst := newStore(t, false)
	result, err := dst.Import(ctx, bundle, store.ImportOptions{Actor: store.Actor{ID: "cli", Name: "knowledgebase-server import"}, Now: fixed.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Applied || result.Problems.HasErrors() {
		t.Fatalf("import = %+v", result.Problems)
	}
	var round bytes.Buffer
	if _, err := Export(ctx, dst, &round, fixed, "0.0.0-dev"); err != nil {
		t.Fatal(err)
	}
	// The cursor differs (the import allocated its own sequences); every
	// record after the header is byte-identical, revisions included.
	firstLines := strings.SplitN(first.String(), "\n", 2)
	roundLines := strings.SplitN(round.String(), "\n", 2)
	if firstLines[1] != roundLines[1] {
		t.Fatalf("records differ after the round trip:\n%s\n---\n%s", firstLines[1], roundLines[1])
	}
	incoming, err := dst.IncomingLinks(ctx, "kb_01jd0000000000000000000000")
	if err != nil || len(incoming) != 1 {
		t.Fatalf("links after import = %+v %v", incoming, err)
	}

	// Into a seeded server: unchanged seed types are skipped, not conflicts.
	seeded := newStore(t, true)
	result, err = seeded.Import(ctx, bundle, store.ImportOptions{Actor: store.Actor{ID: "cli", Name: "knowledgebase-server import"}, DryRun: true})
	if err != nil || result.Problems.HasErrors() || len(result.TypesUnchanged) != header.Counts.Types {
		t.Fatalf("dry run into a seeded server = %+v %v", result, err)
	}
}

func TestReadReportsBadLines(t *testing.T) {
	header := `{"kind":"kb-export","schema_version":1,"format":"kb-export","exported_at":"2026-11-29T12:00:00Z","server":{"name":"knowledgebase","version":"0.0.0-dev"},"api":1,"cursor":1,"counts":{"types":0,"keys":0,"entries":2}}`
	input := strings.Join([]string{
		header,
		"",
		`not json`,
		`{"kind":"finding","title":"x"}`,
		`{"kind":"kb-entry","schema_version":9,"id":"kb_01jd0000000000000000000001"}`,
		`{"kind":"kb-export","schema_version":1}`,
		"\r",
	}, "\n")
	_, h, problems, err := Read(strings.NewReader(input), "in.jsonl")
	if err != nil || h == nil {
		t.Fatal(err)
	}
	lines := map[int]bool{}
	for _, prob := range problems {
		lines[prob.Line] = true
		if prob.Path != "in.jsonl" {
			t.Fatalf("problem path = %q", prob.Path)
		}
	}
	for _, line := range []int{3, 4, 5, 6} {
		if !lines[line] {
			t.Errorf("no problem on line %d: %+v", line, problems)
		}
	}
	if !strings.Contains(problems[len(problems)-1].Message, "incomplete") {
		t.Errorf("no count problem: %+v", problems)
	}

	_, h, problems, _ = Read(strings.NewReader(`{"kind":"kb-entry","schema_version":1}`+"\n"), "-")
	if h != nil || len(problems) != 1 || !strings.Contains(problems[0].Message, "kb-export header") {
		t.Fatalf("missing header = %+v", problems)
	}
	_, _, problems, _ = Read(strings.NewReader(""), "-")
	if len(problems) != 1 || !strings.Contains(problems[0].Message, "empty") {
		t.Fatalf("empty stream = %+v", problems)
	}
}

func TestReadLongLine(t *testing.T) {
	header := `{"kind":"kb-export","schema_version":1,"format":"kb-export","exported_at":"2026-11-29T12:00:00Z","server":{"name":"knowledgebase","version":"0.0.0-dev"},"api":1,"cursor":1,"counts":{"types":0,"keys":0,"entries":0}}`
	long := `{"kind":"kb-key","pad":"` + strings.Repeat("x", MaxLine) + `"}`
	_, _, problems, err := Read(strings.NewReader(header+"\n"+long+"\n"), "-")
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 || problems[0].Rule != domain.RuleLimit || problems[0].Line != 2 {
		t.Fatalf("problems = %+v", problems)
	}
}

func TestExportGolden(t *testing.T) {
	ctx := context.Background()
	src := newStore(t, true)
	populate(t, src)
	var buf bytes.Buffer
	if _, err := Export(ctx, src, &buf, fixed, "0.0.0-dev"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "golden", "export.jsonl")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with UPDATE_GOLDEN=1)", err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("export differs from %s; rerun with UPDATE_GOLDEN=1 and review the diff", path)
	}
}
