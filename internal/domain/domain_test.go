package domain

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	fixtureEntryID  = "kb_01arz3ndektsv4rrffq69g5fav"
	fixtureOtherID  = "kb_01arz3ndektsv4rrffq69g5faw"
	fixtureNewID    = "kb_01arz3ndektsv4rrffq69g5fax"
	fixtureChangeID = "chg_01arz3ndektsv4rrffq69g5fav"
	fixtureTime     = "2026-11-28T12:00:00Z"
)

func floatPtr(v float64) *float64 { return &v }
func boolPtr(v bool) *bool        { return &v }

func fixtureKeyDefs() []*KeyDef {
	return []*KeyDef{
		{
			Kind: KindKey, SchemaVersion: SchemaVersion,
			Name: "nessus.plugin_id", Title: "Nessus plugin ID",
			Input: "plugin_id", Normalize: NormalizeTrim, Pattern: `^[0-9]+$`,
		},
		{
			Kind: KindKey, SchemaVersion: SchemaVersion,
			Name: "cve", Title: "CVE",
			Input: "cve", Normalize: NormalizeUpper, Pattern: `^CVE-[0-9]{4}-[0-9]{4,}$`,
		},
	}
}

func fixtureType() *Type {
	return &Type{
		Kind: KindType, SchemaVersion: SchemaVersion,
		Name: "report-finding", Title: "Report finding", Group: "Reports",
		Description: "A reusable finding body.",
		Fields: []Field{
			{Name: "severity", Label: "Severity", Type: FieldEnum, Required: true,
				Values: []string{"critical", "high", "medium", "low", "info"}},
			{Name: "description", Label: "Description", Type: FieldMarkdown, Required: true},
			{Name: "remediation", Label: "Remediation", Type: FieldMarkdown, Required: true},
			{Name: "poc", Label: "Proof of concept", Type: FieldMarkdown},
			{Name: "references", Label: "References", Type: FieldList, Of: FieldString, Max: floatPtr(50)},
			{Name: "cvss", Label: "CVSS", Type: FieldNumber, Min: floatPtr(0), Max: floatPtr(10)},
			{Name: "ref", Label: "Reference ID", Type: FieldString, Pattern: `^REF-[0-9]+$`},
			{Name: "verified", Label: "Verified", Type: FieldBool},
		},
		Keys: []KeyBinding{
			{Name: "nessus.plugin_id"},
			{Name: "cve", Required: true},
		},
		Relations: []Relation{
			{Name: "related", Label: "Related entries", Multiple: boolPtr(true)},
		},
		Renderers: map[string]Renderer{
			"markdown": {Scope: ScopeEntry},
			"text":     {Scope: ScopeEntry},
		},
		Emits: []Emit{
			{Name: "finding", Kind: "finding", Description: "An report finding.", Template: `{"kind":"finding"}`},
		},
		Checks: CheckBinding{Inherit: boolPtr(true), Set: "full"},
	}
}

func fixtureEntry() *Entry {
	e := &Entry{
		Kind: KindEntry, SchemaVersion: SchemaVersion,
		ID: fixtureEntryID, Type: "report-finding", Slug: "reflected-xss",
		Title:   "Reflected cross-site scripting",
		Summary: "User input is reflected without escaping.",
		Content: map[string]any{
			"severity":    "high",
			"description": "A reflected cross-site scripting issue.",
			"remediation": "Encode output for the correct context.",
			"poc":         "<script>alert(1)</script>",
			"references":  []any{"https://example.test/advisory"},
			"cvss":        json.Number("7.5"),
			"ref":         "REF-1234",
			"verified":    true,
		},
		Tags:      []string{"web", "xss"},
		Keys:      map[string][]string{"nessus.plugin_id": {"12345"}, "cve": {"CVE-2024-1234"}},
		CreatedAt: fixtureTime,
		UpdatedAt: fixtureTime,
		Status:    StatusPublished,
	}
	rev, err := ComputeRev(e)
	if err != nil {
		panic(err)
	}
	e.Rev = rev
	return e
}

