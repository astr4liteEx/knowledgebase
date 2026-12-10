package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/seedstore"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

var fixed = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func seededStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "data", "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := seedstore.Ensure(context.Background(), st, store.Actor{ID: "test", Name: "test"}); err != nil {
		t.Fatal(err)
	}
	return st
}

func addNote(t *testing.T, st *store.Store, i int) {
	t.Helper()
	id := fmt.Sprintf("kb_01jd%022d", i)
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: id, Type: "note", Slug: fmt.Sprintf("note-%05d", i), Title: fmt.Sprintf("Note %d", i),
		Content: map[string]any{"body": strings.Repeat("Some invented note text. ", 20)},
	}
	change := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: fmt.Sprintf("chg_01jd%022d", i), Author: domain.Author{ID: "tok_t", Name: "t"},
		Message: "Add a note", Status: domain.ChangePending,
		Ops: []domain.Op{{Op: domain.OpAdd, EntryID: id, After: entry}},
	}
	if _, err := st.Apply(context.Background(), change, store.ApplyOptions{}); err != nil {
		t.Fatalf("add note %d: %v", i, err)
	}
}

func TestSnapshotWhileServing(t *testing.T) {
	ctx := context.Background()
	st := seededStore(t)
	for i := 0; i < 50; i++ {
		addNote(t, st, i)
	}
	dir := filepath.Join(t.TempDir(), "backups")
	var wg sync.WaitGroup
	stop := make(chan struct{})
	var writes atomic.Int64
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1000; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			addNote(t, st, i)
			writes.Add(1)
		}
	}()
	var infos []Info
	for i := 0; i < 3; i++ {
		info, err := Snapshot(ctx, st, dir, SnapshotName(fixed.Add(time.Duration(i)*time.Second)))
		if err != nil {
			close(stop)
			wg.Wait()
			t.Fatal(err)
		}
		infos = append(infos, info)
	}
	close(stop)
	wg.Wait()
	if writes.Load() == 0 {
		t.Fatal("no writes happened during the backups")
	}
	for _, info := range infos {
		stat, err := os.Stat(info.Path)
		if err != nil || stat.Mode().Perm() != 0o600 || stat.Size() != info.Bytes {
			t.Fatalf("backup file %s = %v %v", info.Name, stat, err)
		}
		sidecar, err := os.ReadFile(info.Path + ".sha256")
		if err != nil || string(sidecar) != info.SHA256+"  "+info.Name+"\n" {
			t.Fatalf("sidecar = %q %v", sidecar, err)
		}
		v := Verify(ctx, info.Path)
		if !v.OK || v.Checksum != ChecksumOK || v.Counts == nil || v.Counts.Entries < 50 {
			t.Fatalf("verify %s = %+v", info.Name, v)
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("temporary file left behind: %s", entry.Name())
		}
	}
}

func TestSnapshotNameCollisionMovesForward(t *testing.T) {
	ctx := context.Background()
	st := seededStore(t)
	dir := t.TempDir()
	a, err := Snapshot(ctx, st, dir, SnapshotName(fixed))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Snapshot(ctx, st, dir, SnapshotName(fixed))
	if err != nil {
		t.Fatal(err)
	}
	if a.Name == b.Name || b.Name != SnapshotName(fixed.Add(time.Second)) {
		t.Fatalf("names = %s, %s", a.Name, b.Name)
	}
}

