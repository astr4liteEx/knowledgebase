package store

import (
	"context"
	"errors"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func TestTypeAndKeyCRUD(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	types, err := s.Types(ctx)
	if err != nil || len(types) != 4 {
		t.Fatalf("types = %#v, %v", types, err)
	}
	keys, err := s.Keys(ctx)
	if err != nil || len(keys) != 6 {
		t.Fatalf("keys = %#v, %v", keys, err)
	}

	typ, err := s.Type(ctx, "report-finding")
	if err != nil {
		t.Fatal(err)
	}
	oldRev := typ.Rev
	typ.Description = "An updated description."
	updated, err := s.PutType(ctx, typ, oldRev, Actor{ID: "admin", Name: "Admin"})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Rev == oldRev {
		t.Fatal("type rev did not change")
	}
	if _, err := s.PutType(ctx, typ, oldRev, Actor{}); !errors.Is(err, ErrStale) {
		t.Fatalf("stale type update error = %v", err)
	}
	if _, err := s.PutType(ctx, typ, "", Actor{}); !errors.Is(err, ErrExists) {
		t.Fatalf("type create collision error = %v", err)
	}
	bad := *typ
	bad.Title = ""
	if _, err := s.PutType(ctx, &bad, updated.Rev, Actor{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid type error = %v", err)
	}

	key, err := s.Key(ctx, "cve")
	if err != nil {
		t.Fatal(err)
	}
	oldKeyRev := key.Rev
	key.Title = "CVE identifier"
	updatedKey, err := s.PutKey(ctx, key, oldKeyRev, Actor{ID: "admin", Name: "Admin"})
	if err != nil {
		t.Fatal(err)
	}
	if updatedKey.Rev == oldKeyRev {
		t.Fatal("key rev did not change")
	}
	if _, err := s.PutKey(ctx, key, oldKeyRev, Actor{}); !errors.Is(err, ErrStale) {
		t.Fatalf("stale key update error = %v", err)
	}
	if _, err := s.PutKey(ctx, key, "", Actor{}); !errors.Is(err, ErrExists) {
		t.Fatalf("key create collision error = %v", err)
	}
	badKey := *key
	badKey.Pattern = "["
	if _, err := s.PutKey(ctx, &badKey, updatedKey.Rev, Actor{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid key error = %v", err)
	}

	if err := s.DeleteType(ctx, "note", Actor{ID: "admin", Name: "Admin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Type(ctx, "note"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted type read error = %v", err)
	}
	if err := s.DeleteKey(ctx, "cve", Actor{ID: "admin", Name: "Admin"}); !errors.Is(err, ErrInUse) {
		t.Fatalf("deleting a bound key error = %v", err)
	}
	if err := s.DeleteKey(ctx, "mitre.attack_id", Actor{ID: "admin", Name: "Admin"}); err != nil {
		t.Fatalf("deleting an unused key: %v", err)
	}
	if _, err := s.Key(ctx, "mitre.attack_id"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted key read error = %v", err)
	}
}

func TestDeleteTypeWithTombstones(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	entry := testEntry(testEntryID, "reflected-xss", "Reflected XSS")
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(entry)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteType(ctx, "report-finding", Actor{}); !errors.Is(err, ErrInUse) {
		t.Fatalf("deleting a used type error = %v", err)
	}
	stored, err := s.Entry(ctx, testEntryID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, testChange("chg_01arz3ndektsv4rrffq69g5faw", removeOp(stored)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteType(ctx, "report-finding", Actor{}); err != nil {
		t.Fatalf("deleting a type with only tombstones: %v", err)
	}
	tombstone, err := s.EntryAny(ctx, testEntryID)
	if err != nil {
		t.Fatal(err)
	}
	if tombstone.Type != "report-finding" {
		t.Fatalf("tombstone type = %q", tombstone.Type)
	}
}

func TestTypeEditCannotInvalidateEntries(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	entry := testEntry(testEntryID, "reflected-xss", "Reflected XSS")
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(entry)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	typ, err := s.Type(ctx, "report-finding")
	if err != nil {
		t.Fatal(err)
	}
	beforeRev := typ.Rev
	typ.Fields = append(typ.Fields, domain.Field{Name: "new_required", Type: domain.FieldString, Required: true})
	if _, err := s.PutType(ctx, typ, beforeRev, Actor{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalidating type edit error = %v", err)
	}
	after, err := s.Type(ctx, "report-finding")
	if err != nil {
		t.Fatal(err)
	}
	if after.Rev != beforeRev {
		t.Fatalf("failed type edit changed the definition: %s -> %s", beforeRev, after.Rev)
	}
	if _, err := s.Entry(ctx, entry.ID); err != nil {
		t.Fatalf("failed type edit affected the entry: %v", err)
	}
}

func TestKeyEditCannotInvalidateEntries(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	entry := testEntry(testEntryID, "reflected-xss", "Reflected XSS")
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(entry)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	key, err := s.Key(ctx, "nessus.plugin_id")
	if err != nil {
		t.Fatal(err)
	}
	beforeRev := key.Rev
	key.Pattern = `^9+$`
	if _, err := s.PutKey(ctx, key, beforeRev, Actor{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalidating key edit error = %v", err)
	}
	after, err := s.Key(ctx, "nessus.plugin_id")
	if err != nil {
		t.Fatal(err)
	}
	if after.Rev != beforeRev {
		t.Fatalf("failed key edit changed the definition: %s -> %s", beforeRev, after.Rev)
	}
}

func TestTypeValidationFailureWritesNothing(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	typ, err := s.Type(ctx, "note")
	if err != nil {
		t.Fatal(err)
	}
	typ.Keys = append(typ.Keys, domain.KeyBinding{Name: "missing.key"})
	before, _ := s.Cursor(ctx)
	if _, err := s.PutType(ctx, typ, typ.Rev, Actor{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid type error = %v", err)
	}
	after, _ := s.Cursor(ctx)
	if before != after {
		t.Fatalf("failed type update advanced cursor: %d -> %d", before, after)
	}
}

func TestDefinitionUndoRestoresOplogState(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	actor := Actor{ID: "local", Name: "local"}
	typ := &domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
		Name: "undo-type", Title: "Undo type", Description: "first",
		Fields: []domain.Field{{Name: "body", Type: domain.FieldText}},
		Checks: domain.CheckBinding{Set: "minimal"},
	}
	created, err := s.PutType(ctx, typ, "", actor)
	if err != nil {
		t.Fatal(err)
	}
	created.Description = "second"
	if _, err := s.PutType(ctx, created, created.Rev, actor); err != nil {
		t.Fatal(err)
	}
	restored, err := s.RestoreType(ctx, "undo-type", actor)
	if err != nil || restored == nil || restored.Description != "first" {
		t.Fatalf("restore type = %#v, %v", restored, err)
	}
	if err := s.DeleteType(ctx, "undo-type", actor); err != nil {
		t.Fatal(err)
	}
	restored, err = s.RestoreType(ctx, "undo-type", actor)
	if err != nil || restored == nil || restored.Title != "Undo type" {
		t.Fatalf("restore deleted type = %#v, %v", restored, err)
	}

	key := &domain.KeyDef{
		Kind: domain.KindKey, SchemaVersion: domain.SchemaVersion,
		Name: "undo.key", Title: "Undo key", Pattern: "^[a-z0-9.-]+$",
	}
	keyCreated, err := s.PutKey(ctx, key, "", actor)
	if err != nil {
		t.Fatal(err)
	}
	keyCreated.Title = "Undo key revised"
	if _, err := s.PutKey(ctx, keyCreated, keyCreated.Rev, actor); err != nil {
		t.Fatal(err)
	}
	keyRestored, err := s.RestoreKey(ctx, "undo.key", actor)
	if err != nil || keyRestored == nil || keyRestored.Title != "Undo key" {
		t.Fatalf("restore key = %#v, %v", keyRestored, err)
	}
}
