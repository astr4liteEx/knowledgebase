package seed

import (
	"bytes"
	"sort"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/render"
)

func TestKeys(t *testing.T) {
	keys, err := Keys()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 6 {
		t.Fatalf("got %d keys, want 6", len(keys))
	}
	var names []string
	for _, key := range keys {
		names = append(names, key.Name)
		if p := domain.ValidateKeyDef(key); p.HasErrors() {
			t.Fatalf("%s: %v", key.Name, p)
		}
	}
	sort.Strings(names)
	want := []string{"cve", "cwe", "finding", "mitre.attack_id", "nessus.plugin_id", "nuclei.template_id"}
	if !equalStrings(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
}

func TestTypesParseAndRoundTrip(t *testing.T) {
	types, err := Types()
	if err != nil {
		t.Fatal(err)
	}
	if len(types) != 4 {
		t.Fatalf("got %d types, want 4", len(types))
	}
	names := make([]string, 0, len(types))
	for _, typ := range types {
		names = append(names, typ.Name)
		before, err := typ.CanonicalBytes()
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := render.EncodeTypeYAML(typ)
		if err != nil {
			t.Fatalf("%s encode: %v", typ.Name, err)
		}
		parsed, err := render.ParseTypeYAML(encoded)
		if err != nil {
			t.Fatalf("%s parse: %v\n%s", typ.Name, err, encoded)
		}
		after, err := parsed.CanonicalBytes()
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatalf("%s changed across YAML round trip\nbefore: %s\nafter:  %s\n%s", typ.Name, before, after, encoded)
		}
	}
	sort.Strings(names)
	want := []string{"command", "note", "report-finding", "report-page"}
	if !equalStrings(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