func fixtureOtherEntry() *Entry {
	e := &Entry{
		Kind: KindEntry, SchemaVersion: SchemaVersion,
		ID: fixtureOtherID, Type: "report-finding", Slug: "smb-signing-disabled",
		Title: "SMB signing not required",
		Content: map[string]any{
			"severity":    "medium",
			"description": "The SMB service does not require signing.",
			"remediation": "Require SMB signing.",
		},
		Tags:      []string{"smb"},
		Keys:      map[string][]string{"nessus.plugin_id": {"67890"}, "cve": {"CVE-2024-5678"}},
		CreatedAt: fixtureTime,
		UpdatedAt: fixtureTime,
		Status:    StatusPublished,
	}
	rev, err := ComputeRev(e)
	if err != nil {
		panic(err)
	}
	e.Rev = rev
	return e
}

func fixtureWorld() *MapWorld {
	w := NewMapWorld()
	w.AddType(fixtureType())
	for _, k := range fixtureKeyDefs() {
		w.AddKey(k)
	}
	w.AddEntry(fixtureEntry())
	w.AddEntry(fixtureOtherEntry())
	return w
}

func cloneEntry(e *Entry) *Entry {
	out := *e
	out.Tags = append([]string(nil), e.Tags...)
	out.Links = append([]Link(nil), e.Links...)
	out.Keys = make(map[string][]string, len(e.Keys))
	for name, values := range e.Keys {
		out.Keys[name] = append([]string(nil), values...)
	}
	if e.Content != nil {
		out.Content = make(map[string]any, len(e.Content))
		for name, value := range e.Content {
			out.Content[name] = value
		}
	}
	out.Extra = nil
	return &out
}

func mustNoErrors(t *testing.T, p Problems) {
	t.Helper()
	if p.HasErrors() {
		t.Fatalf("unexpected problems: %#v", p)
	}
}

func hasRule(p Problems, rule string) bool {
	return len(p.ByRule(rule)) > 0
}

func TestFixtureIsValid(t *testing.T) {
	w := fixtureWorld()
	mustNoErrors(t, ValidateType(fixtureType(), w))
	mustNoErrors(t, ValidateEntry(fixtureEntry(), w))
	mustNoErrors(t, ValidateEntry(fixtureOtherEntry(), w))
	for _, k := range fixtureKeyDefs() {
		mustNoErrors(t, ValidateKeyDef(k))
	}
}

func TestIDs(t *testing.T) {
	now := mustTime(t, fixtureTime)
	entropy := strings.NewReader(strings.Repeat("\x01", 20))
	id, err := NewEntryIDAt(now, entropy)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(id, EntryIDPrefix) || !IsEntryID(id) {
		t.Fatalf("bad entry id %q", id)
	}
	gotTime, _, err := DecodeULID(strings.TrimPrefix(id, EntryIDPrefix))
	if err != nil {
		t.Fatal(err)
	}
	if gotTime.UnixMilli() != now.UnixMilli() {
		t.Fatalf("decoded time = %s, want %s", gotTime, now)
	}
	changeID, err := NewChangeIDAt(now, strings.NewReader(strings.Repeat("\x02", 20)))
	if err != nil {
		t.Fatal(err)
	}
	if !IsChangeID(changeID) {
		t.Fatalf("bad change id %q", changeID)
	}
	for _, bad := range []string{
		"kb_", "kb_01arz3ndektsv4rrffq69g5fa", // short
		"kb_01arz3ndektsv4rrffq69g5favv", // long
		"kb_01arz3ndektsv4rrffq69g5fao",  // o is not in the alphabet
		"kb_81arz3ndektsv4rrffq69g5fav",  // timestamp exceeds 48 bits
		"chg_01arz3ndektsv4rrffq69g5fav",
	} {
		if IsEntryID(bad) {
			t.Errorf("IsEntryID(%q) = true", bad)
		}
	}
	if IsChangeID(fixtureChangeID) == false {
		t.Errorf("IsChangeID(%q) = false", fixtureChangeID)
	}
}

