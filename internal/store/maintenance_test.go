package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// withExtraMigration adds a fake migration after the real ones for one test,
// so the pre-migration path runs against a database the real build created.
func withExtraMigration(t *testing.T) int {
	t.Helper()
	files, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{}
	for _, file := range files {
		data, err := migrationsFS.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		fsys[file] = &fstest.MapFile{Data: data}
	}
	next := latestMigration() + 1
	fsys[fmt.Sprintf("migrations/%04d_test.sql", next)] = &fstest.MapFile{Data: []byte("CREATE TABLE migration_probe (x INTEGER);")}
	oldFS, oldVersion := migrations, SchemaVersion
	migrations = fsys
	SchemaVersion = latestMigration()
	t.Cleanup(func() { migrations, SchemaVersion = oldFS, oldVersion })
	return next
}

func TestOpenRunsBeforeMigrateOnExistingDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "knowledgebase.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting(ctx, "backup.dir", "/srv/backups", Actor{ID: "t", Name: "t"}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	next := withExtraMigration(t)

	// NoMigrate refuses a schema that is behind.
	if _, err := OpenWith(path, OpenOptions{NoMigrate: true}); !errors.Is(err, ErrSchemaBehind) {
		t.Fatalf("NoMigrate open = %v, want ErrSchemaBehind", err)
	}
	// A failing pre-migration step refuses the migration.
	_, err = OpenWith(path, OpenOptions{BeforeMigrate: func(context.Context, Migration) error {
		return errors.New("no backup directory")
	}})
	if err == nil || !strings.Contains(err.Error(), "no backup directory") {
		t.Fatalf("failed BeforeMigrate open = %v", err)
	}
	// The read-only open still sees the old schema, so nothing migrated.
	if _, err := OpenReadOnly(path); !errors.Is(err, ErrSchemaBehind) {
		t.Fatalf("read-only open after a refused migration = %v", err)
	}

	dest := filepath.Join(t.TempDir(), "pre.sqlite")
	var seen Migration
	s, err = OpenWith(path, OpenOptions{BeforeMigrate: func(ctx context.Context, m Migration) error {
		seen = m
		value, ok, err := m.Setting(ctx, "backup.dir")
		if err != nil || !ok || value != "/srv/backups" {
			return fmt.Errorf("setting = %q %v %v", value, ok, err)
		}
		return m.Snapshot(ctx, dest)
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if seen.From != next-1 || seen.To != next {
		t.Fatalf("migration = %d to %d, want %d to %d", seen.From, seen.To, next-1, next)
	}
	report, err := CheckFile(ctx, dest)
	if err != nil || !report.OK() || report.Schema != next-1 {
		t.Fatalf("pre-migration copy = %+v %v", report, err)
	}
	if err := s.Health(ctx); err != nil {
		t.Fatalf("health after migration: %v", err)
	}
}

func TestOpenRefusesNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "knowledgebase.sqlite")
	withExtraMigration(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	// Back to the real build: the database is one schema ahead.
	migrations = migrationsFS
	SchemaVersion = latestMigration()
	if _, err := Open(path); !errors.Is(err, ErrSchemaAhead) {
		t.Fatalf("open newer schema = %v", err)
	}
	if _, err := OpenReadOnly(path); !errors.Is(err, ErrSchemaAhead) {
		t.Fatalf("read-only open newer schema = %v", err)
	}
}

func TestOpenReadOnly(t *testing.T) {
	ctx := context.Background()
	s := seedStore(t)
	entry := testEntry("kb_01jd0000000000000000000001", "read-only-entry", "Read-only entry")
	if _, err := s.Apply(ctx, testChange("chg_01jd0000000000000000000001", addOp(entry)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	ro, err := OpenReadOnly(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if !ro.ReadOnly() {
		t.Fatal("ReadOnly() = false")
	}
	if got, err := ro.Entry(ctx, entry.ID); err != nil || got.Slug != "read-only-entry" {
		t.Fatalf("read-only entry = %v %v", got, err)
	}
	if err := ro.SetSetting(ctx, "backup.keep", "3", Actor{ID: "t", Name: "t"}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("write on read-only store = %v", err)
	}
	dest := filepath.Join(t.TempDir(), "copy.sqlite")
	if err := ro.VacuumInto(ctx, dest); err != nil {
		t.Fatalf("vacuum from read-only store: %v", err)
	}
	report, err := CheckFile(ctx, dest)
	if err != nil || !report.OK() || report.Counts.Entries != 1 {
		t.Fatalf("copy = %+v %v", report, err)
	}
	if _, err := OpenReadOnly(filepath.Join(t.TempDir(), "missing.sqlite")); err == nil {
		t.Fatal("read-only open of a missing file succeeded")
	}
}

func TestCheckFileFindsDamage(t *testing.T) {
	ctx := context.Background()
	s := seedStore(t)
	dir := t.TempDir()
	good := filepath.Join(dir, "good.sqlite")
	if err := s.VacuumInto(ctx, good); err != nil {
		t.Fatal(err)
	}
	if problems, err := s.IntegrityCheck(ctx); err != nil || problems != nil {
		t.Fatalf("live integrity = %v %v", problems, err)
	}
	report, err := CheckFile(ctx, good)
	if err != nil || !report.OK() || report.Counts.Types == 0 || report.Schema != SchemaVersion {
		t.Fatalf("good report = %+v %v", report, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("CheckFile left files beside the copy: %v", entries)
	}

	data, err := os.ReadFile(good)
	if err != nil {
		t.Fatal(err)
	}
	for i := 4096; i < 4096+800 && i < len(data); i++ {
		data[i] = 0xAB
	}
	bad := filepath.Join(dir, "bad.sqlite")
	if err := os.WriteFile(bad, data, 0o600); err != nil {
		t.Fatal(err)
	}
	report, err = CheckFile(ctx, bad)
	if err == nil && report.OK() {
		t.Fatal("damaged file passed the integrity check")
	}

	junk := filepath.Join(dir, "junk.sqlite")
	if err := os.WriteFile(junk, []byte(strings.Repeat("not a database ", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckFile(ctx, junk); err == nil {
		t.Fatal("junk file accepted")
	}
}

func TestUpdateSettingsAuditsBeforeAndAfter(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	actor := Actor{ID: "tok_admin", Name: "admin"}
	keep := "3"
	if err := s.UpdateSettings(ctx, map[string]*string{"backup.keep": &keep}, actor); err != nil {
		t.Fatal(err)
	}
	// The same value again changes nothing and is not audited.
	if err := s.UpdateSettings(ctx, map[string]*string{"backup.keep": &keep}, actor); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateSettings(ctx, map[string]*string{"backup.keep": nil}, actor); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Setting(ctx, "backup.keep"); ok {
		t.Fatal("reset left the setting stored")
	}
	audit, err := s.AuditList(ctx, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, row := range audit {
		if strings.HasPrefix(row.Action, "setting.") {
			got = append(got, row.Action+" "+row.Detail)
		}
	}
	want := []string{
		`setting.reset {"after":null,"before":"3"}`,
		`setting.set {"after":"3","before":null}`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("audit =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

type recordSink struct {
	cursor  int64
	counts  domain.ExportCounts
	records []string
}

func (r *recordSink) Begin(cursor int64, counts domain.ExportCounts) error {
	r.cursor, r.counts = cursor, counts
	return nil
}
func (r *recordSink) Type(t *domain.Type) error {
	r.records = append(r.records, "type "+t.Name)
	return nil
}
func (r *recordSink) Key(k *domain.KeyDef) error {
	r.records = append(r.records, "key "+k.Name)
	return nil
}
func (r *recordSink) Entry(e *domain.Entry) error {
	r.records = append(r.records, "entry "+e.Type+" "+e.Slug)
	return nil
}

func TestExportOrderAndTombstones(t *testing.T) {
	ctx := context.Background()
	s := seedStore(t)
	b := testEntry("kb_01jd0000000000000000000002", "b-entry", "B")
	a := testEntry("kb_01jd0000000000000000000003", "a-entry", "A")
	gone := testEntry("kb_01jd0000000000000000000004", "gone-entry", "Gone")
	if _, err := s.Apply(ctx, testChange("chg_01jd0000000000000000000002", addOp(b), addOp(a), addOp(gone)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	current, err := s.Entry(ctx, gone.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, testChange("chg_01jd0000000000000000000003", removeOp(current)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	sink := &recordSink{}
	if err := s.Export(ctx, sink); err != nil {
		t.Fatal(err)
	}
	if sink.counts.Entries != 2 {
		t.Fatalf("counts = %+v", sink.counts)
	}
	entries := []string{}
	for _, r := range sink.records {
		if strings.HasPrefix(r, "entry ") {
			entries = append(entries, r)
		}
	}
	if strings.Join(entries, ",") != "entry report-finding a-entry,entry report-finding b-entry" {
		t.Fatalf("entries = %v", entries)
	}
	if !strings.HasPrefix(sink.records[0], "type ") {
		t.Fatalf("first record = %s", sink.records[0])
	}
	cursor, _ := s.Cursor(ctx)
	if sink.cursor != cursor {
		t.Fatalf("cursor = %d, want %d", sink.cursor, cursor)
	}
}

var importActor = Actor{ID: "tok_admin", Name: "admin"}

func TestImportConflictsAreRefused(t *testing.T) {
	ctx := context.Background()
	s := seedStore(t)
	existing := testEntry("kb_01jd0000000000000000000005", "taken-slug", "Existing")
	if _, err := s.Apply(ctx, testChange("chg_01jd0000000000000000000005", addOp(existing)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	typ, err := s.Type(ctx, "note")
	if err != nil {
		t.Fatal(err)
	}
	changed := *typ
	changed.Title = "A different note"
	bundle := &ImportBundle{
		Path:  "export.jsonl",
		Types: []*domain.Type{&changed},
		Entries: []*domain.Entry{
			testEntry("kb_01jd0000000000000000000005", "other-slug", "Same ID"),
			testEntry("kb_01jd0000000000000000000006", "taken-slug", "Same slug"),
		},
		Lines: map[string]int{"type:note": 2, "kb_01jd0000000000000000000005": 3, "kb_01jd0000000000000000000006": 4},
	}
	before, _ := s.Counts(ctx)
	result, err := s.Import(ctx, bundle, ImportOptions{Actor: importActor})
	if err != nil {
		t.Fatal(err)
	}
	if result.Applied || !result.Problems.HasErrors() {
		t.Fatalf("conflicting import = %+v", result)
	}
	rules := map[string]int{}
	for _, prob := range result.Problems {
		rules[prob.Rule]++
		if prob.Path != "export.jsonl" || prob.Line == 0 {
			t.Errorf("problem without a source line: %+v", prob)
		}
	}
	if rules[domain.RuleExists] != 2 || rules[domain.RuleSlug] != 1 {
		t.Fatalf("problems = %+v", result.Problems)
	}
	after, _ := s.Counts(ctx)
	if before != after {
		t.Fatalf("refused import changed the store: %+v -> %+v", before, after)
	}
}

func TestImportDryRunWritesNothing(t *testing.T) {
	ctx := context.Background()
	s := seedStore(t)
	before, _ := s.Counts(ctx)
	bundle := &ImportBundle{Entries: []*domain.Entry{testEntry("kb_01jd0000000000000000000007", "dry-run", "Dry run")}}
	result, err := s.Import(ctx, bundle, ImportOptions{Actor: importActor, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Problems.HasErrors() || result.Applied || result.EntriesCreated != 1 || result.ChangeCount != 1 {
		t.Fatalf("dry run = %+v", result)
	}
	after, _ := s.Counts(ctx)
	if before != after {
		t.Fatalf("dry run changed the store: %+v -> %+v", before, after)
	}
}

func TestChunkEntriesRespectsChangeLimits(t *testing.T) {
	entries := make([]*domain.Entry, 1203)
	for i := range entries {
		entries[i] = testEntry(fmt.Sprintf("kb_01jd%022d", i), fmt.Sprintf("entry-%04d", i), "Entry")
	}
	var sizes []int
	for _, chunk := range chunkEntries(entries) {
		sizes = append(sizes, len(chunk))
	}
	if fmt.Sprint(sizes) != "[500 500 203]" {
		t.Fatalf("chunk sizes = %v", sizes)
	}
	big := make([]*domain.Entry, 40)
	for i := range big {
		big[i] = testEntry(fmt.Sprintf("kb_01jd%022d", i), fmt.Sprintf("big-%04d", i), "Big")
		big[i].Content["description"] = strings.Repeat("x", 300*1024)
	}
	for _, chunk := range chunkEntries(big) {
		change := testChange("chg_01jd0000000000000000000099")
		for _, entry := range chunk {
			change.Ops = append(change.Ops, addOp(entry))
		}
		if size, _ := domain.ChangeBodySize(change); size > domain.MaxChangeBytes {
			t.Fatalf("chunk of %d entries is %d bytes", len(chunk), size)
		}
	}
}

func TestImportChunksAndLinksAcrossChanges(t *testing.T) {
	ctx := context.Background()
	src := seedStore(t)
	dst := testStore(t)
	old := importChunkOps
	importChunkOps = 10
	t.Cleanup(func() { importChunkOps = old })
	const n = 23
	entries := make([]*domain.Entry, n)
	for i := range entries {
		id := fmt.Sprintf("kb_01jd%022d", i)
		entries[i] = testEntry(id, fmt.Sprintf("entry-%04d", i), fmt.Sprintf("Entry %d", i))
		entries[i].Keys = map[string][]string{"nessus.plugin_id": {fmt.Sprint(10000 + i)}}
		entries[i].CreatedAt = "2026-01-02T03:04:05Z"
		entries[i].UpdatedAt = "2026-02-03T04:05:06Z"
	}
	// A cycle across the first and last chunk, and a chain across the
	// middle, so links need entries from other changes.
	entries[0].Links = []domain.Link{{Relation: "related", Target: entries[n-1].ID}}
	entries[n-1].Links = []domain.Link{{Relation: "related", Target: entries[0].ID}}
	entries[12].Links = []domain.Link{{Relation: "related", Target: entries[1].ID}}

	types, _ := src.Types(ctx)
	keys, _ := src.Keys(ctx)
	bundle := &ImportBundle{Types: types, Keys: keys, Entries: entries}
	result, err := dst.Import(ctx, bundle, ImportOptions{Actor: importActor, Now: storeFixed, Message: "Import test"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Applied || result.Problems.HasErrors() {
		t.Fatalf("import = %+v", result.Problems)
	}
	if result.ChangeCount != 3 || len(result.Changes) != 3 || result.EntriesCreated != n {
		t.Fatalf("changes = %d %v entries %d", result.ChangeCount, result.Changes, result.EntriesCreated)
	}
	counts, _ := dst.Counts(ctx)
	if counts.Entries != n || counts.Types != len(types) || counts.Keys != len(keys) {
		t.Fatalf("counts = %+v", counts)
	}
	first, err := dst.Entry(ctx, entries[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if first.CreatedAt != "2026-01-02T03:04:05Z" || first.UpdatedAt != "2026-02-03T04:05:06Z" {
		t.Fatalf("timestamps not kept: %s %s", first.CreatedAt, first.UpdatedAt)
	}
	incoming, err := dst.IncomingLinks(ctx, entries[0].ID)
	if err != nil || len(incoming) != 1 || incoming[0].FromID != entries[n-1].ID {
		t.Fatalf("incoming = %+v %v", incoming, err)
	}
	for _, id := range result.Changes {
		change, err := dst.Change(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if change.Status != domain.ChangeApplied || change.Reviewer != nil || len(change.Ops) > importChunkOps {
			t.Fatalf("change %s = %s, %d ops", id, change.Status, len(change.Ops))
		}
		if _, ok := change.Extra[ImportMember]; !ok {
			t.Fatalf("change %s has no %s member", id, ImportMember)
		}
	}
	// Types keep their timestamps, so their revisions match the source.
	for _, typ := range types {
		got, err := dst.Type(ctx, typ.Name)
		if err != nil || got.Rev != typ.Rev {
			t.Fatalf("type %s rev = %v, want %s (%v)", typ.Name, got, typ.Rev, err)
		}
	}
	audit, _ := dst.AuditList(ctx, 1, 0)
	if len(audit) != 1 || audit[0].Action != "import.apply" || audit[0].Target != result.ImportID {
		t.Fatalf("last audit = %+v", audit)
	}
	// Importing the same bundle again conflicts on every entry.
	again, err := dst.Import(ctx, bundle, ImportOptions{Actor: importActor})
	if err != nil {
		t.Fatal(err)
	}
	if again.Applied || len(again.Problems.ByRule(domain.RuleExists)) != n {
		t.Fatalf("second import = applied %v, %d problems", again.Applied, len(again.Problems))
	}
	if len(again.TypesUnchanged) != len(types) || len(again.KeysUnchanged) != len(keys) {
		t.Fatalf("unchanged definitions = %v %v", again.TypesUnchanged, again.KeysUnchanged)
	}
}

func TestImportStructuralProblemsRefuseEverything(t *testing.T) {
	ctx := context.Background()
	s := seedStore(t)
	good := testEntry("kb_01jd0000000000000000000010", "good-entry", "Good")
	bad := testEntry("kb_01jd0000000000000000000011", "bad-entry", "Bad")
	delete(bad.Content, "severity")
	bad.Links = []domain.Link{{Relation: "related", Target: "kb_01jd0000000000000000000099"}}
	before, _ := s.Counts(ctx)
	result, err := s.Import(ctx, &ImportBundle{Entries: []*domain.Entry{good, bad}}, ImportOptions{Actor: importActor, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if result.Applied || !result.Problems.HasErrors() {
		t.Fatalf("invalid import = %+v", result)
	}
	if len(result.Problems.ByRule(domain.RuleLink)) == 0 {
		t.Fatalf("no link problem: %+v", result.Problems)
	}
	after, _ := s.Counts(ctx)
	if before != after {
		t.Fatal("refused import wrote")
	}
}

// A relative path, such as the default data_dir ./data, must open: SQLite
// reads file://data/... as a URI authority, so the store makes it absolute.
func TestRelativePaths(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := context.Background()
	s, err := Open(filepath.Join("data", "knowledgebase.sqlite"))
	if err != nil {
		t.Fatalf("open relative = %v", err)
	}
	defer s.Close()
	if err := s.VacuumInto(ctx, "copy.sqlite"); err != nil {
		t.Fatal(err)
	}
	if report, err := CheckFile(ctx, "copy.sqlite"); err != nil || !report.OK() {
		t.Fatalf("check relative = %+v %v", report, err)
	}
	ro, err := OpenReadOnly(filepath.Join("data", "knowledgebase.sqlite"))
	if err != nil {
		t.Fatalf("read-only relative = %v", err)
	}
	ro.Close()
}
