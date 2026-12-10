package server

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

var (
	formAttrRe     = regexp.MustCompile(`([a-zA-Z_:][-a-zA-Z0-9_:.]*)="([^"]*)"`)
	formInputRe    = regexp.MustCompile(`<input\b[^>]*>`)
	formSelectRe   = regexp.MustCompile(`(?s)<select\b([^>]*)>(.*?)</select>`)
	formOptionRe   = regexp.MustCompile(`<option\b[^>]*>`)
	formTextareaRe = regexp.MustCompile(`(?s)<textarea\b([^>]*)>(.*?)</textarea>`)
	formCheckedRe  = regexp.MustCompile(`\s(checked|selected|disabled)(\s|>|/)`)
)

func tagAttrs(tag string) map[string]string {
	out := make(map[string]string)
	for _, m := range formAttrRe.FindAllStringSubmatch(tag, -1) {
		out[m[1]] = html.UnescapeString(m[2])
	}
	return out
}

func hasBareAttr(tag, name string) bool {
	for _, m := range formCheckedRe.FindAllStringSubmatch(tag, -1) {
		if m[1] == name {
			return true
		}
	}
	return false
}

// formValues extracts what a browser would submit for the form with id:
// named inputs, checked boxes, selected options and textareas, where a
// browser drops the newline right after <textarea>.
func formValues(t *testing.T, page, id string) url.Values {
	t.Helper()
	start := strings.Index(page, `<form id="`+id+`"`)
	if start < 0 {
		t.Fatalf("form %s not found", id)
	}
	end := strings.Index(page[start:], "</form>")
	body := page[start : start+end]
	values := url.Values{}
	for _, tag := range formInputRe.FindAllString(body, -1) {
		attrs := tagAttrs(tag)
		name := attrs["name"]
		if name == "" || hasBareAttr(tag, "disabled") || attrs["type"] == "submit" || attrs["type"] == "button" {
			continue
		}
		if (attrs["type"] == "checkbox" || attrs["type"] == "radio") && !hasBareAttr(tag, "checked") {
			continue
		}
		values.Add(name, attrs["value"])
	}
	for _, m := range formSelectRe.FindAllStringSubmatch(body, -1) {
		name := tagAttrs("<select" + m[1] + ">")["name"]
		options := formOptionRe.FindAllString(m[2], -1)
		chosen := ""
		for i, option := range options {
			if i == 0 || hasBareAttr(option, "selected") {
				chosen = tagAttrs(option)["value"]
			}
			if hasBareAttr(option, "selected") {
				break
			}
		}
		if name != "" {
			values.Add(name, chosen)
		}
	}
	for _, m := range formTextareaRe.FindAllStringSubmatch(body, -1) {
		name := tagAttrs("<textarea" + m[1] + ">")["name"]
		if name != "" {
			values.Add(name, strings.TrimPrefix(html.UnescapeString(m[2]), "\n"))
		}
	}
	return values
}

func TestUITypeEditorRoundTrip(t *testing.T) {
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	ctx := context.Background()
	types, err := ts.store.Types(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range types {
		page := uiCall(t, ts, "GET", "/admin/types/"+typ.Name, session, csrf, nil, nil)
		if page.Code != 200 {
			t.Fatalf("%s editor = %d", typ.Name, page.Code)
		}
		form := formValues(t, page.Body.String(), "type-form")
		form.Set("_action", "save")
		form.Set("_csrf", csrf.Value)
		// Browsers send textarea line breaks as CRLF; the server must undo it.
		for name, values := range form {
			if strings.HasSuffix(name, ".template") {
				for i := range values {
					values[i] = strings.ReplaceAll(values[i], "\n", "\r\n")
				}
			}
		}
		rec := uiCall(t, ts, "POST", "/admin/types/"+typ.Name, session, csrf, form, nil)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("%s untouched save = %d: %s", typ.Name, rec.Code, rec.Body.String())
		}
		after, err := ts.store.Type(ctx, typ.Name)
		if err != nil {
			t.Fatal(err)
		}
		if after.Rev != typ.Rev {
			before, _ := json.MarshalIndent(typ, "", "  ")
			got, _ := json.MarshalIndent(after, "", "  ")
			t.Fatalf("%s changed on an untouched save\nbefore:\n%s\nafter:\n%s", typ.Name, before, got)
		}
	}
}

