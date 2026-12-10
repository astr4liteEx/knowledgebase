package change_test

import (
	"context"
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
	if err := service.Process(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	c, err := service.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCreateProcessApprove(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "test-note", "Test note", []string{"web"})
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), domain.Author{ID: "tok_client", Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	if created.Status != domain.ChangePending {
		t.Fatalf("created status = %s", created.Status)
	}
	if _, err := service.Approve(ctx, created.ID, domain.Author{ID: "tok_admin", Name: "admin"}, ""); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("approve pending error = %v", err)
	}
	checked := process(t, service, created.ID)
	if checked.Status != domain.ChangeReady {
		t.Fatalf("checked status = %s: %#v", checked.Status, checked.Checks)
	}
	applied, err := service.Approve(ctx, created.ID, domain.Author{ID: "tok_admin", Name: "admin"}, "looks good")
	if err != nil {
		t.Fatal(err)
	}
	if applied.Status != domain.ChangeApplied {
		t.Fatalf("approved status = %s", applied.Status)
	}
	if _, err := service.Approve(ctx, created.ID, domain.Author{ID: "tok_admin", Name: "admin"}, "again"); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("approve applied error = %v", err)
	}
	if err := service.Reject(ctx, created.ID, domain.Author{ID: "tok_admin", Name: "admin"}, "no"); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("reject applied error = %v", err)
	}
	if err := service.Recheck(ctx, created.ID); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("recheck applied error = %v", err)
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

func TestRejectWritesNothing(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "test-note", "Test note", nil)
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), domain.Author{ID: "tok_client", Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	if err := service.Reject(ctx, created.ID, domain.Author{ID: "tok_admin", Name: "admin"}, "not useful"); err != nil {
		t.Fatal(err)
	}
	rejected, err := service.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rejected.Status != domain.ChangeRejected || rejected.ReviewNote != "not useful" {
		t.Fatalf("rejected = %#v", rejected)
	}
	if _, err := st.Entry(ctx, entry.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rejected change wrote an entry: %v", err)
	}
	if err := service.Reject(ctx, created.ID, domain.Author{ID: "tok_admin", Name: "admin"}, ""); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("empty rejection reason = %v", err)
	}
	if _, err := service.Approve(ctx, created.ID, domain.Author{ID: "tok_admin", Name: "admin"}, ""); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("approve rejected error = %v", err)
	}
}

