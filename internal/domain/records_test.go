package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const schemaBase = "https://github.com/astr4liteEx/kb/schema/"

func goldenRecords() []Record {
	typ := fixtureType()
	typRev, err := ComputeTypeRev(typ)
	if err != nil {
		panic(err)
	}
	typ.Rev = typRev
	typ.UpdatedAt = fixtureTime
	key := *fixtureKeyDefs()[0]
	keyRev, err := ComputeKeyRev(&key)
	if err != nil {
		panic(err)
	}
	key.Rev = keyRev
	entry := *fixtureEntry()
	// The pending overlay's view of the same entry: same content and server
	// rev, marked by the open change. The server never stores or accepts one
	// (issue 07, .design/11).
	pending := entry
	pending.Status = StatusPending
	pending.Extra = map[string]json.RawMessage{"pending_change": json.RawMessage(`"` + fixtureChangeID + `"`)}
	return []Record{
		entry,
		pending,
		*typ,
		key,
		*baseChange(setOp(fixtureEntry(), changedEntry())),
		Revision{
			Kind: KindRevision, SchemaVersion: SchemaVersion,
			EntryID: fixtureEntryID, Rev: fixtureEntry().Rev,
			ChangeID: fixtureChangeID, Author: author(),
			Message: "Fix the remediation wording", CreatedAt: fixtureTime,
			Status: StatusPublished, Sequence: 1,
			Slug: "reflected-xss", Title: "Reflected cross-site scripting", Type: "report-finding",
		},
		LogEntry{
			Kind: KindLog, SchemaVersion: SchemaVersion, Sequence: 1,
			Time: fixtureTime, Author: author(), Action: "set",
			ChangeID: fixtureChangeID, EntryID: fixtureEntryID,
			Slug: "reflected-xss", Title: "Reflected cross-site scripting",
			Type: "report-finding", Message: "Fix the remediation wording",
		},
		Status{
			Kind: KindStatus, SchemaVersion: SchemaVersion,
			ServerURL: "https://kb.example.test", Reachable: true,
			ServerVersion: "0.0.0-dev", API: 1, ServerSchema: 1,
			CachePath: "/home/user/.local/share/knowledgebase/cache.sqlite",
			Cursor:    42, LastSync: fixtureTime, PendingChanges: 0,
		},
		Sync{
			Kind: KindSync, SchemaVersion: SchemaVersion, Cursor: 42,
			Types: 3, Keys: 5, Entries: 120, Deleted: 2,
		},
		ServerInfo{
			Kind: KindServerInfo, SchemaVersion: SchemaVersion,
			Name: "knowledgebase", Version: "0.0.0-dev", API: 1, Cursor: 42,
			Capabilities: []string{"lookup", "sync"},
			ServerURL:    "https://kb.example.test",
			Auth:         &ServerAuth{Name: "laptop", Role: "client", Scopes: []string{"read", "propose"}},
			Counts:       &ServerCounts{Entries: 120, Types: 3, Keys: 5},
		},
		CacheInfo{
			Kind: KindCache, SchemaVersion: SchemaVersion,
			Path:      "/home/user/.local/share/knowledgebase/cache.sqlite",
			ServerURL: "https://kb.example.test", Schema: 1, Cursor: 42,
			LastSync: fixtureTime, Search: "fts5",
			Types: 3, Keys: 5, Entries: 120, Deleted: 2, Revisions: 4,
			PendingChanges: 1, Integrity: "ok",
		},
		Render{
			Kind: KindRender, SchemaVersion: SchemaVersion,
			EntryID: fixtureEntryID, Format: "markdown",
			Content: "# Reflected cross-site scripting\n",
		},
		CheckInput{
			Kind: KindCheckInput, SchemaVersion: SchemaVersion,
			Change:  CheckInputChange{ID: fixtureChangeID, Message: "Fix the remediation wording", Author: "laptop"},
			Types:   []Type{*typ},
			Entries: []Entry{*fixtureEntry()},
			Removed: []Entry{},
		},
		ExportHeader{
			Kind: KindExport, SchemaVersion: SchemaVersion, Format: ExportFormat,
			ExportedAt: fixtureTime,
			Server:     ExportServer{Name: "knowledgebase", Version: "0.0.0-dev"},
			API:        1, Cursor: 42,
			Counts: ExportCounts{Types: 1, Keys: 1, Entries: 1},
		},
		ConfigValue{
			Kind: KindConfig, SchemaVersion: SchemaVersion,
			Key: "server.url", Value: "https://kb.example.test", Source: "file",
			From: "/home/user/.config/knowledgebase/config.yaml",
		},
		Lifecycle{
			Kind: KindLifecycle, SchemaVersion: SchemaVersion,
			Query: "example sw-100", Match: LifecycleExact,
			Vendor: "example", VendorName: "Example", ProductID: "SW-100",
			Name: "Example 100 switch, 24 ports", ProductType: "chassis", Series: []string{"SW-100 series"},
			Status: LifecycleEndOfSale, Announced: "2021-05-01", EndOfSale: "2022-05-01",
			EndOfSoftwareMaintenance: "2023-05-01", EndOfSecuritySupport: "2027-05-01", EndOfSupport: "2027-05-01",
			Replacement: "SW-200", Notes: "Spares may still be sold.",
			Source: LifecycleSource{
				Name: "eol.network", URL: "https://eol.network/example/sw-100-series/SW-100",
				Document: "EOL-1", Title: "End of sale of the Example 100 series", CollectedAt: fixtureTime,
			},
			FetchedAt: fixtureTime, Stale: true,
		},
		LifecycleQuery{
			Kind: KindLifecycleQuery, SchemaVersion: SchemaVersion,
			ID: "q1", Type: "software", Product: "example-app", Version: "8.5.62",
		},
		LifecycleAnswer{
			Kind: KindLifecycleAnswer, SchemaVersion: SchemaVersion, ID: ptrString("q1"),
			LifecycleLookup: LifecycleLookup{
				Outcome: "matched", Match: map[string]string{"product": "exact-product", "release": "cycle-prefix"},
				Product: &LifecycleProduct{ID: "example-app", Name: "Example App"},
				Release: &LifecycleRelease{ID: "8.5", Label: "8.5", SuppliedVersion: "8.5.62", Evidence: map[string]json.RawMessage{
					"releaseDate": json.RawMessage(`"2020-01-01"`), "isLts": json.RawMessage(`false`), "ltsFrom": json.RawMessage(`null`),
					"isEol": json.RawMessage(`true`), "eolFrom": json.RawMessage(`"2024-03-31"`),
					"isMaintained": json.RawMessage(`false`), "latest": json.RawMessage(`null`),
				}},
				Labels: map[string]json.RawMessage{"eol": json.RawMessage(`"Security Support"`)},
				Source: &LifecycleProvenance{Name: "endoflife.date", URL: "https://endoflife.date/example-app", GeneratedAt: fixtureTime, FetchedAt: fixtureTime},
			},
		},
	}
}

