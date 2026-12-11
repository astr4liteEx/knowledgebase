package render

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func testType() *domain.Type {
	return &domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
		Name: "test-note", Title: "Test note",
		Fields: []domain.Field{
			{Name: "body", Label: "Body", Type: domain.FieldMarkdown},
			{Name: "command", Label: "Command", Type: domain.FieldText, Format: domain.FormatCommand},
			{Name: "references", Label: "References", Type: domain.FieldList},
			{Name: "cvss", Label: "CVSS", Type: domain.FieldNumber},
			{Name: "verified", Label: "Verified", Type: domain.FieldBool},
		},
		Relations: []domain.Relation{{Name: "related", Label: "Related entries", Multiple: boolPtr(true)}},
	}
}

func boolPtr(v bool) *bool { return &v }

func testWorld() (*domain.MapWorld, *domain.Entry) {
	w := domain.NewMapWorld()
	target := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: "kb_01arz3ndektsv4rrffq69g5fav", Type: "test-note", Slug: "other",
		Title: "Other", Summary: "Another entry.", Content: map[string]any{"body": "x"},
	}
	w.AddEntry(target)
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: "kb_01arz3ndektsv4rrffq69g5faw", Type: "test-note", Slug: "sample",
		Title: "Sample title", Summary: "A short summary.",
		Content: map[string]any{
			"body":       "Body text.",
			"command":    "echo hi",
			"references": []any{"https://example.test/a", "https://example.test/b"},
			"cvss":       json.Number("7.5"),
			"verified":   true,
		},
		Tags:  []string{"web", "xss"},
		Links: []domain.Link{{Relation: "related", Target: target.ID}},
	}
	w.AddEntry(entry)
	return w, entry
}

func TestFunctionMapIsFixed(t *testing.T) {
	expected := []string{
		"toJSON", "join", "quote", "default", "indent", "upper", "lower",
		"trim", "replace", "slug", "heading", "code", "extras",
	}
	fns := funcMap()
	if len(fns) != len(expected) {
		t.Fatalf("funcMap has %d functions, want %d: %v", len(fns), len(expected), fns)
	}
	for _, name := range expected {
		if _, ok := fns[name]; !ok {
			t.Errorf("funcMap lacks %q", name)
		}
	}
	for _, forbidden := range []string{"env", "getenv", "readFile", "exec", "now", "rand"} {
		if _, ok := fns[forbidden]; ok {
			t.Errorf("funcMap exposes forbidden function %q", forbidden)
		}
	}
}

func TestExtrasHelperKeepsOnlyExtensions(t *testing.T) {
	view := map[string]any{
		"extra": map[string]any{
			"x-team":    map[string]any{"keep": true},
			"x-kb-used": []string{"poc"},
			"archived":  true,
		},
		"content": map[string]any{
			"body":     "Body.",
			"x-detail": map[string]any{"nested": []any{json.Number("7")}},
		},
	}
	got := extras(view)
	top := got["entry"].(map[string]any)
	if len(top) != 1 || top["x-team"].(map[string]any)["keep"] != true {
		t.Fatalf("entry extras = %v", got)
	}
	content := got["content"].(map[string]any)
	if len(content) != 1 || content["x-detail"].(map[string]any)["nested"] == nil {
		t.Fatalf("content extras = %v", got)
	}
	if got := extras("not an entry"); got != nil {
		t.Fatalf("non-entry extras = %v", got)
	}
}

func TestFunctionHelpers(t *testing.T) {
	if got, err := toJSON(map[string]any{"a": 1}); err != nil || got != `{"a":1}` {
		t.Fatalf("toJSON = %q, %v", got, err)
	}
	if got, err := join([]string{"a", "b"}, ", "); err != nil || got != "a, b" {
		t.Fatalf("join = %q, %v", got, err)
	}
	if got := defaultValue("fallback", ""); got != "fallback" {
		t.Fatalf("default empty = %v", got)
	}
	if got := defaultValue("fallback", "value"); got != "value" {
		t.Fatalf("default value = %v", got)
	}
	if got := indent(2, "a\nb"); got != "  a\n  b" {
		t.Fatalf("indent = %q", got)
	}
	if got := heading(9, "x"); got != "###### x" {
		t.Fatalf("heading = %q", got)
	}
	if got := code("bash", "echo hi\n"); got != "```bash\necho hi\n```" {
		t.Fatalf("code = %q", got)
	}
}