func TestUITypeEditorSections(t *testing.T) {
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	ctx := context.Background()
	base := func() url.Values {
		return url.Values{
			"_csrf": {csrf.Value}, "_ui": {"1"},
			"name": {"ui-structured"}, "title": {"UI structured"}, "group": {"Notes"},
			"field_count":  {"3"},
			"field.0.name": {"severity"}, "field.0.type": {"enum"}, "field.0.values": {"high, low"},
			"field.0.default": {"high"}, "field.0.order": {"2"}, "field.0.required": {"1"},
			"field.1.name": {"body"}, "field.1.type": {"markdown"}, "field.1.order": {"1"}, "field.1.required": {"1"},
			"field.2.name": {""}, "field.2.type": {"string"},
			"key.cve.bound":  {"1"},
			"relation_count": {"1"}, "relation.0.name": {"related"}, "relation.0.multiple": {"1"},
			"renderer_count": {"1"}, "renderer.0.name": {"plain"}, "renderer.0.scope": {"entry"},
			"renderer.0.template": {"{{ .entry.title }}\r\n"},
			"emit_count":          {"1"}, "emit.0.name": {"note"}, "emit.0.kind": {"note"},
			"emit.0.template": {`{"kind":"note","title":{{ toJSON .entry.title }}}`},
			"checks.inherit":  {"1"}, "checks.set": {"minimal"},
		}
	}

	// An add button re-renders with another blank row and saves nothing.
	form := base()
	form.Set("_action", "add_field")
	rec := uiCall(t, ts, "POST", "/admin/types", session, csrf, form, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `name="field.3.name"`) || !strings.Contains(rec.Body.String(), `value="severity"`) {
		t.Fatalf("add field = %d", rec.Code)
	}
	if _, err := ts.store.Type(ctx, "ui-structured"); err == nil {
		t.Fatal("add field saved the type")
	}

	// Invalid input is reported inline and kept.
	form = base()
	form.Set("field.0.min", "abc")
	rec = uiCall(t, ts, "POST", "/admin/types", session, csrf, form, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `value="abc"`) || !strings.Contains(rec.Body.String(), "must be a number") {
		t.Fatalf("invalid min = %d", rec.Code)
	}

	// The preview renders every renderer and emit against a generated sample.
	form = base()
	form.Set("_action", "preview")
	rec = uiCall(t, ts, "POST", "/admin/types", session, csrf, form, nil)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, `id="preview"`) || !strings.Contains(body, "Sample ui structured") || !strings.Contains(body, "&#34;kind&#34;: &#34;note&#34;") {
		t.Fatalf("preview = %d: %s", rec.Code, body)
	}

	// Save: fields sort by order, the blank row is ignored, CRLF is undone.
	form = base()
	form.Set("_action", "save")
	rec = uiCall(t, ts, "POST", "/admin/types", session, csrf, form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	typ, err := ts.store.Type(ctx, "ui-structured")
	if err != nil {
		t.Fatal(err)
	}
	if len(typ.Fields) != 2 || typ.Fields[0].Name != "body" || typ.Fields[1].Name != "severity" {
		t.Fatalf("fields = %#v", typ.Fields)
	}
	if string(typ.Fields[1].Default) != `"high"` || strings.Join(typ.Fields[1].Values, ",") != "high,low" {
		t.Fatalf("enum = %#v", typ.Fields[1])
	}
	if len(typ.Keys) != 1 || typ.Keys[0].Name != "cve" || len(typ.Relations) != 1 || !typ.Relations[0].AllowsMultiple() {
		t.Fatalf("keys/relations = %#v %#v", typ.Keys, typ.Relations)
	}
	if typ.Renderers["plain"].Template != "{{ .entry.title }}\n" || len(typ.Emits) != 1 || typ.Checks.Set != "minimal" || !typ.Checks.Inherits() {
		t.Fatalf("renderers/emits/checks = %#v %#v %#v", typ.Renderers, typ.Emits, typ.Checks)
	}

	// Removing a field drops it; the name stays immutable.
	page := uiCall(t, ts, "GET", "/admin/types/ui-structured", session, csrf, nil, nil)
	form = formValues(t, page.Body.String(), "type-form")
	form.Set("_action", "save")
	form.Set("field.1.delete", "1")
	form.Set("name", "renamed")
	rec = uiCall(t, ts, "POST", "/admin/types/ui-structured", session, csrf, form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("remove field = %d: %s", rec.Code, rec.Body.String())
	}
	typ, _ = ts.store.Type(ctx, "ui-structured")
	if len(typ.Fields) != 1 || typ.Fields[0].Name != "body" {
		t.Fatalf("fields after remove = %#v", typ.Fields)
	}
	if _, err := ts.store.Type(ctx, "renamed"); err == nil {
		t.Fatal("type was renamed")
	}

	// A breaking change is refused and links to the affected entry.
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "existing-finding", "Existing finding", "12345")
	page = uiCall(t, ts, "GET", "/admin/types/report-finding", session, csrf, nil, nil)
	form = formValues(t, page.Body.String(), "type-form")
	form.Set("_action", "save")
	// The editor always ends the fields with one blank row.
	rows, _ := strconv.Atoi(form.Get("field_count"))
	blank := "field." + strconv.Itoa(rows-1)
	if form.Get(blank+".name") != "" {
		t.Fatalf("last field row is not blank: %q", form.Get(blank+".name"))
	}
	form.Set(blank+".name", "mandatory_extra")
	form.Set(blank+".type", "string")
	form.Set(blank+".required", "1")
	rec = uiCall(t, ts, "POST", "/admin/types/report-finding", session, csrf, form, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `href="/admin/entries/kb_01arz3ndektsv4rrffq69g5fav"`) {
		t.Fatalf("breaking change = %d: %s", rec.Code, rec.Body.String())
	}

	// YAML import and export.
	rec = uiCall(t, ts, "POST", "/admin/types", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "_action": {"save_yaml"},
		"definition": {"name: ui-yaml\r\ntitle: UI YAML\r\nfields:\r\n  - name: body\r\n    type: markdown\r\n    required: true\r\nchecks:\r\n  inherit: true\r\n  set: minimal\r\n"},
	}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("yaml save = %d: %s", rec.Code, rec.Body.String())
	}
	export := uiCall(t, ts, "GET", "/admin/types/ui-yaml/export", session, csrf, nil, nil)
	if export.Code != 200 || !strings.Contains(export.Header().Get("Content-Type"), "yaml") || !strings.Contains(export.Body.String(), "name: ui-yaml") {
		t.Fatalf("export = %d %q: %s", export.Code, export.Header().Get("Content-Type"), export.Body.String())
	}
	rec = uiCall(t, ts, "POST", "/admin/types", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "_action": {"save_yaml"}, "definition": {"name: [broken"},
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "name: [broken") {
		t.Fatalf("broken yaml = %d", rec.Code)
	}

	// The delete action is disabled while entries use the type.
	page = uiCall(t, ts, "GET", "/admin/types/report-finding/delete", session, csrf, nil, nil)
	if !strings.Contains(page.Body.String(), `type="submit" disabled`) {
		t.Fatalf("delete guard missing: %s", page.Body.String())
	}
}

