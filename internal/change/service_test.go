package change_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/seedstore"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

var changeClock = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func testService(t *testing.T) (*change.Service, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	st.WithClock(func() time.Time { return changeClock })
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := seedstore.Ensure(ctx, st, store.Actor{ID: "test", Name: "test"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, "checks.global_set", "none", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	service := change.NewService(st, check.NewRunner(st, nil)).WithClock(func() time.Time { return changeClock })
	return service, st
}

func noteEntry(id, slug, title string, tags []string) *domain.Entry {
	return &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: id, Type: "note", Slug: slug, Title: title,
		Content: map[string]any{"body": "Body."}, Tags: tags,
	}
}

func addChange(id string, entry *domain.Entry) change.CreateRequest {
	return change.CreateRequest{
		ID: id, Message: "add " + entry.Slug,
		Ops: []change.InputOp{{Op: domain.OpAdd, EntryID: entry.ID, Entry: entry}},
	}
}

func process(t *testing.T, service *change.Service, id string) *domain.Change {
	t.Helper()
	// Check stores a failed or stale result as well as a pass; the caller
	// asserts the resulting status.
	_, _ = service.Check(context.Background(), id)
	c, err := service.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCreateCheckApply(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "test-note", "Test note", []string{"web"})
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), domain.Author{ID: "tok_client", Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	if created.Status != domain.ChangeStaged {
		t.Fatalf("created status = %s", created.Status)
	}
	checked := process(t, service, created.ID)
	if checked.Status != domain.ChangeStaged {
		t.Fatalf("checked status = %s: %#v", checked.Status, checked.Checks)
	}
	applied, err := service.Apply(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Status != domain.ChangeApplied {
		t.Fatalf("approved status = %s", applied.Status)
	}
	if again, err := service.Apply(ctx, created.ID); err != nil || again.Status != domain.ChangeApplied {
		t.Fatalf("idempotent apply = %v, %v", again, err)
	}
	stored, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Title != entry.Title {
		t.Fatalf("stored title = %q", stored.Title)
	}
}

func TestCreateIsIdempotent(t *testing.T) {
	service, _ := testService(t)
	ctx := context.Background()
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "test-note", "Test note", nil)
	req := addChange("chg_01arz3ndektsv4rrffq69g5fav", entry)
	first, err := service.Create(ctx, req, domain.Author{ID: "tok_client", Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Create(ctx, req, domain.Author{ID: "tok_client", Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Fatalf("ids = %s %s", first.ID, second.ID)
	}
	if _, err := service.Create(ctx, req, domain.Author{ID: "tok_other", Name: "other"}); !errors.Is(err, store.ErrExists) {
		t.Fatalf("different author error = %v", err)
	}
}

func TestStaleAtCreate(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "test-note", "Test note", nil)
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), domain.Author{ID: "tok_client", Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	if _, err := service.Apply(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	stored, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	after := *stored
	after.Title = "Changed"
	after.Rev = stored.Rev
	req := change.CreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5faw", Message: "stale",
		Ops: []change.InputOp{{Op: domain.OpSet, EntryID: entry.ID, BaseRev: "sha256:bad", Entry: &after}},
	}
	if _, err := service.Create(ctx, req, domain.Author{ID: "tok_client", Name: "client"}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("stale create error = %v", err)
	}
	if _, err := service.Get(ctx, req.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stale change stored: %v", err)
	}
}

func TestRevertSet(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "test-note", "Original", nil)
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), domain.Author{ID: "tok_client", Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	if _, err := service.Apply(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	first, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	after := *first
	after.Title = "Revised"
	after.Rev = first.Rev
	set := change.CreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5faw", Message: "revise",
		Ops: []change.InputOp{{Op: domain.OpSet, EntryID: entry.ID, BaseRev: first.Rev, Entry: &after}},
	}
	created, err = service.Create(ctx, set, domain.Author{ID: "tok_client", Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	if _, err := service.Apply(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	revert, err := service.Revert(ctx, entry.ID, first.Rev, "revert title", domain.Author{ID: "tok_admin", Name: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, revert.ID)
	if _, err := service.Apply(ctx, revert.ID); err != nil {
		t.Fatal(err)
	}
	got, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Original" {
		t.Fatalf("revert title = %q", got.Title)
	}
}

func TestDiff(t *testing.T) {
	before := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "test-note", "Old", []string{"web"})
	before.Extra = map[string]json.RawMessage{"x-team": json.RawMessage(`{"keep":true}`)}
	after := *before
	after.Title = "New"
	after.Tags = []string{"web", "xss"}
	after.Content = map[string]any{"body": "Changed."}
	after.Extra = map[string]json.RawMessage{"x-team": json.RawMessage(`{"keep":false}`)}
	c := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		Ops: []domain.Op{{Op: domain.OpSet, EntryID: before.ID, Before: before, After: &after}},
	}
	diff := change.BuildDiff(c)
	if len(diff.Ops) != 1 || len(diff.Ops[0].Fields) == 0 {
		t.Fatalf("diff = %#v", diff)
	}
	if !strings.Contains(diff.Text, "-title") || !strings.Contains(diff.Text, "+title") {
		t.Fatalf("text diff = %q", diff.Text)
	}
	found := false
	for _, field := range diff.Ops[0].Fields {
		if field.Name == "x-team" {
			found = true
			if field.Before.(map[string]any)["keep"] != true || field.After.(map[string]any)["keep"] != false {
				t.Fatalf("top-level extra diff = %#v", field)
			}
		}
	}
	if !found {
		t.Fatalf("diff hides top-level extras: %#v", diff.Ops[0].Fields)
	}
}

func TestRemoveReferencedAndCleanup(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	author := domain.Author{ID: "tok_client", Name: "client"}
	a := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "first-note", "First", nil)
	first, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", a), author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, first.ID)
	if _, err := service.Apply(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	b := noteEntry("kb_01arz3ndektsv4rrffq69g5faw", "second-note", "Second", nil)
	b.Links = []domain.Link{{Relation: "related", Target: a.ID}}
	second, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5faw", b), author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, second.ID)
	if _, err := service.Apply(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	storedA, err := st.Entry(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	remove := change.CreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5fax", Message: "remove referenced",
		Ops: []change.InputOp{{Op: domain.OpRemove, EntryID: a.ID, BaseRev: storedA.Rev}},
	}
	if _, err := service.Create(ctx, remove, author); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("referenced removal error = %v", err)
	}
	storedB, err := st.Entry(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	afterB := *storedB
	afterB.Links = nil
	afterB.Rev = storedB.Rev
	cleanup := change.CreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5faz", Message: "cleanup and remove",
		Ops: []change.InputOp{
			{Op: domain.OpSet, EntryID: b.ID, BaseRev: storedB.Rev, Entry: &afterB},
			{Op: domain.OpRemove, EntryID: a.ID, BaseRev: storedA.Rev},
		},
	}
	created, err := service.Create(ctx, cleanup, author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	if _, err := service.Apply(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Entry(ctx, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("removed entry exists: %v", err)
	}
	gotB, err := st.Entry(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotB.Links) != 0 {
		t.Fatalf("cleanup left links: %#v", gotB.Links)
	}
}

func TestRevertRemove(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	author := domain.Author{ID: "tok_client", Name: "client"}
	admin := domain.Author{ID: "tok_admin", Name: "admin"}
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "revert-remove", "Original", []string{"web"})
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	if _, err := service.Apply(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	first, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	remove := change.CreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5faw", Message: "remove",
		Ops: []change.InputOp{{Op: domain.OpRemove, EntryID: entry.ID, BaseRev: first.Rev}},
	}
	removed, err := service.Create(ctx, remove, author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, removed.ID)
	if _, err := service.Apply(ctx, removed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Entry(ctx, entry.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("entry not removed: %v", err)
	}
	revert, err := service.Revert(ctx, entry.ID, first.Rev, "restore", admin)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, revert.ID)
	if _, err := service.Apply(ctx, revert.ID); err != nil {
		t.Fatal(err)
	}
	got, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatalf("revert did not restore entry: %v", err)
	}
	if got.Title != "Original" {
		t.Fatalf("restored title = %q", got.Title)
	}
}

func TestRevertRevisions(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	author := domain.Author{ID: "tok_client", Name: "client"}
	admin := domain.Author{ID: "tok_admin", Name: "admin"}
	first := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "first-revert", "First", nil)
	second := noteEntry("kb_01arz3ndektsv4rrffq69g5faw", "second-revert", "Second", nil)
	for i, entry := range []*domain.Entry{first, second} {
		id := []string{"chg_01arz3ndektsv4rrffq69g5fav", "chg_01arz3ndektsv4rrffq69g5faw"}[i]
		created, err := service.Create(ctx, addChange(id, entry), author)
		if err != nil {
			t.Fatal(err)
		}
		process(t, service, created.ID)
		if _, err := service.Apply(ctx, created.ID); err != nil {
			t.Fatal(err)
		}
	}
	storedFirst, err := st.Entry(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	storedSecond, err := st.Entry(ctx, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	revFirst, revSecond := storedFirst.Rev, storedSecond.Rev
	afterFirst, afterSecond := *storedFirst, *storedSecond
	afterFirst.Title = "First revised"
	afterSecond.Title = "Second revised"
	afterFirst.Rev, afterSecond.Rev = revFirst, revSecond
	edit := change.CreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5fax", Message: "revise both",
		Ops: []change.InputOp{
			{Op: domain.OpSet, EntryID: first.ID, BaseRev: revFirst, Entry: &afterFirst},
			{Op: domain.OpSet, EntryID: second.ID, BaseRev: revSecond, Entry: &afterSecond},
		},
	}
	created, err := service.Create(ctx, edit, author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	if _, err := service.Apply(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	revert, err := service.RevertRevisions(ctx, []change.RevertRevision{
		{EntryID: first.ID, Rev: revFirst},
		{EntryID: second.ID, Rev: revSecond},
	}, "", admin)
	if err != nil {
		t.Fatal(err)
	}
	if len(revert.Ops) != 2 {
		t.Fatalf("revert ops = %d", len(revert.Ops))
	}
	process(t, service, revert.ID)
	if _, err := service.Apply(ctx, revert.ID); err != nil {
		t.Fatal(err)
	}
	gotFirst, err := st.Entry(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	gotSecond, err := st.Entry(ctx, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotFirst.Title != "First" || gotSecond.Title != "Second" {
		t.Fatalf("reverted titles = %q, %q", gotFirst.Title, gotSecond.Title)
	}
}

func TestProcessMarksStale(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	author := domain.Author{ID: "tok_client", Name: "client"}
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "stale-process", "Original", []string{"web"})
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	if _, err := service.Apply(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	stored, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	older, newer := *stored, *stored
	older.Title, older.Rev = "Older edit", stored.Rev
	newer.Title, newer.Rev = "Newer edit", stored.Rev
	first, err := service.Create(ctx, change.CreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5faw", Message: "older",
		Ops: []change.InputOp{{Op: domain.OpSet, EntryID: entry.ID, BaseRev: stored.Rev, Entry: &older}},
	}, author)
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Create(ctx, change.CreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5fax", Message: "newer",
		Ops: []change.InputOp{{Op: domain.OpSet, EntryID: entry.ID, BaseRev: stored.Rev, Entry: &newer}},
	}, author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, second.ID)
	if _, err := service.Apply(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	process(t, service, first.ID)
	got, err := service.Get(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.ChangeStale {
		t.Fatalf("stale process status = %s", got.Status)
	}
	live, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if live.Title != "Newer edit" {
		t.Fatalf("stale process wrote %q", live.Title)
	}
}

func TestProcessRejectsStructuralDrift(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	author := domain.Author{ID: "tok_client", Name: "client"}
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "drift-note", "Drift note", []string{"web"})
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), author)
	if err != nil {
		t.Fatal(err)
	}
	typ, err := st.Type(ctx, "note")
	if err != nil {
		t.Fatal(err)
	}
	typ.Fields = append(typ.Fields, domain.Field{Name: "extra", Type: domain.FieldText, Required: true})
	if _, err := st.PutType(ctx, typ, typ.Rev, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	got, err := service.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.ChangeFailed {
		t.Fatalf("drift status = %s", got.Status)
	}
	if len(got.Checks) != 1 || got.Checks[0].Name != "structure" || got.Checks[0].Status != domain.CheckFailed {
		t.Fatalf("drift checks = %#v", got.Checks)
	}
	if _, err := st.Entry(ctx, entry.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("structural drift published: %v", err)
	}
}

func TestLineDiff(t *testing.T) {
	render := func(lines []change.DiffLine) string {
		var b strings.Builder
		for _, line := range lines {
			b.WriteString(line.Kind + line.Text + "\n")
		}
		return b.String()
	}
	got := render(change.LineDiff("a\nb\nc\nd\n", "a\nB\nc\nd\ne\n"))
	want := " a\n-b\n+B\n c\n d\n+e\n"
	if got != want {
		t.Fatalf("line diff:\n%s\nwant:\n%s", got, want)
	}
	if got := render(change.LineDiff("", "only\n")); got != "+only\n" {
		t.Fatalf("add-only diff = %q", got)
	}
	if got := render(change.LineDiff("same", "same")); got != " same\n" {
		t.Fatalf("equal diff = %q", got)
	}
	added := change.DiffEntries(nil, noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "n", "Title", []string{"web"}))
	names := map[string]bool{}
	for _, field := range added {
		names[field.Name] = true
	}
	if !names["title"] || !names["tags"] || !names["content.body"] {
		t.Fatalf("add diff fields = %#v", added)
	}
}

func TestCheckFailureBlocksApply(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	policy := &domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
		Name: "blocked-note", Title: "Blocked note",
		Fields: []domain.Field{{Name: "body", Type: domain.FieldText, Required: true}},
		Checks: domain.CheckBinding{Set: "fail"},
	}
	if _, err := st.PutType(ctx, policy, "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := check.SaveSet(ctx, st, check.Set{Name: "fail", Stages: [][]string{{"required-tags"}}}, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "blocked-note", "Blocked note", nil)
	entry.Type = "blocked-note"
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), domain.Author{ID: "local", Name: "local"})
	if err != nil {
		t.Fatal(err)
	}
	checked := process(t, service, created.ID)
	if checked.Status != domain.ChangeFailed {
		t.Fatalf("checked status = %s", checked.Status)
	}
	if _, err := service.Apply(ctx, created.ID); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("apply failed check error = %v", err)
	}
	if _, err := st.Entry(ctx, entry.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("failed apply published the entry: %v", err)
	}
	got, err := service.Get(ctx, created.ID)
	if err != nil || got.Status != domain.ChangeFailed {
		t.Fatalf("change after refused apply = %#v, %v", got, err)
	}
}

func TestApplyWritesOplogAndUndoRestores(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	author := domain.Author{ID: "local", Name: "local"}
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "undo-note", "Original", nil)
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	first, err := service.Apply(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	events, err := st.OplogForChange(ctx, first.ID)
	if err != nil || len(events) != 1 || events[0].Action != "entry.add" || events[0].AfterRev == "" {
		t.Fatalf("oplog after add = %#v, %v", events, err)
	}
	stored, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	after := *stored
	after.Title = "Revised"
	after.Rev = stored.Rev
	edit, err := service.Create(ctx, change.CreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5faw", Message: "revise",
		Ops: []change.InputOp{{Op: domain.OpSet, EntryID: entry.ID, BaseRev: stored.Rev, Entry: &after}},
	}, author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, edit.ID)
	if _, err := service.Apply(ctx, edit.ID); err != nil {
		t.Fatal(err)
	}
	undone, err := service.Undo(ctx, edit.ID, "", author)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Original" {
		t.Fatalf("undo title = %q", got.Title)
	}
	events, err = st.OplogForChange(ctx, undone.ID)
	if err != nil || len(events) != 1 || events[0].Action != "entry.set" {
		t.Fatalf("undo oplog = %#v, %v", events, err)
	}
	if _, err := service.Undo(ctx, undone.ID, "", author); err != nil {
		t.Fatal(err)
	}
	got, err = st.Entry(ctx, entry.ID)
	if err != nil || got.Title != "Revised" {
		t.Fatalf("undo of undo = %q, %v", got.Title, err)
	}
}

