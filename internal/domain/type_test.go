package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTypeValidationRules(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Type, *MapWorld)
		rule   string
	}{
		{
			name: "bad type name",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Name = "Report Finding"
			},
			rule: RuleSlug,
		},
		{
			name: "missing title",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Title = ""
			},
			rule: RuleSchema,
		},
		{
			name: "bad field name",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Fields[0].Name = "Bad Name"
			},
			rule: RuleSchema,
		},
		{
			name: "reserved field name",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Fields[0].Name = "title"
			},
			rule: RuleSchema,
		},
		{
			name: "duplicate field",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Fields = append(typ.Fields, typ.Fields[0])
			},
			rule: RuleSchema,
		},
		{
			name: "unknown field kind",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Fields[0].Type = "object"
			},
			rule: RuleSchema,
		},
		{
			name: "enum without values",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Fields[0].Values = nil
			},
			rule: RuleSchema,
		},
		{
			name: "duplicate enum value",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Fields[0].Values = append(typ.Fields[0].Values, "high")
			},
			rule: RuleSchema,
		},
		{
			name: "bad field pattern",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Fields[6].Pattern = "["
			},
			rule: RuleSchema,
		},
		{
			name: "min greater than max",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Fields[5].Min = floatPtr(11)
			},
			rule: RuleSchema,
		},
		{
			name: "min on a string",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Fields[1].Min = floatPtr(1)
			},
			rule: RuleSchema,
		},
		{
			name: "non-integer list max",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Fields[4].Max = floatPtr(1.5)
			},
			rule: RuleSchema,
		},
		{
			name: "list of unsupported kind",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Fields[4].Of = FieldNumber
			},
			rule: RuleSchema,
		},
		{
			name: "bad enum default",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Fields[0].Default = json.RawMessage(`"urgent"`)
			},
			rule: RuleSchema,
		},
		{
			name: "json renderer",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Renderers["json"] = Renderer{Template: "x"}
			},
			rule: RuleSchema,
		},
		{
			name: "custom renderer without template",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Renderers["navi"] = Renderer{Scope: ScopeEntry}
			},
			rule: RuleSchema,
		},
		{
			name: "default format missing",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.DefaultFormat = "html"
			},
			rule: RuleSchema,
		},
		{
			name: "relation target missing",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Relations[0].TargetTypes = []string{"missing-type"}
			},
			rule: RuleSchema,
		},
		{
			name: "duplicate relation",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Relations = append(typ.Relations, typ.Relations[0])
			},
			rule: RuleSchema,
		},
		{
			name: "unregistered key",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Keys = append(typ.Keys, KeyBinding{Name: "nuclei.template_id"})
			},
			rule: RuleKey,
		},
		{
			name: "duplicate key binding",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Keys = append(typ.Keys, KeyBinding{Name: "cve"})
			},
			rule: RuleKey,
		},
		{
			name: "bad check set name",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Checks.Set = "Bad Set"
			},
			rule: RuleSchema,
		},
		{
			name: "unknown type member",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Extra = map[string]json.RawMessage{"bogus": json.RawMessage("1")}
			},
			rule: RuleSchema,
		},
		{
			name: "unknown field option",
			mutate: func(typ *Type, _ *MapWorld) {
				typ.Fields[0].Extra = map[string]json.RawMessage{"bogus": json.RawMessage("1")}
			},
			rule: RuleSchema,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			typ := fixtureType()
			w := fixtureWorld()
			test.mutate(typ, w)
			p := ValidateType(typ, w)
			if !hasRule(p, test.rule) {
				t.Fatalf("problems = %#v, want rule %q", p, test.rule)
			}
		})
	}
}

func TestFieldHelpers(t *testing.T) {
	if got := (Field{Name: "proof_of_concept"}).LabelText(); got != "Proof Of Concept" {
		t.Fatalf("LabelText = %q", got)
	}
	if got := (Field{Name: "x", Label: "Ex"}).LabelText(); got != "Ex" {
		t.Fatalf("LabelText = %q", got)
	}
	if got := (Field{Type: FieldList}).OfKind(); got != FieldString {
		t.Fatalf("OfKind = %q", got)
	}
	if !(Relation{}).AllowsMultiple() {
		t.Fatal("Relation default should allow multiple")
	}
	if (Relation{Multiple: boolPtr(false)}).AllowsMultiple() {
		t.Fatal("Relation multiple=false allowed multiple")
	}
	if !(CheckBinding{}).Inherits() {
		t.Fatal("CheckBinding default should inherit")
	}
}

func TestTypeRev(t *testing.T) {
	a := fixtureType()
	b := fixtureType()
	// Rebuild the renderer map in a different insertion order.
	b.Renderers = map[string]Renderer{}
	b.Renderers["text"] = Renderer{Scope: ScopeEntry}
	b.Renderers["markdown"] = Renderer{Scope: ScopeEntry}
	ra, err := ComputeTypeRev(a)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := ComputeTypeRev(b)
	if err != nil {
		t.Fatal(err)
	}
	if ra != rb {
		t.Fatalf("renderer map order changed rev: %s != %s", ra, rb)
	}
	b.Fields[0], b.Fields[1] = b.Fields[1], b.Fields[0]
	rc, err := ComputeTypeRev(b)
	if err != nil {
		t.Fatal(err)
	}
	if ra == rc {
		t.Fatal("field order did not change the type rev")
	}
}

func TestKeyDefValidation(t *testing.T) {
	valid := fixtureKeyDefs()[0]
	mustNoErrors(t, ValidateKeyDef(valid))
	tests := []struct {
		name   string
		mutate func(*KeyDef)
		rule   string
	}{
		{"bad name", func(k *KeyDef) { k.Name = "Nessus Plugin" }, RuleKey},
		{"bad input", func(k *KeyDef) { k.Input = "a..b" }, RuleKey},
		{"bad normalize", func(k *KeyDef) { k.Normalize = "fold" }, RuleSchema},
		{"bad pattern", func(k *KeyDef) { k.Pattern = "[" }, RuleKey},
		{"unknown member", func(k *KeyDef) { k.Extra = map[string]json.RawMessage{"bogus": json.RawMessage("1")} }, RuleSchema},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			k := *valid
			test.mutate(&k)
			if p := ValidateKeyDef(&k); !hasRule(p, test.rule) {
				t.Fatalf("problems = %#v, want rule %q", p, test.rule)
			}
		})
	}
	if _, err := ComputeKeyRev(valid); err != nil || !strings.HasPrefix(mustKeyRev(t, valid), "sha256:") {
		t.Fatalf("ComputeKeyRev failed")
	}
}

func mustKeyRev(t *testing.T, k *KeyDef) string {
	t.Helper()
	rev, err := ComputeKeyRev(k)
	if err != nil {
		t.Fatal(err)
	}
	return rev
}