func TestDefaultRenderers(t *testing.T) {
	w, entry := testWorld()
	engine := New().WithClock(fixedClock())
	md, p := engine.Render(context.Background(), w, testType(), []*domain.Entry{entry}, "markdown")
	mustRenderOK(t, p)
	wantMD := `# Sample title

A short summary.

## Body

Body text.

## Command

` + "```bash\necho hi\n```" + `

## References

- https://example.test/a
- https://example.test/b

## CVSS

7.5

## Verified

Yes

## Related

- Other (other)
`
	if md != wantMD {
		t.Fatalf("markdown mismatch\n--- got ---\n%s\n--- want ---\n%s", md, wantMD)
	}

	txt, p := engine.Render(context.Background(), w, testType(), []*domain.Entry{entry}, "text")
	mustRenderOK(t, p)
	wantTXT := `Sample title

A short summary.

Body

Body text.

Command

echo hi

References

https://example.test/a
https://example.test/b

CVSS

7.5

Verified

Yes

Related

Other (other)
`
	if txt != wantTXT {
		t.Fatalf("text mismatch\n--- got ---\n%s\n--- want ---\n%s", txt, wantTXT)
	}
}

func TestMissingMapKeyIsZero(t *testing.T) {
	w, entry := testWorld()
	typ := testType()
	typ.Renderers = map[string]domain.Renderer{
		"opt": {Template: `{{ with .entry.content.nope }}bad{{ else }}empty{{ end }} {{ default "fallback" .entry.content.nope }}`},
	}
	out, p := New().Render(context.Background(), w, typ, []*domain.Entry{entry}, "opt")
	mustRenderOK(t, p)
	if out != "empty fallback\n" {
		t.Fatalf("missing key = %q", out)
	}
}

func TestTemplateDataViews(t *testing.T) {
	w, entry := testWorld()
	typ := testType()
	typ.Renderers = map[string]domain.Renderer{
		"data": {Template: `{{ .type.name }} {{ .entry.slug }} {{ range .links.related }}{{ .slug }}{{ end }}`},
	}
	out, p := New().Render(context.Background(), w, typ, []*domain.Entry{entry}, "data")
	mustRenderOK(t, p)
	if out != "test-note sample other\n" {
		t.Fatalf("template data = %q", out)
	}
}

func TestEntryScopeConcatenation(t *testing.T) {
	w, entry := testWorld()
	other := *entry
	other.ID = "kb_01arz3ndektsv4rrffq69g5fax"
	other.Slug = "other-sample"
	other.Title = "Other sample"
	w.AddEntry(&other)
	typ := testType()
	typ.Renderers = map[string]domain.Renderer{
		"card": {Scope: domain.ScopeEntry, Template: "{{ .entry.title }}"},
	}
	out, p := New().Render(context.Background(), w, typ, []*domain.Entry{entry, &other}, "card")
	mustRenderOK(t, p)
	if out != "Sample title\n\nOther sample\n" {
		t.Fatalf("entry concatenation = %q", out)
	}
}

func TestSelectionScope(t *testing.T) {
	w, entry := testWorld()
	other := *entry
	other.ID = "kb_01arz3ndektsv4rrffq69g5fax"
	other.Slug = "other-sample"
	other.Title = "Other sample"
	w.AddEntry(&other)
	typ := testType()
	typ.Renderers = map[string]domain.Renderer{
		"list": {Scope: domain.ScopeSelection, Template: "{{ range .entries }}{{ .title }}\n{{ end }}"},
	}
	out, p := New().Render(context.Background(), w, typ, []*domain.Entry{entry, &other}, "list")
	mustRenderOK(t, p)
	if out != "Sample title\nOther sample\n" {
		t.Fatalf("selection = %q", out)
	}
}