func TestUndoRefusesChangedEntry(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	author := domain.Author{ID: "local", Name: "local"}
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "undo-stale", "Original", nil)
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	if _, err := service.Apply(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	stored, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	applyTitle := func(id, title, base string) string {
		t.Helper()
		after := *stored
		after.Title = title
		after.Rev = base
		req := change.CreateRequest{ID: id, Message: title,
			Ops: []change.InputOp{{Op: domain.OpSet, EntryID: entry.ID, BaseRev: base, Entry: &after}}}
		ch, err := service.Create(ctx, req, author)
		if err != nil {
			t.Fatal(err)
		}
		process(t, service, ch.ID)
		if _, err := service.Apply(ctx, ch.ID); err != nil {
			t.Fatal(err)
		}
		return ch.ID
	}
	first := applyTitle("chg_01arz3ndektsv4rrffq69g5faw", "First", stored.Rev)
	cur, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	applyTitle("chg_01arz3ndektsv4rrffq69g5fax", "Second", cur.Rev)
	if _, err := service.Undo(ctx, first, "", author); !errors.Is(err, store.ErrStale) {
		t.Fatalf("undo of changed entry = %v", err)
	}
	got, err := st.Entry(ctx, entry.ID)
	if err != nil || got.Title != "Second" {
		t.Fatalf("refused undo changed entry = %q, %v", got.Title, err)
	}
}
