package render_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/render"
	"github.com/astr4liteEx/knowledgebase/seed"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

const (
	findingID  = "kb_01arz3ndektsv4rrffq69g5fav"
	otherID    = "kb_01arz3ndektsv4rrffq69g5faw"
	pageID     = "kb_01arz3ndektsv4rrffq69g5fax"
	commandID  = "kb_01arz3ndektsv4rrffq69g5fay"
	command2ID = "kb_01arz3ndektsv4rrffq69g5faz"
	noteID     = "kb_01arz3ndektsv4rrffq69g5fa0"
)

var fixed = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func seededTypes(t *testing.T) map[string]*domain.Type {
	t.Helper()
	types, err := seed.Types()
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]*domain.Type, len(types))
	for _, typ := range types {
		out[typ.Name] = typ
	}
	return out
}

func seededWorld(t *testing.T) (*domain.MapWorld, map[string]*domain.Entry) {
	t.Helper()
	w := domain.NewMapWorld()
	entries := map[string]*domain.Entry{
		"finding": {
			Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
			ID: findingID, Type: "report-finding", Slug: "reflected-xss",
			Title:   "Reflected cross-site scripting",
			Summary: "User input is reflected without escaping.",
			Content: map[string]any{
				"severity":    "high",
				"description": "A reflected cross-site scripting issue in the search form.",
				"remediation": "Encode output for the correct context.",
				"poc":         "Send `?q=<script>alert(1)</script>`.",
				"references":  []any{"https://example.test/advisory"},
				"cvss":        json.Number("7.5"),
			},
			Tags:  []string{"web", "xss"},
			Keys:  map[string][]string{"nessus.plugin_id": {"12345"}, "cve": {"CVE-2024-1234"}},
			Links: []domain.Link{{Relation: "related", Target: otherID}},
		},
		"other": {
			Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
			ID: otherID, Type: "report-finding", Slug: "smb-signing-disabled",
			Title: "SMB signing not required",
			Content: map[string]any{
				"severity": "medium", "description": "SMB signing is not required.",
				"remediation": "Require SMB signing.",
			},
			Tags: []string{"smb"},
		},
		"page": {
			Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
			ID: pageID, Type: "report-page", Slug: "executive-summary",
			Title: "Executive summary", Summary: "What the assessment found.",
			Content: map[string]any{"body": "The assessment found two issues."},
			Tags:    []string{"report"},
		},
		"command": {
			Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
			ID: commandID, Type: "command", Slug: "git-show-current-branch",
			Title: "Show the current branch", Summary: "Print the checked-out branch.",
			Content: map[string]any{
				"command": "git branch --show-current", "description": "Print the checked-out branch.",
				"shell": "bash",
			},
			Tags: []string{"git", "version-control"},
		},
		"command2": {
			Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
			ID: command2ID, Type: "command", Slug: "git-log-oneline",
			Title: "Show a one-line log", Summary: "List recent commits.",
			Content: map[string]any{
				"command": "git log --oneline -20", "description": "List recent commits.",
				"shell": "bash",
			},
			Tags: []string{"git"},
		},
		"note": {
			Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
			ID: noteID, Type: "note", Slug: "scope-reminder",
			Title: "Scope reminder", Content: map[string]any{"body": "Only test in-scope hosts."},
			Tags: []string{"process"},
		},
	}
	for _, entry := range entries {
		w.AddEntry(entry)
	}
	return w, entries
}

type goldenCase struct {
	name     string
	typeName string
	entries  []string
	format   string
	emit     string
	inputs   []any
}

func goldenCases() []goldenCase {
	return []goldenCase{
		{name: "report-finding.md", typeName: "report-finding", entries: []string{"finding"}, format: "markdown"},
		{name: "report-finding.txt", typeName: "report-finding", entries: []string{"finding"}, format: "text"},
		{
			name: "finding.json", typeName: "report-finding", entries: []string{"finding"}, emit: "finding",
			inputs: []any{
				map[string]any{
					"plugin_id": "12345",
					"host":      map[string]any{"fqdn": "app.example.test", "ip": "192.0.2.10", "name": "app"},
					"port":      443,
				},
				map[string]any{
					"plugin_id": "12345",
					"host":      map[string]any{"ip": "192.0.2.11"},
					"port":      8443, "protocol": "tcp",
				},
			},
		},
		{
			name: "finding-table.json", typeName: "report-finding", entries: []string{"finding"}, emit: "table",
			inputs: tableInputs(),
		},
		{
			name: "finding-table-rows.json", typeName: "report-finding", entries: []string{"finding"}, emit: "table-rows",
			inputs: tableInputs(),
		},
		{name: "report-page.md", typeName: "report-page", entries: []string{"page"}, format: "markdown"},
		{name: "report-page.txt", typeName: "report-page", entries: []string{"page"}, format: "text"},
		{name: "page.json", typeName: "report-page", entries: []string{"page"}, emit: "page"},
		{name: "command.md", typeName: "command", entries: []string{"command"}, format: "markdown"},
		{name: "command.txt", typeName: "command", entries: []string{"command"}, format: "text"},
		{name: "command.navi", typeName: "command", entries: []string{"command"}, format: "navi"},
		{name: "command.arsenal", typeName: "command", entries: []string{"command", "command2"}, format: "arsenal"},
		{name: "note.md", typeName: "note", entries: []string{"note"}, format: "markdown"},
		{name: "note.txt", typeName: "note", entries: []string{"note"}, format: "text"},
	}
}

