package cache

import (
	"errors"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func TestDefinitionTombstonesAndRecreation(t *testing.T) {
	c := newCache(t)
	syncFixture(t, c)
	batch := &api.SyncResponse{Cursor: 15,
		DeletedTypes: []api.DeletedDefinition{{Name: "command", Seq: 11}, {Name: "never-seen", Seq: 12}},
		DeletedKeys:  []api.DeletedDefinition{{Name: "cve", Seq: 13}, {Name: "never.seen", Seq: 14}},
	}
	if _, err := c.ApplyBatch(ctx, serverA, 10, batch, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"command", "never-seen"} {
		if _, err := c.Type(ctx, name); !errors.Is(err, ErrNotFound) {
			t.Fatalf("deleted type %s = %v", name, err)
		}
	}
	for _, name := range []string{"cve", "never.seen"} {
		if _, err := c.Key(ctx, name); !errors.Is(err, ErrNotFound) {
			t.Fatalf("deleted key %s = %v", name, err)
		}
	}
	// Reads started before the deletion must not revive even a name which
	// was not in the cache when the tombstone arrived.
	if err := c.PutTypes(ctx, serverA, []*domain.Type{typeRec("command", "old", 0).Record, typeRec("never-seen", "old", 0).Record}); err != nil {
		t.Fatal(err)
	}
	if err := c.PutKeys(ctx, serverA, []*domain.KeyDef{keyRec("cve", 0).Record, keyRec("never.seen", 0).Record}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ApplyBatch(ctx, serverA, 0, &api.SyncResponse{Cursor: 10,
		Types: []api.SyncType{typeRec("command", "old", 9)}, Keys: []api.SyncKey{keyRec("cve", 10)}}, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"command", "never-seen"} {
		if _, err := c.Type(ctx, name); !errors.Is(err, ErrNotFound) {
			t.Fatalf("old read or batch revived type %s: %v", name, err)
		}
	}
	for _, name := range []string{"cve", "never.seen"} {
		if _, err := c.Key(ctx, name); !errors.Is(err, ErrNotFound) {
			t.Fatalf("old read or batch revived key %s: %v", name, err)
		}
	}
	// A later sequenced recreation wins, and an older overlapping deletion
	// cannot remove it again.
	if _, err := c.ApplyBatch(ctx, serverA, 15, &api.SyncResponse{Cursor: 17,
		Types: []api.SyncType{typeRec("command", "Recreated", 16)}, Keys: []api.SyncKey{keyRec("cve", 17)}}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ApplyBatch(ctx, serverA, 10, batch, false); err != nil {
		t.Fatal(err)
	}
	if typ, err := c.Type(ctx, "command"); err != nil || typ.Title != "Recreated" {
		t.Fatalf("recreated type = %+v, %v", typ, err)
	}
	if _, err := c.Key(ctx, "cve"); err != nil {
		t.Fatalf("recreated key = %v", err)
	}
	state, err := c.State(ctx)
	if err != nil || state.Cursor != 17 {
		t.Fatalf("cursor after overlapping batches = %+v, %v", state, err)
	}
}

func TestInvalidDefinitionTombstoneRollsBackBatch(t *testing.T) {
	for _, invalid := range []api.DeletedDefinition{
		{Name: "not a type", Seq: 12},
		{Name: "note", Seq: 0},
		{Name: "note", Seq: 21},
	} {
		c := newCache(t)
		syncFixture(t, c)
		batch := &api.SyncResponse{Cursor: 20, DeletedTypes: []api.DeletedDefinition{
			{Name: "command", Seq: 11}, invalid,
		}}
		if _, err := c.ApplyBatch(ctx, serverA, 10, batch, false); err == nil {
			t.Fatalf("invalid tombstone %+v accepted", invalid)
		}
		if _, err := c.Type(ctx, "command"); err != nil {
			t.Fatalf("failed batch deleted command: %v", err)
		}
		if state, err := c.State(ctx); err != nil || state.Cursor != 10 {
			t.Fatalf("failed batch moved cursor: %+v, %v", state, err)
		}
	}
	c := newCache(t)
	if _, err := c.ApplyBatch(ctx, serverA, 0, &api.SyncResponse{Cursor: 1,
		DeletedKeys: []api.DeletedDefinition{{Name: "invalid key", Seq: 1}}}, false); err == nil {
		t.Fatal("invalid key tombstone accepted")
	}
}

func TestDefinitionMigrationRequiresFullSyncAndKeepsPending(t *testing.T) {
	c := newCache(t)
	syncFixture(t, c)
	addPending(t, c, "chg_01jd0000000000000000000001")
	path := c.Path()
	if _, err := c.db.Exec("DROP TABLE definition_tombstones"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec("PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	migrated, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer migrated.Close()
	state, err := migrated.State(ctx)
	if err != nil || !state.DefinitionsNeedFullSync || state.Cursor != 10 {
		t.Fatalf("migrated state = %+v, %v", state, err)
	}
	if _, err := migrated.ApplyBatch(ctx, serverA, 10, &api.SyncResponse{Cursor: 11}, false); !errors.Is(err, ErrDefinitionsNeedFullSync) {
		t.Fatalf("incremental sync before reset = %v", err)
	}
	// A failed first full batch must leave the old cache and requirement.
	bad := typeRec("note", "Note", 11)
	bad.Record.SchemaVersion = 2
	if _, err := migrated.ApplyBatch(ctx, serverA, 0, &api.SyncResponse{Cursor: 11, Types: []api.SyncType{bad}}, true); err == nil {
		t.Fatal("invalid full batch accepted")
	}
	state, err = migrated.State(ctx)
	if err != nil || !state.DefinitionsNeedFullSync || state.Cursor != 10 {
		t.Fatalf("failed reset changed state = %+v, %v", state, err)
	}
	if _, err := migrated.Type(ctx, "command"); err != nil {
		t.Fatalf("failed reset deleted the old cache: %v", err)
	}
	if _, err := migrated.ApplyBatch(ctx, serverA, 0, &api.SyncResponse{Cursor: 11,
		Types: []api.SyncType{typeRec("note", "Note", 11)}}, true); err != nil {
		t.Fatal(err)
	}
	state, err = migrated.State(ctx)
	if err != nil || state.DefinitionsNeedFullSync || state.Cursor != 11 {
		t.Fatalf("reset state = %+v, %v", state, err)
	}
	if _, err := migrated.Type(ctx, "command"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old definition survived reset: %v", err)
	}
	info, err := migrated.Info(ctx)
	if err != nil || info.PendingChanges != 1 {
		t.Fatalf("pending changes after reset = %+v, %v", info, err)
	}
	if _, err := migrated.ApplyBatch(ctx, serverA, 11, &api.SyncResponse{Cursor: 12}, false); err != nil {
		t.Fatalf("interrupted full sync cannot resume incrementally: %v", err)
	}
}
