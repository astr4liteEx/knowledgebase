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
