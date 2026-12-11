package domain_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func usedWorld() *domain.MapWorld {
	w := domain.NewMapWorld()
	w.AddType(&domain.Type{Name: "note", Fields: []domain.Field{
		{Name: "body", Type: domain.FieldMarkdown, Required: true},
		{Name: "poc", Type: domain.FieldMarkdown},
	}})
	return w
}

func TestNormalizeEntryMarksPresentOptionalFields(t *testing.T) {
	e := &domain.Entry{
		Type: "note", Content: map[string]any{"body": "Body.", "poc": "Proof."},
		Extra: map[string]json.RawMessage{"x-team": json.RawMessage(`{"keep":true}`)},
	}
	out := domain.NormalizeEntry(e, usedWorld())
	used, err := out.UsedFields()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(used, []string{"poc"}) {
		t.Fatalf("used fields = %v", used)
	}
	if out.FieldUsed("body") || !out.FieldUsed("poc") {
		t.Fatalf("field used state = %+v", used)
	}
	extras, err := out.TopLevelExtras()
	if err != nil {
		t.Fatal(err)
	}
	if extras["x-team"].(map[string]any)["keep"] != true {
		t.Fatalf("top-level extras = %v", extras)
	}
	if _, ok := extras[domain.UsedFieldsMember]; ok {
		t.Fatalf("control marker leaked into extras: %v", extras)
	}
}

func TestSetUsedFieldsSortsAndClears(t *testing.T) {
	e := &domain.Entry{}
	e.SetUsedFields([]string{"poc", "poc", "", "references"})
	used, err := e.UsedFields()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(used, []string{"poc", "references"}) {
		t.Fatalf("used fields = %v", used)
	}
	e.MarkFieldUsed("poc", false)
	used, _ = e.UsedFields()
	if !reflect.DeepEqual(used, []string{"references"}) {
		t.Fatalf("after unmark = %v", used)
	}
	e.SetUsedFields(nil)
	if len(e.Extra) != 0 {
		t.Fatalf("empty marker left an extra map: %v", e.Extra)
	}
}

func TestUsedMarkerValidation(t *testing.T) {
	e := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion, ID: "kb_01jd0000000000000000000001",
		Type: "note", Slug: "note", Title: "Note", Content: map[string]any{"body": "Body."},
		Extra: map[string]json.RawMessage{domain.UsedFieldsMember: json.RawMessage(`{"not":"a list"}`)},
	}
	p := domain.ValidateEntry(e, usedWorld())
	if !p.HasErrors() {
		t.Fatal("a non-list used marker validated")
	}
	e.Extra[domain.UsedFieldsMember] = json.RawMessage(`["poc"]`)
	if p := domain.ValidateEntry(e, usedWorld()); p.HasErrors() {
		t.Fatalf("a valid used marker failed: %v", p)
	}
}