// tableInputs are the invented inventory summary rows the table emit and its
// neutral table-rows successor share. Report owns the six-column layout; this
// emit only supplies the rows and the standing prose.
func tableInputs() []any {
	return []any{
		map[string]any{
			"kind": "inventory-summary", "finding": "software",
			"product": "Example Reader", "version": "1.4.0",
			"cves": map[string]any{"total": json.Number("2"), "top": []any{
				map[string]any{"id": "CVE-2099-0001"}, map[string]any{"id": "CVE-2099-0002"},
			}},
			"unsupported": "yes",
			"support":     map[string]any{"phase": "eol", "ends": "2099-01-31"},
			"targets": []any{
				map[string]any{"asset_id": "A-001", "hostname": "app.example.test", "ips": []any{"192.0.2.10"}, "id": "SW-001"},
				map[string]any{"asset_id": "A-002", "hostname": "db.example.test", "ips": []any{"192.0.2.11"}, "id": "SW-002"},
			},
		},
		map[string]any{
			"kind": "inventory-summary", "finding": "software",
			"software": "Example Tool | Alt", "version": "2.0",
			"cves":        []any{"CVE-2099-0003"},
			"unsupported": "no", "eol_date": "2099-12-31",
			"affected_assets": []any{"app.example.test", map[string]any{"name": "db.example.test"}},
		},
	}
}

func runGolden(t *testing.T, c goldenCase) string {
	t.Helper()
	types := seededTypes(t)
	w, entries := seededWorld(t)
	typ := types[c.typeName]
	if typ == nil {
		t.Fatalf("missing seeded type %q", c.typeName)
	}
	selected := make([]*domain.Entry, 0, len(c.entries))
	for _, name := range c.entries {
		selected = append(selected, entries[name])
	}
	engine := render.New().WithClock(func() time.Time { return fixed })
	if c.emit != "" {
		out, p := engine.Emit(t.Context(), w, typ, selected[0], c.emit, c.inputs)
		if p.HasErrors() {
			t.Fatalf("%s: %v", c.name, p)
		}
		return out + "\n"
	}
	out, p := engine.Render(t.Context(), w, typ, selected, c.format)
	if p.HasErrors() {
		t.Fatalf("%s: %v", c.name, p)
	}
	return out
}

func TestSeededGoldens(t *testing.T) {
	for _, c := range goldenCases() {
		t.Run(c.name, func(t *testing.T) {
			got := runGolden(t, c)
			path := filepath.Join("testdata", "golden", c.name)
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Fatalf("%s mismatch\n--- got ---\n%s\n--- want ---\n%s", c.name, got, want)
			}
		})
	}
}