func TestVerifyFindsCorruptionAndMismatch(t *testing.T) {
	ctx := context.Background()
	st := seededStore(t)
	dir := t.TempDir()
	good, err := Snapshot(ctx, st, dir, SnapshotName(fixed))
	if err != nil {
		t.Fatal(err)
	}
	bad, err := Snapshot(ctx, st, dir, SnapshotName(fixed.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(bad.Path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 4096; i < 4096+800 && i < len(data); i++ {
		data[i] ^= 0xFF
	}
	if err := os.WriteFile(bad.Path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	v := Verify(ctx, bad.Path)
	if v.OK || v.Checksum != ChecksumMismatch {
		t.Fatalf("corrupt backup verified: %+v", v)
	}
	// The earlier good backup is untouched and still verifies.
	if v := Verify(ctx, good.Path); !v.OK {
		t.Fatalf("good backup = %+v", v)
	}
	// A missing sidecar is reported but not a failure.
	if err := os.Remove(good.Path + ".sha256"); err != nil {
		t.Fatal(err)
	}
	if v := Verify(ctx, good.Path); !v.OK || v.Checksum != ChecksumMissing {
		t.Fatalf("no sidecar = %+v", v)
	}
}

func TestPruneKeepsNewestAndPreMigration(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".sha256"), []byte("y"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 5; i++ {
		write(SnapshotName(fixed.Add(time.Duration(i) * time.Hour)))
	}
	write(PreMigrationName(fixed.Add(-time.Hour), 1, 2))
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	removed, err := Prune(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{SnapshotName(fixed.Add(2 * time.Hour)), SnapshotName(fixed.Add(time.Hour)), SnapshotName(fixed)}
	if strings.Join(removed, ",") != strings.Join(want, ",") {
		t.Fatalf("removed = %v, want %v", removed, want)
	}
	list, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, info := range list {
		names = append(names, info.Name+":"+info.Kind)
	}
	wantList := []string{
		SnapshotName(fixed.Add(4*time.Hour)) + ":snapshot",
		SnapshotName(fixed.Add(3*time.Hour)) + ":snapshot",
		PreMigrationName(fixed.Add(-time.Hour), 1, 2) + ":pre-migration",
	}
	if strings.Join(names, ",") != strings.Join(wantList, ",") {
		t.Fatalf("list = %v", names)
	}
	for _, name := range want {
		if _, err := os.Stat(filepath.Join(dir, name+".sha256")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("sidecar of %s survived", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal("prune removed an unrelated file")
	}
}

func TestFindRefusesTraversalAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"../knowledgebase.sqlite", "kb-20261129T120000Z.sqlite/../x", "knowledgebase.sqlite", ""} {
		if _, err := Find(dir, name); err == nil {
			t.Fatalf("Find(%q) succeeded", name)
		}
	}
	target := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := SnapshotName(fixed)
	if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
		t.Fatal(err)
	}
	if _, err := Find(dir, link); err == nil {
		t.Fatal("Find followed a symlink")
	}
}

func TestHookSuccessFailureAndTimeout(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, SnapshotName(fixed))
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KNOWLEDGEBASE_ADMIN_TOKEN", "must-not-leak")
	out := filepath.Join(dir, "hook.out")
	ok := RunHook(ctx, `printf '%s|%s' "$1" "${KNOWLEDGEBASE_ADMIN_TOKEN:-unset}" > `+out+`; echo copied`, path, time.Minute)
	if ok.Status != "ok" || !strings.Contains(ok.Output, "copied") {
		t.Fatalf("hook = %+v", ok)
	}
	got, _ := os.ReadFile(out)
	if string(got) != path+"|unset" {
		t.Fatalf("hook saw %q", got)
	}
	failed := RunHook(ctx, "echo boom >&2; exit 3", path, time.Minute)
	if failed.Status != "failed" || !strings.Contains(failed.Output, "boom") || !strings.Contains(failed.Error, "exit status 3") {
		t.Fatalf("failing hook = %+v", failed)
	}
	start := time.Now()
	slow := RunHook(ctx, "sleep 30", path, 200*time.Millisecond)
	if slow.Status != "failed" || !strings.Contains(slow.Error, "timed out") || time.Since(start) > 10*time.Second {
		t.Fatalf("slow hook = %+v after %s", slow, time.Since(start))
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("a hook result removed the backup")
	}
}

type fakeTimer struct {
	waits chan time.Duration
	fire  chan time.Time
}

func newFakeTimer() *fakeTimer {
	return &fakeTimer{waits: make(chan time.Duration, 1), fire: make(chan time.Time)}
}

func (f *fakeTimer) After(d time.Duration) <-chan time.Time {
	f.waits <- d
	return f.fire
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func TestSchedulerRunsAtIntervalAndPrunes(t *testing.T) {
	st := seededStore(t)
	dir := filepath.Join(t.TempDir(), "backups")
	clk := &clock{now: fixed}
	timer := newFakeTimer()
	cfg := Config{Enabled: true, Dir: dir, Every: time.Hour, Keep: 2}
	m := NewManager(st, func(context.Context) (Config, error) { return cfg, nil }, "", nil)
	m.Now, m.Timer = clk.Now, timer.After
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		m.Wait()
	}()
	m.Start(ctx)
	for i := 0; i < 4; i++ {
		d := <-timer.waits
		if d != time.Hour {
			t.Fatalf("wait %d = %s, want 1h", i, d)
		}
		clk.Advance(d)
		timer.fire <- clk.Now()
	}
	// The fifth wait means the fourth backup finished and was recorded.
	if d := <-timer.waits; d != time.Hour {
		t.Fatalf("wait after four backups = %s", d)
	}
	list, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != SnapshotName(fixed.Add(4*time.Hour)) || list[1].Name != SnapshotName(fixed.Add(3*time.Hour)) {
		t.Fatalf("backups = %+v", list)
	}
	last, lastOK, err := st.BackupRuns(context.Background())
	if err != nil || last == nil || lastOK == nil || last.Trigger != TriggerSchedule || len(last.Pruned) != 1 {
		t.Fatalf("last runs = %+v %+v %v", last, lastOK, err)
	}
	audit, _ := st.AuditList(context.Background(), 20, 0)
	created := 0
	for _, row := range audit {
		if row.Action == "backup.create" {
			created++
		}
	}
	if created != 4 {
		t.Fatalf("backup.create audit rows = %d", created)
	}
}

func TestFailedBackupIsRecordedAndRetriedSooner(t *testing.T) {
	st := seededStore(t)
	parent := t.TempDir()
	blocker := filepath.Join(parent, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	clk := &clock{now: fixed}
	cfg := Config{Enabled: true, Dir: filepath.Join(blocker, "backups"), Every: 24 * time.Hour, Keep: 3}
	m := NewManager(st, func(context.Context) (Config, error) { return cfg, nil }, "", nil)
	m.Now = clk.Now
	run, err := m.Run(context.Background(), TriggerManual, store.Actor{ID: "tok_admin", Name: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.BackupFailed || run.Error == "" {
		t.Fatalf("run = %+v", run)
	}
	next, ok := m.Next(context.Background())
	if !ok || !next.Equal(fixed.Add(time.Hour)) {
		t.Fatalf("next after failure = %s %v", next, ok)
	}
	overview, err := m.Overview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(overview.Warnings) == 0 || !strings.Contains(overview.Warnings[0], "failed") {
		t.Fatalf("warnings = %v", overview.Warnings)
	}
	audit, _ := st.AuditList(context.Background(), 1, 0)
	if len(audit) != 1 || audit[0].Action != "backup.fail" || audit[0].ActorName != "admin" {
		t.Fatalf("audit = %+v", audit)
	}
}

func TestHookFailureKeepsBackupAndWarns(t *testing.T) {
	st := seededStore(t)
	dir := t.TempDir()
	cfg := Config{Enabled: true, Dir: dir, Every: 24 * time.Hour, Keep: 3}
	m := NewManager(st, func(context.Context) (Config, error) { return cfg, nil }, "echo nope >&2; exit 1", nil)
	m.Now = (&clock{now: fixed}).Now
	run, err := m.Run(context.Background(), TriggerManual, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.BackupOK || run.Hook != store.HookFailed || !strings.Contains(run.HookOutput, "nope") {
		t.Fatalf("run = %+v", run)
	}
	if _, err := os.Stat(filepath.Join(dir, run.Name)); err != nil {
		t.Fatal("hook failure deleted the backup")
	}
	overview, _ := m.Overview(context.Background())
	found := false
	for _, w := range overview.Warnings {
		if strings.Contains(w, "post-backup command failed") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %v", overview.Warnings)
	}
}

// OnChange fires when a backup starts and again once its result and
// post-backup command are recorded, so a view that reads the status then sees
// the finished run.
func TestOnChangeFollowsTheRunningBackup(t *testing.T) {
	st := seededStore(t)
	dir := t.TempDir()
	cfg := Config{Enabled: false, Dir: dir, Every: 24 * time.Hour, Keep: 3}
	m := NewManager(st, func(context.Context) (Config, error) { return cfg, nil }, "echo hooked", nil)
	type seen struct {
		running bool
		hook    string
	}
	var calls []seen
	m.OnChange = func() {
		overview, err := m.Overview(context.Background())
		if err != nil {
			t.Error(err)
			return
		}
		call := seen{running: overview.Running != nil}
		if overview.Last != nil {
			call.hook = overview.Last.Hook
		}
		calls = append(calls, call)
	}
	if err := m.Trigger(TriggerManual, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	m.Wait()
	want := []seen{{running: true}, {running: false, hook: store.HookOK}}
	if len(calls) != 2 || calls[0] != want[0] || calls[1] != want[1] {
		t.Fatalf("OnChange saw %+v, want %+v", calls, want)
	}
}

func TestManualBackupIsExclusive(t *testing.T) {
	st := seededStore(t)
	dir := t.TempDir()
	cfg := Config{Enabled: false, Dir: dir, Every: 24 * time.Hour, Keep: 3}
	m := NewManager(st, func(context.Context) (Config, error) { return cfg, nil }, "", nil)
	m.lock.Lock()
	if err := m.Trigger(TriggerManual, store.Actor{}); !errors.Is(err, ErrBusy) {
		t.Fatalf("trigger while locked = %v", err)
	}
	if _, err := m.Run(context.Background(), TriggerManual, store.Actor{}); !errors.Is(err, ErrBusy) {
		t.Fatalf("run while locked = %v", err)
	}
	m.lock.Unlock()
	if err := m.Trigger(TriggerManual, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	m.Wait()
	if list, _ := List(dir); len(list) != 1 {
		t.Fatalf("backups after trigger = %d", len(list))
	}
	if _, ok := m.Next(context.Background()); ok {
		t.Fatal("a disabled schedule has a next run")
	}
}

func TestPreMigrationBackup(t *testing.T) {
	st := seededStore(t)
	dir := t.TempDir()
	m := store.Migration{From: 1, To: 2, Snapshot: st.VacuumInto}
	info, err := PreMigration(context.Background(), m, dir, fixed)
	if err != nil {
		t.Fatal(err)
	}
	if info.Kind != KindPreMigration || info.Name != PreMigrationName(fixed, 1, 2) || info.FromSchema != 1 {
		t.Fatalf("info = %+v", info)
	}
	if removed, _ := Prune(dir, 1); len(removed) != 0 {
		t.Fatalf("prune removed a pre-migration backup: %v", removed)
	}
}