func ptrString(s string) *string { return &s }

func TestLifecycleQuerySchema(t *testing.T) {
	schema := loadSchemas(t)[KindLifecycleQuery]
	for _, tc := range []struct {
		input string
		valid bool
	}{
		{`{"kind":"kb-lifecycle-query","schema_version":1,"id":"q","type":"hardware","model":"SW-100"}`, true},
		{`{"kind":"kb-lifecycle-query","schema_version":1,"id":"q","type":"software","cpe":"cpe:/a:apache:tomcat","version":"8.5.62"}`, true},
		{`{"kind":"kb-lifecycle-query","schema_version":1,"id":"q","type":"software","product":"tomcat","version":"8.5"}`, true},
		{`{"kind":"kb-lifecycle-query","schema_version":1,"id":"q","type":"software","product":"Example Reader Suite","version":"8.5"}`, true},
		{`{"kind":"kb-lifecycle-query","schema_version":2,"id":"q","type":"hardware","model":"SW-100"}`, false},
		{`{"kind":"other","schema_version":1,"id":"q","type":"hardware","model":"SW-100"}`, false},
		{`{"kind":"kb-lifecycle-query","schema_version":1,"id":"q","type":"hardware","model":"SW-100","host":"example.test"}`, false},
		{`{"kind":"kb-lifecycle-query","schema_version":1,"id":"q","type":"software","product":"tomcat","cpe":"cpe:/a:apache:tomcat","version":"8.5"}`, false},
	} {
		doc, err := jsonschema.UnmarshalJSON(strings.NewReader(tc.input))
		if err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(doc); (err == nil) != tc.valid {
			t.Errorf("valid=%t, got %v for %s", tc.valid, err, tc.input)
		}
	}
}