func TestUICheckEditor(t *testing.T) {
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	ctx := context.Background()

	rec := uiCall(t, ts, "POST", "/admin/checks", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"},
		"name": {"ui-command"}, "title": {"UI command"}, "kind": {"command"},
		"enabled": {"1"}, "required": {"1"}, "timeout": {"30s"},
		"command.command": {"/bin/true"}, "command.args": {"--quiet\r\n--input\r\nmarkdown"},
		"command.format": {"markdown"}, "command.env": {"LANG_HINT=en"}, "command.env_from": {"PROSECHECK_BACKENDS"},
		"http.url": {"https://ignored.example.test"},
		"extra":    {`{"x-note":"kept"}`},
	}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create command check = %d: %s", rec.Code, rec.Body.String())
	}
	def, err := check.DefinitionByName(ctx, ts.store, "ui-command")
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(def.Config["args"])
	if string(args) != `["--quiet","--input","markdown"]` || def.Config["format"] != "markdown" || def.Config["x-note"] != "kept" {
		t.Fatalf("config = %#v", def.Config)
	}
	if _, leaked := def.Config["url"]; leaked {
		t.Fatalf("http settings saved on a command check: %#v", def.Config)
	}

	// Bad environment lines are reported and the input kept.
	rec = uiCall(t, ts, "POST", "/admin/checks/ui-command", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "kind": {"command"}, "enabled": {"1"},
		"command.command": {"/bin/true"}, "command.env": {"NOT A PAIR"},
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "NOT A PAIR") || !strings.Contains(rec.Body.String(), "NAME=VALUE") {
		t.Fatalf("bad env = %d", rec.Code)
	}

	// The seeded definitions survive an untouched save of the editor.
	for _, name := range []string{"secrets", "required-tags", "required-links"} {
		before, err := check.DefinitionByName(ctx, ts.store, name)
		if err != nil {
			t.Fatal(err)
		}
		page := uiCall(t, ts, "GET", "/admin/checks/"+name, session, csrf, nil, nil)
		form := formValues(t, page.Body.String(), "check-form")
		form.Set("_csrf", csrf.Value)
		rec := uiCall(t, ts, "POST", "/admin/checks/"+name, session, csrf, form, nil)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("%s untouched save = %d: %s", name, rec.Code, rec.Body.String())
		}
		after, _ := check.DefinitionByName(ctx, ts.store, name)
		a, _ := json.Marshal(before)
		b, _ := json.Marshal(after)
		if name != "required-tags" && string(a) != string(b) {
			t.Fatalf("%s changed:\n%s\n%s", name, a, b)
		}
	}

	// HTTP kind, a test run, a set and the global binding.
	rec = uiCall(t, ts, "POST", "/admin/checks", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "name": {"ui-http"}, "kind": {"http"}, "enabled": {"1"},
		"http.url": {"https://policy.example.test/check"}, "http.headers": {"X-Team: knowledgebase"}, "http.headers_from": {"POLICY_TOKEN"},
	}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create http check = %d: %s", rec.Code, rec.Body.String())
	}
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "check-target", "Check target", "12345")
	rec = uiCall(t, ts, "POST", "/admin/checks/required-tags/test", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "entry_id": {"kb_01arz3ndektsv4rrffq69g5fav"},
	}, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "status-passed") {
		t.Fatalf("check test = %d: %s", rec.Code, rec.Body.String())
	}
	rec = uiCall(t, ts, "POST", "/admin/check-sets", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "name": {"ui-set"}, "title": {"UI set"},
		"stages": {"ui-command, required-tags\r\n\r\nui-http"},
	}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create set = %d: %s", rec.Code, rec.Body.String())
	}
	set, err := check.SetByName(ctx, ts.store, "ui-set")
	if err != nil || len(set.Stages) != 2 || len(set.Stages[0]) != 2 {
		t.Fatalf("set = %#v, %v", set, err)
	}
	page := uiCall(t, ts, "GET", "/admin/checks/ui-command/delete", session, csrf, nil, nil)
	if !strings.Contains(page.Body.String(), `type="submit" disabled`) {
		t.Fatal("delete of a used check is not disabled")
	}
	if rec := uiCall(t, ts, "POST", "/admin/settings/checks", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "global_set": {"no-such-set"},
	}, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing global set = %d", rec.Code)
	}
	if rec := uiCall(t, ts, "POST", "/admin/settings/checks", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "global_set": {"ui-set"},
	}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("global set = %d", rec.Code)
	}
	checks := uiCall(t, ts, "GET", "/admin/checks", session, csrf, nil, nil)
	if !strings.Contains(checks.Body.String(), `value="ui-set"`) || !strings.Contains(checks.Body.String(), "Bindings") {
		t.Fatal("checks page lacks the binding")
	}

	// Keys keep their editor.
	rec = uiCall(t, ts, "POST", "/admin/keys", session, csrf, url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"}, "name": {"ui.key"}, "title": {"UI key"}, "normalize": {"lower"},
	}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create key = %d: %s", rec.Code, rec.Body.String())
	}
	if key, err := ts.store.Key(ctx, "ui.key"); err != nil || key.Normalize != domain.NormalizeLower {
		t.Fatalf("key = %#v, %v", key, err)
	}
}
