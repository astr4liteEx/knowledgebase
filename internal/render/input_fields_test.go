package render_test

import (
	"reflect"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/render"
)

func TestInputFields(t *testing.T) {
	tests := []struct {
		name, text string
		fields     map[string]bool
		needs      bool
	}{
		{"no inputs", `{{toJSON .entry.title}}`, map[string]bool{}, false},
		{"first input", `{{toJSON .input.extra}}`, map[string]bool{"extra": true}, true},
		{"range dot", `{{range .inputs}}{{.host.ip}} {{.port}}{{end}}`, map[string]bool{"host": true, "port": true}, true},
		{"range variable", `{{range $i, $v := .inputs}}{{$i}}{{with $v.host}}{{.ip}}{{end}}{{$v.port}}{{end}}`, map[string]bool{"host": true, "port": true}, true},
		{"root variable", `{{range $.inputs}}{{$.input.extra}}{{.host}}{{end}}`, map[string]bool{"extra": true, "host": true}, true},
		{"type check", `{{range $v := .inputs}}{{if eq (printf "%T" $v) "map[string]interface {}"}}{{$v.host}}{{end}}{{end}}`, map[string]bool{"host": true}, true},
		{"whole input", `{{range .inputs}}{{toJSON .}}{{end}}`, nil, true},
		{"dynamic field", `{{range $v := .inputs}}{{index $v "extra"}}{{end}}`, nil, true},
		{"dynamic root", `{{index . "inputs"}}`, nil, true},
		{"whole first input", `{{toJSON .input}}`, nil, true},
		{"input shadowed", `{{range $v := .inputs}}{{$v := .host}}{{$v.name}}{{end}}`, nil, true},
		{"parse failure", `{{unknown .inputs}}`, nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fields, needs := render.InputFields(tc.text)
			if needs != tc.needs || !reflect.DeepEqual(fields, tc.fields) {
				t.Fatalf("got fields=%v needs=%t, want fields=%v needs=%t", fields, needs, tc.fields, tc.needs)
			}
		})
	}
}

func TestInputFieldsSeededFindingPreservesOutput(t *testing.T) {
	typ := seededTypes(t)["report-finding"]
	var text string
	for _, emit := range typ.Emits {
		if emit.Name == "finding" {
			text = emit.Template
		}
	}
	fields, needs := render.InputFields(text)
	if !needs || !reflect.DeepEqual(fields, map[string]bool{"host": true, "port": true, "protocol": true}) {
		t.Fatalf("seeded emit fields=%v needs=%t", fields, needs)
	}
	world, entries := seededWorld(t)
	engine := render.New()
	original := []any{
		map[string]any{"host": map[string]any{"ip": "192.0.2.1", "fqdn": "host.example.test"}, "port": 443, "protocol": "tcp", "extra": "unused"},
		"12345",
		map[string]any{"extra": "no host"},
	}
	projected := []any{
		map[string]any{"host": map[string]any{"ip": "192.0.2.1", "fqdn": "host.example.test"}, "port": 443, "protocol": "tcp"},
		"12345",
		map[string]any{},
	}
	before, p := engine.Emit(t.Context(), world, typ, entries["finding"], "finding", original)
	if p.HasErrors() {
		t.Fatal(p)
	}
	after, p := engine.Emit(t.Context(), world, typ, entries["finding"], "finding", projected)
	if p.HasErrors() || after != before {
		t.Fatalf("projected output differs: %v\nbefore: %s\nafter: %s", p, before, after)
	}
}