func TestUpdateGoldens(t *testing.T) {
	if os.Getenv("UPDATE_GOLDEN") == "" {
		t.Skip("set UPDATE_GOLDEN=1 to rewrite testdata/golden/records.jsonl")
	}
	dir := filepath.Join("testdata", "golden")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	for _, record := range goldenRecords() {
		data, err := marshalJSON(record)
		if err != nil {
			t.Fatalf("%s: %v", record.RecordKind(), err)
		}
		buf.Write(data)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "records.jsonl"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func loadSchemas(t *testing.T) map[string]*jsonschema.Schema {
	t.Helper()
	dir := filepath.Join("..", "..", "schema")
	files, err := filepath.Glob(filepath.Join(dir, "*.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("no schemas in %s", dir)
	}
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	ids := make([]string, 0, len(files))
	for _, file := range files {
		f, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(f)
		f.Close()
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		id := schemaBase + filepath.Base(file)
		if err := compiler.AddResource(id, doc); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		ids = append(ids, id)
	}
	out := make(map[string]*jsonschema.Schema, len(ids))
	for _, id := range ids {
		sch, err := compiler.Compile(id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		name := strings.TrimSuffix(strings.TrimPrefix(id, schemaBase), ".schema.json")
		out[name] = sch
	}
	return out
}

func TestGoldensValidateAgainstSchemas(t *testing.T) {
	schemas := loadSchemas(t)
	f, err := os.Open(filepath.Join("testdata", "golden", "records.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	seen := make(map[string]bool)
	dec := json.NewDecoder(f)
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("golden line: %v", err)
		}
		obj, ok := doc.(map[string]any)
		if !ok {
			t.Fatalf("golden line is not an object: %s", raw)
		}
		kind, _ := obj["kind"].(string)
		sch := schemas[kind]
		if sch == nil {
			t.Fatalf("golden record has unknown kind %q", kind)
		}
		if err := sch.Validate(doc); err != nil {
			t.Fatalf("%s does not validate: %v\n%s", kind, err, raw)
		}
		seen[kind] = true
	}
	for kind := range schemas {
		if !seen[kind] {
			t.Errorf("no golden record for %s", kind)
		}
	}
}

func TestEntrySchemaKeyValueLimit(t *testing.T) {
	schema := loadSchemas(t)[KindEntry]
	entry := cloneEntry(fixtureEntry())
	values := make([]string, MaxKeyValues+1)
	for i := range values {
		values[i] = "12345"
	}
	for _, count := range []int{101, MaxKeyValues, MaxKeyValues + 1} {
		entry.Keys["nessus.plugin_id"] = values[:count]
		data, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		err = schema.Validate(doc)
		if count <= MaxKeyValues && err != nil {
			t.Fatalf("schema rejected %d values: %v", count, err)
		}
		if count > MaxKeyValues && err == nil {
			t.Fatalf("schema accepted %d values", count)
		}
	}
}

func TestAssistedChangeRecordSchema(t *testing.T) {
	change := baseChange(setOp(fixtureEntry(), changedEntry()))
	schema := loadSchemas(t)[KindChange]
	for _, assistance := range []*Assistance{
		{Source: "agent", PrincipalID: change.Author.ID},
		{Source: "provider", PrincipalID: change.Author.ID, Provider: "example-provider", Model: "example-model", GeneratedAt: fixtureTime},
	} {
		change.Assistance = assistance
		data, err := json.Marshal(change)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(doc); err != nil {
			t.Fatalf("assisted change does not validate: %v", err)
		}
		var decoded Change
		if err := json.Unmarshal(data, &decoded); err != nil || decoded.Assistance == nil || *decoded.Assistance != *assistance {
			t.Fatal("assisted provenance did not survive a record round trip")
		}
	}
	change.Assistance = &Assistance{Source: "provider", PrincipalID: change.Author.ID}
	data, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(doc); err == nil {
		t.Fatal("provider provenance without model and time passed the schema")
	}
}

func TestGoldenEntryRevAndValidation(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "golden", "records.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatal(err)
		}
		var e Entry
		if err := json.Unmarshal(raw, &e); err != nil {
			t.Fatal(err)
		}
		if e.Kind != KindEntry {
			continue
		}
		want, err := ComputeRev(&e)
		if err != nil {
			t.Fatal(err)
		}
		if e.Rev != want {
			t.Fatalf("golden entry rev = %q, want %q", e.Rev, want)
		}
		mustNoErrors(t, ValidateEntry(&e, fixtureWorld()))
		return
	}
	t.Fatal("no kb-entry golden")
}