func TestUpdateSeededGoldens(t *testing.T) {
	if os.Getenv("UPDATE_GOLDEN") == "" {
		t.Skip("set UPDATE_GOLDEN=1 to rewrite internal/render/testdata/golden")
	}
	dir := filepath.Join("testdata", "golden")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range goldenCases() {
		got := runGolden(t, c)
		if err := os.WriteFile(filepath.Join(dir, c.name), []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSeededRendersAreDeterministic(t *testing.T) {
	for _, c := range goldenCases() {
		first := runGolden(t, c)
		second := runGolden(t, c)
		if first != second {
			t.Fatalf("%s is not deterministic", c.name)
		}
	}
}

func TestFindingEmitMatchesRptSchema(t *testing.T) {
	types := seededTypes(t)
	w, entries := seededWorld(t)
	out, p := render.New().WithClock(func() time.Time { return fixed }).
		Emit(t.Context(), w, types["report-finding"], entries["finding"], "finding", []any{
			map[string]any{
				"host": map[string]any{"fqdn": "app.example.test", "ip": "192.0.2.10"},
				"port": 443,
			},
		})
	if p.HasErrors() {
		t.Fatal(p)
	}
	validateRptFinding(t, out)
}

func validateRptFinding(t *testing.T, out string) {
	t.Helper()
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	base := "https://github.com/astr4liteEx/rpt/schema/"
	for _, name := range []string{"finding.schema.json", "scope.schema.json"} {
		f, err := os.Open(filepath.Join("testdata", "report", name))
		if err != nil {
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := compiler.AddResource(base+name, doc); err != nil {
			t.Fatal(err)
		}
	}
	schema, err := compiler.Compile(base + "finding.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(doc); err != nil {
		t.Fatalf("finding emit does not validate: %v\n%s", err, out)
	}
}

func TestTableEmitMatchesRptSchemaAndColumns(t *testing.T) {
	types := seededTypes(t)
	w, entries := seededWorld(t)
	out, p := render.New().WithClock(func() time.Time { return fixed }).
		Emit(t.Context(), w, types["report-finding"], entries["finding"], "table", []any{
			map[string]any{
				"finding": "software", "product": "Example Reader", "version": "1.4.0",
				"cves":        map[string]any{"total": json.Number("1"), "top": []any{map[string]any{"id": "CVE-2099-0001"}}},
				"unsupported": "yes", "support": map[string]any{"ends": "2099-01-31"},
				"targets": []any{
					map[string]any{"hostname": "app.example.test"},
					map[string]any{"hostname": "app.example.test"},
				},
			},
		})
	if p.HasErrors() {
		t.Fatal(p)
	}
	validateRptFinding(t, out)

	var finding map[string]any
	if err := json.Unmarshal([]byte(out), &finding); err != nil {
		t.Fatal(err)
	}
	sections, _ := finding["sections"].(map[string]any)
	table, _ := sections["Outdated and unsupported"].(string)
	for _, want := range []string{
		"| Software | Version | CVEs | Unsupported | EoL Date | Affected assets |",
		"| Example Reader | 1.4.0 | 1 total: CVE-2099-0001 | Yes | 2099-01-31 | app.example.test |",
	} {
		if !strings.Contains(table, want) {
			t.Fatalf("table lacks %q:\n%s", want, table)
		}
	}
	if strings.Contains(table, "app.example.test, app.example.test") {
		t.Fatalf("table repeats an affected asset:\n%s", table)
	}
	targets, _ := finding["targets"].([]any)
	if len(targets) != 1 {
		t.Fatalf("targets repeat an asset: %#v", finding["targets"])
	}
}

func TestTableEmitInvalidInputIsAtomic(t *testing.T) {
	types := seededTypes(t)
	w, entries := seededWorld(t)
	out, p := render.New().Emit(t.Context(), w, types["report-finding"], entries["finding"], "table", []any{"not a summary record"})
	if out != "" || !p.HasErrors() {
		t.Fatalf("invalid input produced output %q and problems %v", out, p)
	}
}

func TestSeededArsenalIsYAML(t *testing.T) {
	types := seededTypes(t)
	w, entries := seededWorld(t)
	out, p := render.New().Render(t.Context(), w, types["command"], []*domain.Entry{entries["command"], entries["command2"]}, "arsenal")
	if p.HasErrors() {
		t.Fatal(p)
	}
	var doc []map[string]any
	if err := yaml.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("arsenal is not YAML: %v\n%s", err, out)
	}
	if len(doc) != 2 {
		t.Fatalf("arsenal entries = %d, want 2\n%s", len(doc), out)
	}
	if doc[0]["name"] != "Show the current branch" {
		t.Fatalf("first arsenal entry = %#v", doc[0])
	}
}

func TestSeededNaviShape(t *testing.T) {
	types := seededTypes(t)
	w, entries := seededWorld(t)
	out, p := render.New().Render(t.Context(), w, types["command"], []*domain.Entry{entries["command"]}, "navi")
	if p.HasErrors() {
		t.Fatal(p)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) < 3 || !strings.HasPrefix(lines[0], "% ") || !strings.HasPrefix(lines[1], "# ") {
		t.Fatalf("navi shape wrong:\n%s", out)
	}
}

func TestFindingEmitTargets(t *testing.T) {
	types := seededTypes(t)
	w, entries := seededWorld(t)
	out, p := render.New().Emit(t.Context(), w, types["report-finding"], entries["finding"], "finding", []any{
		map[string]any{"host": map[string]any{"fqdn": "app.example.test", "ip": "192.0.2.10"}, "port": 443},
		map[string]any{"host": map[string]any{"ip": "192.0.2.11"}, "protocol": "tcp"},
	})
	if p.HasErrors() {
		t.Fatal(p)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(out), &rec); err != nil {
		t.Fatal(err)
	}
	targets, ok := rec["targets"].([]any)
	if !ok || len(targets) != 2 {
		t.Fatalf("targets = %#v", rec["targets"])
	}
	first, _ := targets[0].(map[string]any)
	if first["host"] != "app.example.test" {
		t.Fatalf("first target = %#v", first)
	}
	second, _ := targets[1].(map[string]any)
	if second["host"] != "192.0.2.11" || second["protocol"] != "tcp" {
		t.Fatalf("second target = %#v", second)
	}
}

func TestFindingEmitTargetPortAndProtocol(t *testing.T) {
	tests := []struct {
		name     string
		fields   string
		expected map[string]any
	}{
		{"zero and icmp", `"port":0,"protocol":"icmp"`, map[string]any{}},
		{"negative zero", `"port":-0,"protocol":"sctp"`, map[string]any{}},
		{"decimal zero", `"port":0.0,"protocol":"ICMP"`, map[string]any{}},
		{"exponent zero", `"port":0e10,"protocol":null`, map[string]any{}},
		{"tcp", `"port":443,"protocol":"tcp"`, map[string]any{"port": float64(443), "protocol": "tcp"}},
		{"udp", `"port":53,"protocol":"udp"`, map[string]any{"port": float64(53), "protocol": "udp"}},
		{"port without supported protocol", `"port":1,"protocol":"sctp"`, map[string]any{"port": float64(1)}},
		{"protocol without port", `"port":0,"protocol":"udp"`, map[string]any{"protocol": "udp"}},
		{"uppercase protocol", `"port":65535,"protocol":"TCP"`, map[string]any{"port": float64(65535)}},
		{"non-string protocol", `"port":null,"protocol":{"name":"tcp"}`, map[string]any{}},
		{"missing", `"other":true`, map[string]any{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dec := json.NewDecoder(strings.NewReader(`{"host":{"fqdn":"app.example.test"},` + tt.fields + `}`))
			dec.UseNumber()
			var input any
			if err := dec.Decode(&input); err != nil {
				t.Fatal(err)
			}
			out := runGolden(t, goldenCase{
				name: tt.name, typeName: "report-finding", entries: []string{"finding"},
				emit: "finding", inputs: []any{input},
			})
			var finding map[string]any
			if err := json.Unmarshal([]byte(out), &finding); err != nil {
				t.Fatal(err)
			}
			targets := finding["targets"].([]any)
			if len(targets) != 1 {
				t.Fatalf("targets = %#v", targets)
			}
			tt.expected["host"] = "app.example.test"
			if got := targets[0]; !reflect.DeepEqual(got, tt.expected) {
				t.Fatalf("target = %#v, want %#v", got, tt.expected)
			}
		})
	}
}

func TestFindingEmitBareInputHasNoTargets(t *testing.T) {
	types := seededTypes(t)
	w, entries := seededWorld(t)
	out, p := render.New().Emit(t.Context(), w, types["report-finding"], entries["finding"], "finding", []any{"12345"})
	if p.HasErrors() {
		t.Fatal(p)
	}
	if !bytes.Contains([]byte(out), []byte(`"targets":[]`)) {
		t.Fatalf("bare input produced targets: %s", out)
	}
}

func FuzzFindingEmit(f *testing.F) {
	f.Add([]byte(`{"host":{"fqdn":"app.example.test","ip":"192.0.2.10"},"port":443}`))
	f.Add([]byte(`{"host":"app.example.test","port":"443"}`))
	f.Add([]byte(`"12345"`))
	f.Add([]byte(`[]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var value any
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if err := dec.Decode(&value); err != nil {
			return
		}
		types := seededTypes(t)
		w, entries := seededWorld(t)
		out, p := render.New().Emit(t.Context(), w, types["report-finding"], entries["finding"], "finding", []any{value})
		if p.HasErrors() {
			return
		}
		if len(out) > render.DefaultMaxOutput {
			t.Fatalf("emit output %d bytes exceeds the cap", len(out))
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(out), &obj); err != nil {
			t.Fatalf("emit output is not JSON: %v", err)
		}
		if obj["kind"] != "finding" {
			t.Fatalf("emit kind = %#v", obj["kind"])
		}
	})
}
