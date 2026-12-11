package render

import (
	"strings"
	"testing"
)

func TestParseTypeYAMLUnknownKeys(t *testing.T) {
	if _, err := ParseTypeYAML([]byte("name: x\ntitle: X\nbogus: true\n")); err == nil {
		t.Fatal("accepted unknown top-level key")
	}
	if _, err := ParseTypeYAML([]byte("name: x\ntitle: X\nfields: []\nrender:\n  navi:\n    bogus: true\n")); err == nil {
		t.Fatal("accepted unknown renderer member")
	}
	if _, err := ParseTypeYAML([]byte("name: x\ntitle: X\nfields: []\n---\nname: y\n")); err == nil {
		t.Fatal("accepted multiple YAML documents")
	}
}

func TestParseTypeYAMLDefaultsAndLists(t *testing.T) {
	data := []byte(`
name: example
title: Example
fields:
  - name: count
    type: number
    default: 3.5
  - name: refs
    type: list
    of: string
    default: [a, b]
render:
  default: navi
  navi:
    scope: entry
    template: "{{ .entry.title }}"
checks:
  inherit: false
  set: minimal
`)
	typ, err := ParseTypeYAML(data)
	if err != nil {
		t.Fatal(err)
	}
	if typ.DefaultFormat != "navi" || typ.Renderers["navi"].Template == "" {
		t.Fatalf("renderers = %#v default=%q", typ.Renderers, typ.DefaultFormat)
	}
	if typ.Checks.Inherits() {
		t.Fatal("checks inherit = true")
	}
	if len(typ.Fields) != 2 || string(typ.Fields[0].Default) == "" || string(typ.Fields[1].Default) == "" {
		t.Fatalf("fields = %#v", typ.Fields)
	}
	encoded, err := EncodeTypeYAML(typ)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseTypeYAML(encoded)
	if err != nil {
		t.Fatalf("%v\n%s", err, encoded)
	}
	if !strings.Contains(string(encoded), "default: navi") {
		t.Fatalf("encoded YAML lost default format:\n%s", encoded)
	}
	if typ.Checks.Set != again.Checks.Set {
		t.Fatalf("checks changed: %#v -> %#v", typ.Checks, again.Checks)
	}
}

func TestTypeYAMLExtrasRoundTrip(t *testing.T) {
	data := []byte(`
name: example
title: Example
x-type-note: kept
fields:
  - name: body
    type: text
    x-field-note: {nested: true}
keys:
  - name: cve
    x-key-note: 1
relations:
  - name: related
    x-relation-note: rel
render:
  markdown:
    scope: entry
    x-render-note: md
emit:
  - name: finding
    kind: finding
    template: '{"kind":"finding"}'
    x-emit-note: [a, b]
checks:
  inherit: true
  x-checks-note: checks
`)
	typ, err := ParseTypeYAML(data)
	if err != nil {
		t.Fatal(err)
	}
	if string(typ.Extra["x-type-note"]) != `"kept"` {
		t.Fatalf("type extras = %v", typ.Extra)
	}
	if string(typ.Fields[0].Extra["x-field-note"]) != `{"nested":true}` {
		t.Fatalf("field extras = %v", typ.Fields[0].Extra)
	}
	if string(typ.Keys[0].Extra["x-key-note"]) != `1` {
		t.Fatalf("key extras = %v", typ.Keys[0].Extra)
	}
	if string(typ.Relations[0].Extra["x-relation-note"]) != `"rel"` {
		t.Fatalf("relation extras = %v", typ.Relations[0].Extra)
	}
	if string(typ.Renderers["markdown"].Extra["x-render-note"]) != `"md"` {
		t.Fatalf("renderer extras = %v", typ.Renderers["markdown"].Extra)
	}
	if string(typ.Emits[0].Extra["x-emit-note"]) != `["a","b"]` {
		t.Fatalf("emit extras = %v", typ.Emits[0].Extra)
	}
	if string(typ.Checks.Extra["x-checks-note"]) != `"checks"` {
		t.Fatalf("checks extras = %v", typ.Checks.Extra)
	}

	encoded, err := EncodeTypeYAML(typ)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseTypeYAML(encoded)
	if err != nil {
		t.Fatalf("%v\n%s", err, encoded)
	}
	if string(again.Extra["x-type-note"]) != `"kept"` ||
		string(again.Fields[0].Extra["x-field-note"]) != `{"nested":true}` ||
		string(again.Renderers["markdown"].Extra["x-render-note"]) != `"md"` ||
		string(again.Emits[0].Extra["x-emit-note"]) != `["a","b"]` ||
		string(again.Checks.Extra["x-checks-note"]) != `"checks"` {
		t.Fatalf("extras did not round-trip:\n%s", encoded)
	}
}

func TestTypeYAMLRejectsNonExtraUnknownNested(t *testing.T) {
	if _, err := ParseTypeYAML([]byte("name: x\ntitle: X\nfields:\n  - name: body\n    type: text\n    bogus: true\n")); err == nil {
		t.Fatal("accepted an unknown field member")
	}
	if _, err := ParseTypeYAML([]byte("name: x\ntitle: X\nfields:\n  - name: body\n    type: text\n    x-ok: true\n")); err != nil {
		t.Fatalf("rejected an x-* field member: %v", err)
	}
}
