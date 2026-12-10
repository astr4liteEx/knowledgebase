package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestCursorRoundTrip(t *testing.T) {
	for _, offset := range []int{0, 1, 100, 12345} {
		cursor := EncodeCursor(offset)
		got, err := DecodeCursor(cursor)
		if err != nil || got != offset {
			t.Fatalf("cursor %d -> %q -> %d, %v", offset, cursor, got, err)
		}
	}
	if _, err := DecodeCursor("not base64!!"); err == nil {
		t.Fatal("accepted invalid cursor")
	}
	if got, err := DecodeCursor(""); err != nil || got != 0 {
		t.Fatalf("empty cursor = %d, %v", got, err)
	}
}

func TestSyncRecordFlattening(t *testing.T) {
	typ := &domain.Type{Kind: domain.KindType, SchemaVersion: domain.SchemaVersion, Name: "note", Title: "Note"}
	data, err := json.Marshal(SyncType{Record: typ, UpdatedSeq: 7})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"updated_seq":7`) || !strings.Contains(string(data), `"kind":"kb-type"`) {
		t.Fatalf("sync type = %s", data)
	}
	var round SyncType
	if err := json.Unmarshal(data, &round); err != nil {
		t.Fatal(err)
	}
	if round.UpdatedSeq != 7 || round.Record == nil || round.Record.Name != "note" {
		t.Fatalf("round = %#v", round)
	}
}

func TestSyncDefinitionTombstonesAreAdditive(t *testing.T) {
	batch := SyncResponse{Cursor: 9,
		DeletedTypes: []DeletedDefinition{{Name: "note", Seq: 8}},
		DeletedKeys:  []DeletedDefinition{{Name: "example.key", Seq: 9}},
	}
	data, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	var round SyncResponse
	if err := json.Unmarshal(data, &round); err != nil || len(round.DeletedTypes) != 1 || round.DeletedTypes[0].Seq != 8 ||
		len(round.DeletedKeys) != 1 || round.DeletedKeys[0].Name != "example.key" {
		t.Fatalf("definition tombstones = %+v, %v", round, err)
	}
	var olderClient struct {
		Cursor int64 `json:"cursor"`
	}
	if err := json.Unmarshal(data, &olderClient); err != nil || olderClient.Cursor != 9 {
		t.Fatalf("older client could not read the additive fields: %+v, %v", olderClient, err)
	}
	empty, err := json.Marshal(SyncResponse{})
	if err != nil || strings.Contains(string(empty), "deleted_types") || strings.Contains(string(empty), "deleted_keys") {
		t.Fatalf("empty definition tombstones were not omitted: %s, %v", empty, err)
	}
}

func TestEntryResponseIncomingFlattening(t *testing.T) {
	entry := domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: "kb_01arz3ndektsv4rrffq69g5fav", Type: "note", Slug: "note",
		Title: "Note", Content: map[string]any{"body": "x"},
	}
	data, err := json.Marshal(EntryResponse{Entry: entry, Incoming: []domain.LinkRef{{FromID: "kb_01arz3ndektsv4rrffq69g5faw", Relation: "related", Target: entry.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"incoming"`) || !strings.Contains(string(data), `"slug":"note"`) {
		t.Fatalf("entry response = %s", data)
	}
	var round EntryResponse
	if err := json.Unmarshal(data, &round); err != nil {
		t.Fatal(err)
	}
	if len(round.Incoming) != 1 || round.Entry.Slug != "note" {
		t.Fatalf("round = %#v", round)
	}
}

func TestGenerateTypeSchema(t *testing.T) {
	min := 0.0
	max := 10.0
	typ := &domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
		Name: "example", Title: "Example",
		Fields: []domain.Field{
			{Name: "body", Type: domain.FieldMarkdown, Required: true},
			{Name: "score", Type: domain.FieldNumber, Min: &min, Max: &max},
			{Name: "kind", Type: domain.FieldEnum, Values: []string{"a", "b"}},
		},
	}
	doc := GenerateTypeSchema(typ)
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	schemaDoc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if err := compiler.AddResource("https://example.test/type.json", schemaDoc); err != nil {
		t.Fatal(err)
	}
	schema, err := compiler.Compile("https://example.test/type.json")
	if err != nil {
		t.Fatal(err)
	}
	entry := map[string]any{
		"kind": "kb-entry", "schema_version": 1,
		"id": "kb_01arz3ndektsv4rrffq69g5fav", "type": "example", "slug": "example",
		"title": "Example", "content": map[string]any{"body": "Body", "score": 5, "kind": "a"},
		"tags": []any{}, "keys": map[string]any{}, "links": []any{},
	}
	if err := schema.Validate(entry); err != nil {
		t.Fatalf("generated schema rejects a valid entry: %v\n%s", err, data)
	}
	values := make([]any, domain.MaxKeyValues+1)
	for i := range values {
		values[i] = "12345"
	}
	entry["keys"] = map[string]any{"nessus.plugin_id": values[:domain.MaxKeyValues]}
	if err := schema.Validate(entry); err != nil {
		t.Fatalf("generated schema rejects %d key values: %v", domain.MaxKeyValues, err)
	}
	entry["keys"] = map[string]any{"nessus.plugin_id": values}
	if err := schema.Validate(entry); err == nil {
		t.Fatalf("generated schema accepts %d key values", len(values))
	}
	entry["keys"] = map[string]any{}
	entry["content"].(map[string]any)["kind"] = "c"
	if err := schema.Validate(entry); err == nil {
		t.Fatal("generated schema accepts an invalid enum")
	}
}