func mustTime(t *testing.T, s string) (out time.Time) {
	t.Helper()
	out, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSlugify(t *testing.T) {
	tests := map[string]string{
		"Reflected XSS!":       "reflected-xss",
		"SMB signing disabled": "smb-signing-disabled",
		"  leading space ":     "leading-space",
		"already-hyphenated":   "already-hyphenated",
		"under_score":          "under-score",
		"a":                    "a",
		"":                     "",
		"---":                  "",
		"café":                 "caf",
		"one two  three":       "one-two-three",
	}
	for in, want := range tests {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Slugify(strings.Repeat("a", 100)); len(got) != 64 {
		t.Errorf("long slug has %d chars, want 64", len(got))
	}
}

func TestNormalizeTags(t *testing.T) {
	got := NormalizeTags([]string{" XSS ", "web", "xss", "", "  "})
	want := []string{"web", "xss"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("NormalizeTags = %v, want %v", got, want)
	}
	if got := NormalizeTag("foo  bar\tbaz"); got != "foo-bar-baz" {
		t.Fatalf("NormalizeTag = %q", got)
	}
	if got := NormalizeTag("Mixed_Case"); got != "mixed_case" {
		t.Fatalf("NormalizeTag = %q", got)
	}
}

func TestProblemEntryPointersAreRealEntryIDs(t *testing.T) {
	typ := fixtureType()
	typ.Title = ""
	for _, prob := range ValidateType(typ, fixtureWorld()) {
		if prob.XKBEntry != "" {
			t.Fatalf("type problem points at entry %q: %#v", prob.XKBEntry, prob)
		}
	}
	c := baseChange()
	c.Message = ""
	for _, prob := range ValidateChange(c, fixtureWorld()) {
		if prob.XKBEntry != "" {
			t.Fatalf("change problem points at entry %q: %#v", prob.XKBEntry, prob)
		}
	}
	e := cloneEntry(fixtureEntry())
	e.Content["bogus"] = "x"
	found := false
	for _, prob := range ValidateEntry(e, fixtureWorld()) {
		if prob.Rule == RuleSchema && prob.XKBEntry == fixtureEntryID && prob.XKBField == "content.bogus" {
			found = true
		}
	}
	if !found {
		t.Fatal("entry problem lacks x-kb-entry and x-kb-field")
	}
}

func TestKeyNormalization(t *testing.T) {
	plugin := fixtureKeyDefs()[0]
	cve := fixtureKeyDefs()[1]
	if got := NormalizeKeyValue(plugin, " 12345 "); got != "12345" {
		t.Fatalf("trim = %q", got)
	}
	if got := NormalizeKeyValue(cve, " cve-2024-1234 "); got != "CVE-2024-1234" {
		t.Fatalf("upper = %q", got)
	}
	if got := NormalizeKeyValue(&KeyDef{Normalize: NormalizeNone}, " x "); got != " x " {
		t.Fatalf("none = %q", got)
	}
	normal, p := ValidateKeyValue(plugin, "abc")
	if normal != "abc" || !hasRule(p, RuleKey) {
		t.Fatalf("bad plugin value: normal=%q problems=%v", normal, p)
	}
	if _, p := ValidateKeyValue(plugin, " 123 "); p.HasErrors() {
		t.Fatalf("valid plugin value: %v", p)
	}
	if _, p := ValidateKeyValue(plugin, "  "); !hasRule(p, RuleKey) {
		t.Fatalf("empty key value: %v", p)
	}
}

func TestCanonicalRevIgnoresInsertionOrder(t *testing.T) {
	first := `{
		"kind":"kb-entry","schema_version":1,
		"id":"` + fixtureEntryID + `","type":"report-finding","slug":"reflected-xss",
		"title":"Reflected cross-site scripting","summary":"User input is reflected without escaping.",
		"content":{"verified":true,"cvss":7.5,"ref":"REF-1234","poc":"<script>alert(1)</script>","references":["https://example.test/advisory"],"description":"A reflected cross-site scripting issue.","remediation":"Encode output for the correct context.","severity":"high"},
		"tags":["xss","web"],
		"keys":{"cve":["CVE-2024-1234"],"nessus.plugin_id":["12345"]},
		"links":[],
		"created_at":"` + fixtureTime + `","updated_at":"` + fixtureTime + `","status":"published"
	}`
	second := `{
		"status":"published","updated_at":"` + fixtureTime + `","created_at":"` + fixtureTime + `",
		"links":[],"keys":{"nessus.plugin_id":["12345"],"cve":["CVE-2024-1234"]},
		"tags":["web","xss"],
		"content":{"severity":"high","description":"A reflected cross-site scripting issue.","remediation":"Encode output for the correct context.","poc":"<script>alert(1)</script>","references":["https://example.test/advisory"],"cvss":7.5,"ref":"REF-1234","verified":true},
		"summary":"User input is reflected without escaping.","title":"Reflected cross-site scripting",
		"slug":"reflected-xss","type":"report-finding","id":"` + fixtureEntryID + `",
		"schema_version":1,"kind":"kb-entry"
	}`
	var a, b Entry
	if err := json.Unmarshal([]byte(first), &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(second), &b); err != nil {
		t.Fatal(err)
	}
	ra, err := ComputeRev(&a)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := ComputeRev(&b)
	if err != nil {
		t.Fatal(err)
	}
	if ra != rb {
		t.Fatalf("revs differ: %s != %s", ra, rb)
	}
	if a.Rev != "" || b.Rev != "" {
		t.Fatalf("rev leaked into canonical input: %q %q", a.Rev, b.Rev)
	}
}

func TestRevIgnoresMapInsertionOrder(t *testing.T) {
	a := cloneEntry(fixtureEntry())
	b := cloneEntry(fixtureEntry())
	a.Content = map[string]any{
		"severity":    "high",
		"description": "A reflected cross-site scripting issue.",
		"remediation": "Encode output for the correct context.",
		"cvss":        json.Number("7.5"),
	}
	b.Content = map[string]any{
		"cvss":        json.Number("7.5"),
		"remediation": "Encode output for the correct context.",
		"description": "A reflected cross-site scripting issue.",
		"severity":    "high",
	}
	a.Keys = map[string][]string{"cve": {"CVE-2024-1234"}, "nessus.plugin_id": {"12345"}}
	b.Keys = map[string][]string{"nessus.plugin_id": {"12345"}, "cve": {"CVE-2024-1234"}}
	ra, err := ComputeRev(a)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := ComputeRev(b)
	if err != nil {
		t.Fatal(err)
	}
	if ra != rb {
		t.Fatalf("map insertion order changed rev: %s != %s", ra, rb)
	}
}

func TestCanonicalMemberOrderAndExclusions(t *testing.T) {
	e := fixtureEntry()
	data, err := e.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if strings.Contains(s, `"rev"`) || strings.Contains(s, `"status"`) {
		t.Fatalf("canonical bytes contain rev or status: %s", s)
	}
	order := []string{
		`"kind":`, `"schema_version":`, `"id":`, `"type":`, `"slug":`,
		`"title":`, `"summary":`, `"content":`, `"tags":`, `"keys":`,
		`"links":`, `"created_at":`, `"updated_at":`,
	}
	last := -1
	for _, member := range order {
		i := strings.Index(s, member)
		if i < 0 {
			t.Fatalf("canonical bytes lack %s: %s", member, s)
		}
		if i < last {
			t.Fatalf("%s appears out of order: %s", member, s)
		}
		last = i
	}
}

func TestSchemaVersionCompatibility(t *testing.T) {
	if err := CheckSchemaVersion(KindEntry, 1); err != nil {
		t.Fatal(err)
	}
	if err := CheckSchemaVersion(KindEntry, 2); err == nil {
		t.Fatal("accepted schema_version 2")
	}
	if err := CheckSchemaVersion("knowledgebase-nope", 1); err == nil {
		t.Fatal("accepted unknown kind")
	}
	if !Compatible(KindChange, 1) || Compatible(KindChange, 2) {
		t.Fatal("Compatible is wrong")
	}
}

func TestForbiddenImports(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	forbidden := []string{"database/sql", "net/http", "text/template", "html/template", "modernc.org/sqlite"}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		src := string(data)
		for _, imp := range forbidden {
			if strings.Contains(src, `"`+imp+`"`) {
				t.Errorf("%s imports %s", filepath.Base(file), imp)
			}
		}
	}
}

// TestPackageRoot checks that tests run from the package directory; the
// schema loader relies on ../../schema.
func TestPackageRoot(t *testing.T) {
	_, here, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	if filepath.Base(filepath.Dir(here)) != "domain" {
		t.Fatalf("unexpected package directory %s", filepath.Dir(here))
	}
}