func TestRenderErrors(t *testing.T) {
	w, entry := testWorld()
	tests := []struct {
		name   string
		mutate func(*Engine, *domain.Type)
		format string
	}{
		{
			name:   "missing format",
			mutate: func(*Engine, *domain.Type) {},
			format: "nope",
		},
		{
			name: "missing field",
			mutate: func(_ *Engine, typ *domain.Type) {
				typ.Renderers = map[string]domain.Renderer{"bad": {Template: "{{ .entry.title.nope }}"}}
			},
			format: "bad",
		},
		{
			name: "empty output",
			mutate: func(_ *Engine, typ *domain.Type) {
				typ.Renderers = map[string]domain.Renderer{"bad": {Template: "   \n"}}
			},
			format: "bad",
		},
		{
			name: "too large",
			mutate: func(engine *Engine, typ *domain.Type) {
				engine.WithMaxOutput(5)
				typ.Renderers = map[string]domain.Renderer{"bad": {Template: "{{ .entry.title }}"}}
			},
			format: "bad",
		},
		{
			name: "timeout",
			mutate: func(engine *Engine, typ *domain.Type) {
				engine.WithTimeout(-time.Second)
				typ.Renderers = map[string]domain.Renderer{"bad": {Template: "{{ .entry.title }}"}}
			},
			format: "bad",
		},
		{
			name: "unparseable template",
			mutate: func(_ *Engine, typ *domain.Type) {
				typ.Renderers = map[string]domain.Renderer{"bad": {Template: "{{ if }}"}}
			},
			format: "bad",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			typ := testType()
			engine := New()
			test.mutate(engine, typ)
			out, p := engine.Render(context.Background(), w, typ, []*domain.Entry{entry}, test.format)
			if out != "" {
				t.Fatalf("error returned partial output %q", out)
			}
			if !p.HasErrors() || len(p.ByRule(domain.RuleRender)) == 0 {
				t.Fatalf("problems = %#v, want render problem", p)
			}
		})
	}
}

func TestRenderNoEntries(t *testing.T) {
	w, _ := testWorld()
	out, p := New().Render(context.Background(), w, testType(), nil, "markdown")
	if out != "" || p.HasErrors() {
		t.Fatalf("no entries: out=%q problems=%v", out, p)
	}
}

func TestRenderJSON(t *testing.T) {
	w, entry := testWorld()
	other := *entry
	other.ID = "kb_01arz3ndektsv4rrffq69g5fax"
	other.Slug = "other-sample"
	w.AddEntry(&other)
	out, p := New().Render(context.Background(), w, testType(), []*domain.Entry{entry, &other}, "json")
	mustRenderOK(t, p)
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("json lines = %d: %q", len(lines), out)
	}
	for _, line := range lines {
		var e domain.Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("json line: %v", err)
		}
	}
}

func TestNowUsesFixedClock(t *testing.T) {
	w, entry := testWorld()
	typ := testType()
	typ.Renderers = map[string]domain.Renderer{
		"now": {Template: "{{ .now }}"},
	}
	clock := fixedClock()
	out, p := New().WithClock(clock).Render(context.Background(), w, typ, []*domain.Entry{entry}, "now")
	mustRenderOK(t, p)
	if out != "2026-11-28T12:00:00Z\n" {
		t.Fatalf("now = %q", out)
	}
	out2, p := New().WithClock(clock).Render(context.Background(), w, typ, []*domain.Entry{entry}, "now")
	mustRenderOK(t, p)
	if out2 != out {
		t.Fatalf("render is not deterministic: %q != %q", out, out2)
	}
}

func TestEmitErrors(t *testing.T) {
	w, entry := testWorld()
	tests := []struct {
		name   string
		mutate func(*Engine, *domain.Type)
	}{
		{
			name:   "missing emit",
			mutate: func(*Engine, *domain.Type) {},
		},
		{
			name: "invalid json",
			mutate: func(_ *Engine, typ *domain.Type) {
				typ.Emits = []domain.Emit{{Name: "bad", Kind: "finding", Template: `{"kind":`}}
			},
		},
		{
			name: "wrong kind",
			mutate: func(_ *Engine, typ *domain.Type) {
				typ.Emits = []domain.Emit{{Name: "bad", Kind: "finding", Template: `{"kind":"page"}`}}
			},
		},
		{
			name: "not an object",
			mutate: func(_ *Engine, typ *domain.Type) {
				typ.Emits = []domain.Emit{{Name: "bad", Kind: "finding", Template: `[]`}}
			},
		},
		{
			name: "too large",
			mutate: func(engine *Engine, typ *domain.Type) {
				engine.WithMaxOutput(5)
				typ.Emits = []domain.Emit{{Name: "bad", Kind: "finding", Template: `{"kind":"finding"}`}}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			typ := testType()
			engine := New()
			test.mutate(engine, typ)
			name := "bad"
			if test.name == "missing emit" {
				name = "missing"
			}
			out, p := engine.Emit(context.Background(), w, typ, entry, name, nil)
			if out != "" {
				t.Fatalf("emit error returned partial output %q", out)
			}
			if !p.HasErrors() {
				t.Fatalf("problems = %#v, want render problem", p)
			}
		})
	}
}

func fixedClock() func() time.Time {
	return func() time.Time {
		return time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	}
}

func mustRenderOK(t *testing.T, p domain.Problems) {
	t.Helper()
	if p.HasErrors() {
		t.Fatalf("render problems: %#v", p)
	}
}
