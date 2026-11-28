package domain

import (
	"bytes"
	"encoding/json"
	"testing"
)

func FuzzEntryCanonical(f *testing.F) {
	f.Add([]byte(`{"kind":"kb-entry","schema_version":1,"id":"` + fixtureEntryID + `","type":"report-finding","slug":"reflected-xss","title":"T","content":{"x-note":1},"tags":["xss"],"keys":{},"links":[]}`))
	f.Add([]byte(`{"kind":"kb-entry","schema_version":1,"id":"` + fixtureOtherID + `","type":"report-finding","slug":"other","title":"T","content":{"cvss":1.0},"tags":[],"keys":{},"links":[]}`))
	f.Add([]byte(`{"kind":"kb-entry"}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var e Entry
		if err := json.Unmarshal(data, &e); err != nil {
			return
		}
		first, err := e.CanonicalBytes()
		if err != nil {
			return
		}
		second, err := e.CanonicalBytes()
		if err != nil {
			t.Fatalf("second canonical encoding failed: %v", err)
		}
		if !bytes.Equal(first, second) {
			t.Fatalf("canonical bytes are not deterministic")
		}
		var round Entry
		if err := json.Unmarshal(first, &round); err != nil {
			t.Fatalf("canonical bytes do not decode: %v\n%s", err, first)
		}
		rev1, err := ComputeRev(&e)
		if err != nil {
			t.Fatalf("ComputeRev: %v", err)
		}
		rev2, err := ComputeRev(&round)
		if err != nil {
			t.Fatalf("ComputeRev(round): %v", err)
		}
		if rev1 != rev2 {
			t.Fatalf("rev changed across canonical round trip")
		}
		_ = ValidateEntry(&e, fixtureWorld())
	})
}

func FuzzFieldKinds(f *testing.F) {
	for _, seed := range []struct {
		kind string
		data string
	}{
		{"string", `"text"`},
		{"text", `"multi\nline"`},
		{"markdown", `"# heading"`},
		{"number", `1.5`},
		{"bool", `true`},
		{"enum", `"high"`},
		{"list", `["a","b"]`},
	} {
		f.Add(seed.kind, []byte(seed.data))
	}
	f.Fuzz(func(t *testing.T, kind string, data []byte) {
		var value any
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if err := dec.Decode(&value); err != nil {
			return
		}
		field := Field{Name: "f", Type: FieldType(kind)}
		if kind == string(FieldEnum) {
			field.Values = []string{"high", "low"}
		}
		var p Problems
		validateFieldValue(&field, value, "", &p)
	})
}