func TestWithdraw(t *testing.T) {
	service, _ := testService(t)
	ctx := context.Background()
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "test-note", "Test note", nil)
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), domain.Author{ID: "tok_client", Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Withdraw(ctx, created.ID, domain.Author{ID: "tok_other", Name: "other"}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("other author withdraw = %v", err)
	}
	if err := service.Withdraw(ctx, created.ID, domain.Author{ID: "tok_client", Name: "client"}); err != nil {
		t.Fatal(err)
	}
	got, _ := service.Get(ctx, created.ID)
	if got.Status != domain.ChangeWithdrawn {
		t.Fatalf("status = %s", got.Status)
	}
	if err := service.Withdraw(ctx, created.ID, domain.Author{ID: "tok_client", Name: "client"}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("second withdraw error = %v", err)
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
	if _, err := service.Approve(ctx, created.ID, domain.Author{ID: "tok_admin", Name: "admin"}, ""); err != nil {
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

func TestForcePolicyFailureAppliesAndAttaches(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	policy := &domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
		Name: "policy-note", Title: "Policy note",
		Fields: []domain.Field{{Name: "body", Type: domain.FieldText, Required: true}},
		Checks: domain.CheckBinding{Set: "fail"},
	}
	if _, err := st.PutType(ctx, policy, "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := check.SaveSet(ctx, st, check.Set{Name: "fail", Stages: [][]string{{"required-tags"}}}, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "policy-note", "Policy note", nil)
	entry.Type = "policy-note"
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), domain.Author{ID: "tok_client", Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	checked := process(t, service, created.ID)
	if checked.Status != domain.ChangeBlocked {
		t.Fatalf("status = %s", checked.Status)
	}
	if _, err := service.Force(ctx, created.ID, domain.Author{ID: "tok_admin", Name: "admin"}, ""); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("force without reason = %v", err)
	}
	applied, err := service.Force(ctx, created.ID, domain.Author{ID: "tok_admin", Name: "admin"}, "urgent false positive")
	if err != nil {
		t.Fatal(err)
	}
	if applied.Status != domain.ChangeApplied || !applied.Forced || applied.ForceReason != "urgent false positive" {
		t.Fatalf("applied = %#v", applied)
	}
	if _, err := st.Entry(ctx, entry.ID); err != nil {
		t.Fatalf("forced change did not publish: %v", err)
	}
	var queued bool
	for _, run := range applied.Checks {
		if run.Status == domain.CheckQueuedAfterForce {
			queued = true
		}
	}
	if !queued {
		t.Fatalf("force did not queue post-apply checks: %#v", applied.Checks)
	}
	if err := service.ProcessPostForce(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	applied, err = service.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	var foundAfterForce bool
	for _, run := range applied.Checks {
		if run.Status == domain.CheckFailedAfterForce {
			foundAfterForce = true
		}
	}
	if !foundAfterForce {
		t.Fatalf("no failed-after-force run: %#v", applied.Checks)
	}
	audit, err := st.AuditList(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	foundForce := false
	for _, entry := range audit {
		if entry.Action == "change.force" {
			foundForce = true
			if entry.ActorID != "tok_admin" {
				t.Fatalf("force audit actor = %q", entry.ActorID)
			}
		}
	}
	if !foundForce {
		t.Fatal("force not audited")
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
	if _, err := service.Approve(ctx, created.ID, domain.Author{ID: "tok_admin", Name: "admin"}, ""); err != nil {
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
	if _, err := service.Approve(ctx, created.ID, domain.Author{ID: "tok_admin", Name: "admin"}, ""); err != nil {
		t.Fatal(err)
	}
	revert, err := service.Revert(ctx, entry.ID, first.Rev, "revert title", domain.Author{ID: "tok_admin", Name: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, revert.ID)
	if _, err := service.Approve(ctx, revert.ID, domain.Author{ID: "tok_admin", Name: "admin"}, ""); err != nil {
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

func TestWorkerProcessesPendingAfterRestart(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "worker-note", "Worker note", []string{"web"})
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), domain.Author{ID: "tok_client", Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := service.Get(ctx, created.ID); c.Status != domain.ChangePending {
		t.Fatalf("pre-worker status = %s", c.Status)
	}
	worker := change.NewService(st, check.NewRunner(st, nil)).WithClock(func() time.Time { return changeClock })
	workerCtx, cancel := context.WithCancel(context.Background())
	worker.Start(workerCtx)
	defer func() {
		cancel()
		worker.Wait()
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		c, err := worker.Get(ctx, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		if c.Status == domain.ChangeReady {
			break
		}
		if c.Status == domain.ChangeFailed || c.Status == domain.ChangeBlocked {
			t.Fatalf("worker status = %s: %#v", c.Status, c.Checks)
		}
		if time.Now().After(deadline) {
			t.Fatalf("worker did not process change: %s", c.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDiff(t *testing.T) {
	before := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "test-note", "Old", []string{"web"})
	after := *before
	after.Title = "New"
	after.Tags = []string{"web", "xss"}
	after.Content = map[string]any{"body": "Changed."}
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
}

func TestForceStructuralFailureWritesNothing(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "test-note", "Original", nil)
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), domain.Author{ID: "tok_client", Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	if _, err := service.Approve(ctx, created.ID, domain.Author{ID: "tok_admin", Name: "admin"}, ""); err != nil {
		t.Fatal(err)
	}
	stored, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Store an old pending set, then move the entry under it.
	old := *stored
	old.Title = "Old edit"
	old.Rev = stored.Rev
	oldReq := change.CreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5faw", Message: "old edit",
		Ops: []change.InputOp{{Op: domain.OpSet, EntryID: entry.ID, BaseRev: stored.Rev, Entry: &old}},
	}
	if _, err := service.Create(ctx, oldReq, domain.Author{ID: "tok_client", Name: "client"}); err != nil {
		t.Fatal(err)
	}
	newer := *stored
	newer.Title = "Newer edit"
	newer.Rev = stored.Rev
	newReq := change.CreateRequest{
		ID: "chg_01arz3ndektsv4rrffq69g5fax", Message: "newer edit",
		Ops: []change.InputOp{{Op: domain.OpSet, EntryID: entry.ID, BaseRev: stored.Rev, Entry: &newer}},
	}
	newChange, err := service.Create(ctx, newReq, domain.Author{ID: "tok_client", Name: "client"})
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, newChange.ID)
	if _, err := service.Approve(ctx, newChange.ID, domain.Author{ID: "tok_admin", Name: "admin"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Force(ctx, oldReq.ID, domain.Author{ID: "tok_admin", Name: "admin"}, "force stale"); err == nil {
		t.Fatal("stale force succeeded")
	}
	got, err := st.Entry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Newer edit" {
		t.Fatalf("stale force changed entry: %q", got.Title)
	}
	oldChange, err := service.Get(ctx, oldReq.ID)
	if err != nil {
		t.Fatal(err)
	}
	if oldChange.Status == domain.ChangeApplied {
		t.Fatal("stale force applied the change")
	}
}

func TestRemoveReferencedAndCleanup(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	author := domain.Author{ID: "tok_client", Name: "client"}
	admin := domain.Author{ID: "tok_admin", Name: "admin"}
	a := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "first-note", "First", nil)
	first, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", a), author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, first.ID)
	if _, err := service.Approve(ctx, first.ID, admin, ""); err != nil {
		t.Fatal(err)
	}
	b := noteEntry("kb_01arz3ndektsv4rrffq69g5faw", "second-note", "Second", nil)
	b.Links = []domain.Link{{Relation: "related", Target: a.ID}}
	second, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5faw", b), author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, second.ID)
	if _, err := service.Approve(ctx, second.ID, admin, ""); err != nil {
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
	if _, err := service.Approve(ctx, created.ID, admin, ""); err != nil {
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
	if _, err := service.Approve(ctx, created.ID, admin, ""); err != nil {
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
	if _, err := service.Approve(ctx, removed.ID, admin, ""); err != nil {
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
	if _, err := service.Approve(ctx, revert.ID, admin, ""); err != nil {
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

func TestForcedPostApplyRecovery(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	policy := &domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
		Name: "recovery-note", Title: "Recovery note",
		Fields: []domain.Field{{Name: "body", Type: domain.FieldText, Required: true}},
		Checks: domain.CheckBinding{Set: "recovery-fail"},
	}
	if _, err := st.PutType(ctx, policy, "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := check.SaveSet(ctx, st, check.Set{Name: "recovery-fail", Stages: [][]string{{"required-tags"}}}, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "recovery-note", "Recovery note", nil)
	entry.Type = "recovery-note"
	author := domain.Author{ID: "tok_client", Name: "client"}
	admin := domain.Author{ID: "tok_admin", Name: "admin"}
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	changeBefore, err := service.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if changeBefore.Status != domain.ChangeBlocked {
		t.Fatalf("pre-force status = %s", changeBefore.Status)
	}
	if _, err := service.Force(ctx, created.ID, admin, "recover me"); err != nil {
		t.Fatal(err)
	}
	// A new service recovers the queued post-force checks after a restart.
	worker := change.NewService(st, check.NewRunner(st, nil)).WithClock(func() time.Time { return changeClock })
	workerCtx, cancel := context.WithCancel(context.Background())
	worker.Start(workerCtx)
	defer func() {
		cancel()
		worker.Wait()
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		got, err := worker.Get(ctx, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, run := range got.Checks {
			if run.Status == domain.CheckFailedAfterForce {
				found = true
			}
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("forced checks not recovered: %#v", got.Checks)
		}
		time.Sleep(10 * time.Millisecond)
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
		if _, err := service.Approve(ctx, created.ID, admin, ""); err != nil {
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
	if _, err := service.Approve(ctx, created.ID, admin, ""); err != nil {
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
	if _, err := service.Approve(ctx, revert.ID, admin, ""); err != nil {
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
	admin := domain.Author{ID: "tok_admin", Name: "admin"}
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "stale-process", "Original", []string{"web"})
	created, err := service.Create(ctx, addChange("chg_01arz3ndektsv4rrffq69g5fav", entry), author)
	if err != nil {
		t.Fatal(err)
	}
	process(t, service, created.ID)
	if _, err := service.Approve(ctx, created.ID, admin, ""); err != nil {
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
	if _, err := service.Approve(ctx, second.ID, admin, ""); err != nil {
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

func TestApplyWhenReady(t *testing.T) {
	service, st := testService(t)
	ctx := context.Background()
	_, token, err := st.CreateToken(ctx, "admin", "admin", nil, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	author := domain.Author{ID: token.ID, Name: token.Name}
	ready := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "ready-note", "Ready note", []string{"web"})
	req := addChange("chg_01arz3ndektsv4rrffq69g5fav", ready)
	req.ApplyWhenReady = &author
	created, err := service.Create(ctx, req, author)
	if err != nil {
		t.Fatal(err)
	}
	if reviewer, ok := change.ApplyWhenReady(created); !ok || reviewer.ID != author.ID {
		t.Fatalf("intent not recorded: %#v", created.Extra)
	}
	// The intent survives the store round trip and applies after the checks.
	got := process(t, service, created.ID)
	if got.Status != domain.ChangeApplied || got.Reviewer == nil || got.Reviewer.ID != author.ID {
		t.Fatalf("apply-when-ready status = %s reviewer %#v", got.Status, got.Reviewer)
	}
	if _, err := st.Entry(ctx, ready.ID); err != nil {
		t.Fatalf("entry not published: %v", err)
	}

	// A blocked change does not apply; it waits for a decision.
	policy := &domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
		Name: "gated-note", Title: "Gated note",
		Fields: []domain.Field{{Name: "body", Type: domain.FieldText, Required: true}},
		Checks: domain.CheckBinding{Set: "gated"},
	}
	if _, err := st.PutType(ctx, policy, "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := check.SaveSet(ctx, st, check.Set{Name: "gated", Stages: [][]string{{"required-tags"}}}, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	blocked := noteEntry("kb_01arz3ndektsv4rrffq69g5faw", "gated-note", "Gated note", nil)
	blocked.Type = "gated-note"
	req = addChange("chg_01arz3ndektsv4rrffq69g5faw", blocked)
	req.ApplyWhenReady = &author
	created, err = service.Create(ctx, req, author)
	if err != nil {
		t.Fatal(err)
	}
	if got := process(t, service, created.ID); got.Status != domain.ChangeBlocked {
		t.Fatalf("blocked apply-when-ready status = %s", got.Status)
	}
	if _, err := st.Entry(ctx, blocked.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("blocked change published: %v", err)
	}
	bad := addChange("chg_01arz3ndektsv4rrffq69g5fax", noteEntry("kb_01arz3ndektsv4rrffq69g5fax", "bad-note", "Bad", nil))
	bad.ApplyWhenReady = &domain.Author{}
	if _, err := service.Create(ctx, bad, author); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("empty reviewer error = %v", err)
	}
}

func TestApplyWhenReadyLosesReviewAuthority(t *testing.T) {
	for _, tc := range []struct {
		name       string
		credential string
		change     string
	}{
		{"account role reduced", "account", "downgrade"},
		{"account disabled", "account", "disable"},
		{"personal token role reduced", "personal", "downgrade"},
		{"personal token revoked", "personal", "revoke"},
		{"service token revoked", "service", "revoke"},
		{"four eyes enabled", "account", "four-eyes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, st := testService(t)
			ctx := context.Background()
			account, err := st.RegisterGitHubAccount(ctx, 12345, "example-reviewer")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleReviewer, false, store.Actor{}); err != nil {
				t.Fatal(err)
			}
			reviewer := domain.Author{ID: account.ID, Name: account.Name}
			var tokenID string
			switch tc.credential {
			case "personal":
				_, token, err := st.CreatePersonalToken(ctx, account.ID, "personal", []string{store.ScopeReview}, store.Actor{})
				if err != nil {
					t.Fatal(err)
				}
				tokenID = token.ID
				reviewer.CredentialID = token.ID
			case "service":
				_, token, err := st.CreateToken(ctx, "service", "custom", []string{store.ScopeReview}, store.Actor{})
				if err != nil {
					t.Fatal(err)
				}
				tokenID = token.ID
				reviewer = domain.Author{ID: token.ID, Name: token.Name}
			}
			entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "deferred-review", "Deferred review", []string{"web"})
			req := addChange("chg_01arz3ndektsv4rrffq69g5fav", entry)
			req.ApplyWhenReady = &reviewer
			created, err := service.Create(ctx, req, reviewer)
			if err != nil {
				t.Fatal(err)
			}
			switch tc.change {
			case "downgrade":
				_, err = st.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleViewer, false, store.Actor{})
			case "disable":
				_, err = st.SetAccountAccess(ctx, account.ID, store.AccountDisabled, store.RoleReviewer, false, store.Actor{})
			case "revoke":
				err = st.RevokeToken(ctx, tokenID, store.Actor{})
			case "four-eyes":
				err = st.SetSetting(ctx, "review.four_eyes", "true", store.Actor{})
			}
			if err != nil {
				t.Fatal(err)
			}
			got := process(t, service, created.ID)
			if got.Status != domain.ChangeReady {
				t.Fatalf("status after losing authority = %s", got.Status)
			}
			if _, ok := change.ApplyWhenReady(got); ok {
				t.Fatal("deferred approval was not cancelled")
			}
			if _, err := st.Entry(ctx, entry.ID); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("entry was published: %v", err)
			}
			audit, err := st.AuditList(ctx, 100, 0)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, item := range audit {
				if item.Action == "change.deferred_approval_cancelled" && item.Target == created.ID &&
					item.ActorID == reviewer.ID && item.CredentialID == reviewer.CredentialID {
					found = true
				}
			}
			if !found {
				t.Fatal("deferred approval cancellation not audited")
			}
			// Restoring a role or policy and rechecking must not revive an old
			// approval. Another reviewer can still explicitly approve it.
			if _, err := st.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleReviewer, false, store.Actor{}); err != nil {
				t.Fatal(err)
			}
			if err := st.SetSetting(ctx, "review.four_eyes", "false", store.Actor{}); err != nil {
				t.Fatal(err)
			}
			if err := service.Recheck(ctx, created.ID); err != nil {
				t.Fatal(err)
			}
			if got := process(t, service, created.ID); got.Status != domain.ChangeReady {
				t.Fatalf("recheck revived deferred approval: %s", got.Status)
			}
			if _, err := service.Approve(ctx, created.ID, domain.Author{ID: "tok_independent", Name: "reviewer"}, ""); err != nil {
				t.Fatalf("fresh approval failed: %v", err)
			}
		})
	}
}

func TestApplyWhenReadyKeepsValidAccountReview(t *testing.T) {
	for _, useToken := range []bool{false, true} {
		name := "account session"
		if useToken {
			name = "personal token"
		}
		t.Run(name, func(t *testing.T) {
			service, st := testService(t)
			ctx := context.Background()
			account, err := st.RegisterGitHubAccount(ctx, 12345, "example-reviewer")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleReviewer, false, store.Actor{}); err != nil {
				t.Fatal(err)
			}
			reviewer := domain.Author{ID: account.ID, Name: account.Name}
			if useToken {
				_, token, err := st.CreatePersonalToken(ctx, account.ID, "personal", []string{store.ScopeReview}, store.Actor{})
				if err != nil {
					t.Fatal(err)
				}
				reviewer.CredentialID = token.ID
			}
			entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "approved-deferred", "Deferred approval", []string{"web"})
			req := addChange("chg_01arz3ndektsv4rrffq69g5fav", entry)
			req.ApplyWhenReady = &reviewer
			created, err := service.Create(ctx, req, reviewer)
			if err != nil {
				t.Fatal(err)
			}
			applied := process(t, service, created.ID)
			if applied.Status != domain.ChangeApplied || applied.Reviewer == nil ||
				applied.Reviewer.ID != reviewer.ID || applied.Reviewer.CredentialID != reviewer.CredentialID {
				t.Fatalf("valid deferred approval = %#v", applied.Reviewer)
			}
			if _, err := st.Entry(ctx, entry.ID); err != nil {
				t.Fatalf("approved entry was not published: %v", err)
			}
		})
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
