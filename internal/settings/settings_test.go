package settings

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/seedstore"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func testResolver(t *testing.T, base Base) (*Resolver, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := seedstore.Ensure(context.Background(), st, store.Actor{ID: "seed", Name: "seed"}); err != nil {
		t.Fatal(err)
	}
	process := []Item{{Key: "listen", Value: "127.0.0.1:8080", Source: SourceDefault, Kind: KindString, Group: "server", Title: "Listen"}}
	return New(st, base, process), st
}

var admin = store.Actor{ID: "tok_admin", Name: "admin"}

func ptr(s string) *string { return &s }

func TestPrecedenceDefaultFileDatabase(t *testing.T) {
	ctx := context.Background()
	r, _ := testResolver(t, Base{
		BackupEvery: {Value: "12h", Source: SourceFile},
		BackupDir:   {Value: "/srv/knowledgebase-backups", Source: SourceFile},
	})
	snap, err := r.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keep, _ := snap.Get(BackupKeep)
	every, _ := snap.Get(BackupEvery)
	if keep.Value != "14" || keep.Source != SourceDefault {
		t.Fatalf("keep = %+v", keep)
	}
	if every.Value != "12h" || every.Source != SourceFile || snap.Duration(BackupEvery) != 12*time.Hour {
		t.Fatalf("every = %+v", every)
	}

	snap, err = r.Update(ctx, map[string]*string{BackupEvery: ptr("6h"), BackupKeep: ptr("3")}, admin)
	if err != nil {
		t.Fatal(err)
	}
	every, _ = snap.Get(BackupEvery)
	if every.Value != "6h" || every.Source != SourceDatabase || every.Below == nil || every.Below.Value != "12h" {
		t.Fatalf("database every = %+v", every)
	}
	if snap.Int(BackupKeep) != 3 {
		t.Fatalf("keep = %d", snap.Int(BackupKeep))
	}

	// Reset falls back to the file value.
	snap, err = r.Update(ctx, map[string]*string{BackupEvery: nil}, admin)
	if err != nil {
		t.Fatal(err)
	}
	every, _ = snap.Get(BackupEvery)
	if every.Value != "12h" || every.Source != SourceFile {
		t.Fatalf("reset every = %+v", every)
	}
	listen, ok := snap.Get("listen")
	if !ok || listen.Scope != ScopeProcess || listen.Editable || !listen.Restart {
		t.Fatalf("process item = %+v", listen)
	}
}

func TestUpdateValidatesAtomically(t *testing.T) {
	ctx := context.Background()
	r, st := testResolver(t, nil)
	_, err := r.Update(ctx, map[string]*string{
		BackupKeep:      ptr("4"),
		BackupEvery:     ptr("10m"),
		BackupDir:       ptr("relative/dir"),
		ChecksWorkers:   ptr("0"),
		ChecksGlobalSet: ptr("no-such-set"),
		"listen":        ptr("0.0.0.0:1"),
		"bogus":         ptr("1"),
		SiteName:        ptr("Other"),
	}, admin)
	var fields FieldErrors
	if !errors.Is(err, ErrInvalid) || !errors.As(err, &fields) {
		t.Fatalf("update = %v", err)
	}
	for _, key := range []string{BackupEvery, BackupDir, ChecksWorkers, ChecksGlobalSet, "listen", "bogus", SiteName} {
		if fields[key] == "" {
			t.Errorf("no error for %s: %v", key, fields)
		}
	}
	if !strings.Contains(fields["listen"], "process setting") {
		t.Errorf("listen error = %q", fields["listen"])
	}
	// Nothing was written, not even the valid key.
	if _, ok, _ := st.Setting(ctx, BackupKeep); ok {
		t.Fatal("an invalid update wrote a valid key")
	}
	// A fixed setting set to its own value is accepted as a no-op.
	if _, err := r.Update(ctx, map[string]*string{SiteName: ptr("knowledgebase")}, admin); err != nil {
		t.Fatalf("fixed no-op = %v", err)
	}
	snap, err := r.Update(ctx, map[string]*string{ChecksGlobalSet: ptr("none"), BackupEnabled: ptr("FALSE"), BackupDir: ptr("/srv/knowledgebase/../backups/")}, admin)
	if err != nil {
		t.Fatal(err)
	}
	if snap.String(ChecksGlobalSet) != "none" || snap.Bool(BackupEnabled) || snap.String(BackupDir) != "/srv/backups" {
		t.Fatalf("normalised values = %v", snap.Values())
	}
	checks := snap.Checks()
	if checks.Workers != 2 || checks.Timeout != 120*time.Second || checks.ChangeBudget != 10*time.Minute {
		t.Fatalf("check settings = %+v", checks)
	}
}

func TestValidateStaticRanges(t *testing.T) {
	good := map[string]string{
		BackupEvery: "1h", BackupKeep: "1", ChecksWorkers: "16", ChecksTimeout: "1s",
		ChecksChangeBudget: "6h", BackupEnabled: "true", BackupDir: "/backups",
	}
	for key, value := range good {
		if err := ValidateStatic(key, value); err != nil {
			t.Errorf("%s=%s: %v", key, value, err)
		}
	}
	bad := map[string]string{
		BackupEvery: "59m", BackupKeep: "0", ChecksWorkers: "17", ChecksTimeout: "2h",
		ChecksChangeBudget: "1s", BackupEnabled: "maybe", BackupDir: "",
	}
	for key, value := range bad {
		if err := ValidateStatic(key, value); err == nil {
			t.Errorf("%s=%s accepted", key, value)
		}
	}
}
