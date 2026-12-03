package domain

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestEntryValidationRules(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Entry, *MapWorld)
		rule   string
	}{
		{
			name: "unknown content field",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Content["bogus"] = "value"
			},
			rule: RuleSchema,
		},
		{
			name: "wrong field kind",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Content["severity"] = 42
			},
			rule: RuleSchema,
		},
		{
			name: "missing required field",
			mutate: func(e *Entry, _ *MapWorld) {
				delete(e.Content, "description")
			},
			rule: RuleSchema,
		},
		{
			name: "bad enum value",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Content["severity"] = "urgent"
			},
			rule: RuleSchema,
		},
		{
			name: "bad string pattern",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Content["ref"] = "not-a-ref"
			},
			rule: RuleSchema,
		},
		{
			name: "over the tag limit",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Tags = make([]string, MaxTags+1)
				for i := range e.Tags {
					e.Tags[i] = fmt.Sprintf("tag-%02d", i)
				}
			},
			rule: RuleLimit,
		},
		{
			name: "over the key value limit",
			mutate: func(e *Entry, _ *MapWorld) {
				values := make([]string, MaxKeyValues+1)
				for i := range values {
					values[i] = fmt.Sprintf("%03d", i)
				}
				e.Keys["nessus.plugin_id"] = values
			},
			rule: RuleLimit,
		},
		{
			name: "over the link limit",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Links = make([]Link, MaxLinks+1)
				for i := range e.Links {
					e.Links[i] = Link{Relation: "related", Target: fixtureOtherID}
				}
			},
			rule: RuleLimit,
		},
		{
			name: "self link",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Links = []Link{{Relation: "related", Target: e.ID}}
			},
			rule: RuleLink,
		},
		{
			name: "undeclared relation",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Links = []Link{{Relation: "supersedes", Target: fixtureOtherID}}
			},
			rule: RuleLink,
		},
		{
			name: "missing link target",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Links = []Link{{Relation: "related", Target: fixtureNewID}}
			},
			rule: RuleLink,
		},
		{
			name: "bad key value",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Keys["nessus.plugin_id"] = []string{"abc"}
			},
			rule: RuleKey,
		},
		{
			name: "missing required key",
			mutate: func(e *Entry, _ *MapWorld) {
				delete(e.Keys, "cve")
			},
			rule: RuleKey,
		},
		{
			name: "unnormalised key value",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Keys["cve"] = []string{"cve-2024-1234"}
			},
			rule: RuleKey,
		},
		{
			name: "unnormalised tag",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Tags = append(e.Tags, "XSS")
			},
			rule: RuleSchema,
		},
		{
			name: "duplicate tag",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Tags = append(e.Tags, "xss")
			},
			rule: RuleSchema,
		},
		{
			name: "unknown top-level member",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Extra = map[string]json.RawMessage{"bogus": json.RawMessage("1")}
			},
			rule: RuleSchema,
		},
		{
			name: "bad status",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Status = "archived"
			},
			rule: RuleSchema,
		},
		{
			name: "bad timestamp",
			mutate: func(e *Entry, _ *MapWorld) {
				e.UpdatedAt = "2026-11-28 12:00:00"
			},
			rule: RuleSchema,
		},
		{
			name: "title over the limit",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Title = strings.Repeat("t", MaxTitleChars+1)
			},
			rule: RuleLimit,
		},
		{
			name: "summary over the limit",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Summary = strings.Repeat("s", MaxSummaryBytes+1)
			},
			rule: RuleLimit,
		},
		{
			name: "field over the limit",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Content["description"] = strings.Repeat("d", MaxFieldValueBytes+1)
			},
			rule: RuleLimit,
		},
		{
			name: "duplicate slug",
			mutate: func(e *Entry, _ *MapWorld) {
				e.ID = fixtureNewID
				e.Slug = "reflected-xss"
				e.Rev = ""
				e.CreatedAt = ""
				e.UpdatedAt = ""
			},
			rule: RuleSlug,
		},
		{
			name: "list item is not a string",
			mutate: func(e *Entry, _ *MapWorld) {
				e.Content["references"] = []any{"https://example.test/a", 7}
			},
			rule: RuleSchema,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			e := cloneEntry(fixtureEntry())
			w := fixtureWorld()
			test.mutate(e, w)
			p := ValidateEntry(e, w)
			if !hasRule(p, test.rule) {
				t.Fatalf("problems = %#v, want rule %q", p, test.rule)
			}
		})
	}
}

func TestKeyValueLimit(t *testing.T) {
	values := make([]string, MaxKeyValues+1)
	for i := range values {
		values[i] = fmt.Sprint(100000 + i)
	}
	for _, count := range []int{100, 101, 1000, MaxKeyValues, MaxKeyValues + 1} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			e := cloneEntry(fixtureEntry())
			e.Keys["nessus.plugin_id"] = values[:count]
			problems := ValidateEntry(e, fixtureWorld())
			if count <= MaxKeyValues {
				mustNoErrors(t, problems)
			} else if !hasRule(problems, RuleLimit) {
				t.Fatalf("accepted %d values: %#v", count, problems)
			}
		})
	}
	// Raising the count limit does not relax validation of individual values.
	e := cloneEntry(fixtureEntry())
	e.Keys["nessus.plugin_id"] = append([]string(nil), values[:1000]...)
	e.Keys["nessus.plugin_id"][999] = "not-a-plugin-id"
	if problems := ValidateEntry(e, fixtureWorld()); !hasRule(problems, RuleKey) {
		t.Fatalf("accepted invalid value in a large list: %#v", problems)
	}
}

