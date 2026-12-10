package seedstore

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func TestEnsureIsIdempotent(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	actor := store.Actor{ID: "test", Name: "test"}
	if err := Ensure(ctx, st, actor); err != nil {
		t.Fatal(err)
	}
	keys, err := st.Keys(ctx)
	if err != nil || len(keys) != 6 {
		t.Fatalf("keys = %d, %v", len(keys), err)
	}
	types, err := st.Types(ctx)
	if err != nil || len(types) != 4 {
		t.Fatalf("types = %d, %v", len(types), err)
	}
	checks, err := st.Checks(ctx)
	if err != nil || len(checks) != 9 {
		t.Fatalf("checks = %d, %v", len(checks), err)
	}
	sets, err := st.CheckSets(ctx)
	if err != nil || len(sets) != 4 {
		t.Fatalf("sets = %d, %v", len(sets), err)
	}
	aliases, err := st.LifecycleAliases(ctx)
	if err != nil || len(aliases) != 8 {
		t.Fatalf("aliases = %d, %v", len(aliases), err)
	}
	cursor, _ := st.Cursor(ctx)
	if err := Ensure(ctx, st, actor); err != nil {
		t.Fatal(err)
	}
	after, _ := st.Cursor(ctx)
	if cursor != after {
		t.Fatalf("second seed advanced cursor: %d -> %d", cursor, after)
	}
}