func TestRelationCardinalityAndTargets(t *testing.T) {
	w := fixtureWorld()
	typ := w.Types["report-finding"]
	typ.Relations[0].Multiple = boolPtr(false)
	e := cloneEntry(fixtureEntry())
	e.Links = []Link{{Relation: "related", Target: fixtureOtherID}, {Relation: "related", Target: fixtureOtherID}}
	if p := ValidateEntry(e, w); !hasRule(p, RuleLink) {
		t.Fatalf("single-link relation: %#v", p)
	}

	typ.Relations[0].Multiple = boolPtr(true)
	typ.Relations[0].Required = true
	e = cloneEntry(fixtureEntry())
	if p := ValidateEntry(e, w); !hasRule(p, RuleLink) {
		t.Fatalf("required relation: %#v", p)
	}

	typ.Relations[0].Required = false
	typ.Relations[0].TargetTypes = []string{"report-finding"}
	note := &Type{Kind: KindType, SchemaVersion: SchemaVersion, Name: "note", Title: "Note", Fields: []Field{{Name: "body", Type: FieldText}}}
	w.AddType(note)
	target := &Entry{
		Kind: KindEntry, SchemaVersion: SchemaVersion, ID: fixtureNewID, Type: "note", Slug: "some-note",
		Title: "Some note", Content: map[string]any{"body": "text"}, Status: StatusPublished,
		CreatedAt: fixtureTime, UpdatedAt: fixtureTime,
	}
	target.Rev, _ = ComputeRev(target)
	w.AddEntry(target)
	e = cloneEntry(fixtureEntry())
	e.Links = []Link{{Relation: "related", Target: fixtureNewID}}
	if p := ValidateEntry(e, w); !hasRule(p, RuleLink) {
		t.Fatalf("wrong target type: %#v", p)
	}
}

func TestDeletedTargetIsRefused(t *testing.T) {
	w := fixtureWorld()
	tombstone := cloneEntry(fixtureOtherEntry())
	tombstone.Status = StatusDeleted
	w.AddEntry(tombstone)
	e := cloneEntry(fixtureEntry())
	e.Links = []Link{{Relation: "related", Target: fixtureOtherID}}
	if p := ValidateEntry(e, w); !hasRule(p, RuleLink) {
		t.Fatalf("deleted target: %#v", p)
	}
}

func TestNormalizeEntry(t *testing.T) {
	e := cloneEntry(fixtureEntry())
	e.Tags = []string{" XSS ", "web", "xss"}
	e.Keys["cve"] = []string{"cve-2024-1234", "CVE-2024-1234"}
	e.Links = []Link{{Relation: "related", Target: fixtureOtherID}, {Relation: "related", Target: fixtureNewID}}
	normal := NormalizeEntry(e, fixtureWorld())
	if got, want := fmt.Sprint(normal.Tags), fmt.Sprint([]string{"web", "xss"}); got != want {
		t.Errorf("tags = %s, want %s", got, want)
	}
	if got, want := fmt.Sprint(normal.Keys["cve"]), fmt.Sprint([]string{"CVE-2024-1234"}); got != want {
		t.Errorf("cve = %s, want %s", got, want)
	}
	if normal.Links[0].Target != fixtureOtherID {
		t.Errorf("links not sorted: %v", normal.Links)
	}
	// The original is unchanged.
	if len(e.Keys["cve"]) != 2 || len(e.Tags) != 3 {
		t.Errorf("NormalizeEntry mutated its input: %#v", e)
	}
}

func TestXFieldsSurviveRoundTrip(t *testing.T) {
	e := cloneEntry(fixtureEntry())
	e.Extra = map[string]json.RawMessage{"x-owner": json.RawMessage(`"team-blue"`)}
	e.Content["x-note"] = map[string]any{"source": "test", "score": json.Number("1.0")}
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var round Entry
	if err := json.Unmarshal(data, &round); err != nil {
		t.Fatal(err)
	}
	if string(round.Extra["x-owner"]) != `"team-blue"` {
		t.Fatalf("x-owner = %s", round.Extra["x-owner"])
	}
	nested, ok := round.Content["x-note"].(map[string]any)
	if !ok || nested["source"] != "test" {
		t.Fatalf("x-note = %#v", round.Content["x-note"])
	}
	revBefore, err := ComputeRev(e)
	if err != nil {
		t.Fatal(err)
	}
	revAfter, err := ComputeRev(&round)
	if err != nil {
		t.Fatal(err)
	}
	if revBefore != revAfter {
		t.Fatalf("rev changed across round trip: %s != %s", revBefore, revAfter)
	}
	mustNoErrors(t, ValidateEntry(&round, fixtureWorld()))

	// Unknown non-x members are preserved but fail structural validation.
	raw := `{"kind":"kb-entry","schema_version":1,"id":"` + fixtureEntryID + `","type":"report-finding","slug":"reflected-xss","title":"T","content":{},"tags":[],"keys":{},"links":[],"bogus":1}`
	var bad Entry
	if err := json.Unmarshal([]byte(raw), &bad); err != nil {
		t.Fatal(err)
	}
	if string(bad.Extra["bogus"]) != "1" {
		t.Fatalf("bogus member not preserved: %#v", bad.Extra)
	}
	if p := ValidateEntry(&bad, fixtureWorld()); !hasRule(p, RuleSchema) {
		t.Fatalf("unknown member accepted: %#v", p)
	}
}

func TestValidatePublishedEntryRev(t *testing.T) {
	e := fixtureEntry()
	mustNoErrors(t, ValidatePublishedEntry(e, fixtureWorld()))
	bad := cloneEntry(e)
	bad.Title = "A different title"
	if p := ValidatePublishedEntry(bad, fixtureWorld()); !hasRule(p, RuleRev) {
		t.Fatalf("stale rev accepted: %#v", p)
	}
}
