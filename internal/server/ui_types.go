package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/render"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// The type editor is one form with addressable sections. It works without
// JavaScript: "add" buttons re-render the form with another blank row,
// ordering is a number per field, and removal is a checkbox. The form model
// holds raw strings so invalid input survives a re-render.

var (
	uiFieldKinds   = []string{"string", "text", "markdown", "number", "bool", "enum", "list"}
	uiFieldFormats = []string{"", "url", "cwe", "cve", "command", "code", "host"}
	uiScopes       = []string{"entry", "selection"}
)

// maxFormRows caps the rows read from one section of a submitted form.
const maxFormRows = 200

// sampleEntryID is the ID of the generated preview entry. It is never stored.
const sampleEntryID = "kb_01arz3ndektsv4rrffq69g5fav"

type typeForm struct {
	IsNew         bool
	BaseRev       string
	Name          string
	Title         string
	Group         string
	Description   string
	DefaultFormat string
	Fields        []fieldRow
	Keys          []keyBindingRow
	Relations     []relationRow
	Renderers     []rendererRow
	Emits         []emitRow
	Inherit       bool
	Set           string
	YAML          string
	EmitInputs    string
}

type fieldRow struct {
	Index       int
	Name        string
	Label       string
	Description string
	Type        string
	Default     string
	Min         string
	Max         string
	MinLength   string
	MaxLength   string
	Values      string
	Pattern     string
	Format      string
	Of          string
	Order       string
	Required    bool
	Delete      bool
}

// HasDetails reports whether the constraint panel should start open.
func (f fieldRow) HasDetails() bool {
	return f.Description != "" || f.Default != "" || f.Min != "" || f.Max != "" ||
		f.MinLength != "" || f.MaxLength != "" || f.Values != "" || f.Pattern != "" ||
		f.Format != "" || f.Of != ""
}

type keyBindingRow struct {
	Name     string
	Title    string
	Bound    bool
	Required bool
}

type relationRow struct {
	Index       int
	Name        string
	Label       string
	Description string
	Targets     string
	Multiple    bool
	Required    bool
	Delete      bool
}

type rendererRow struct {
	Index    int
	Name     string
	Scope    string
	Template string
	Delete   bool
}

type emitRow struct {
	Index       int
	Name        string
	Kind        string
	Description string
	Template    string
	Delete      bool
}

type previewOutput struct {
	Kind     string
	Name     string
	HTML     template.HTML
	Text     string
	Problems domain.Problems
}

type typePreview struct {
	Source  string
	Outputs []previewOutput
}

type typeEditData struct {
	Form         typeForm
	Saved        *domain.Type
	Problems     domain.Problems
	Errors       map[string]string
	Error        string
	EntryCount   int
	Entries      []*domain.Entry
	Sets         []string
	SetMissing   bool
	FieldKinds   []string
	FieldFormats []string
	Scopes       []string
	Formats      []string
	Preview      *typePreview
}

func starterType() *domain.Type {
	inherit := true
	return &domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
		Fields: []domain.Field{{Name: "body", Label: "Body", Type: domain.FieldMarkdown, Required: true}},
		Checks: domain.CheckBinding{Inherit: &inherit, Set: "minimal"},
	}
}

func formatFloat(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func typeFormFrom(typ *domain.Type, registry []*domain.KeyDef, isNew bool) typeForm {
	form := typeForm{
		IsNew: isNew, BaseRev: typ.Rev, Name: typ.Name, Title: typ.Title, Group: typ.Group,
		Description: typ.Description, DefaultFormat: typ.DefaultFormat,
		Inherit: typ.Checks.Inherits(), Set: typ.Checks.Set,
	}
	for i, field := range typ.Fields {
		row := fieldRow{
			Index: i, Name: field.Name, Label: field.Label, Description: field.Description,
			Type: string(field.Type), Required: field.Required, Pattern: field.Pattern,
			Format: string(field.Format), Of: string(field.Of), Order: strconv.Itoa(i + 1),
			Values: strings.Join(field.Values, ", "), Default: defaultText(field),
		}
		if field.Min != nil {
			row.Min = formatFloat(*field.Min)
		}
		if field.Max != nil {
			row.Max = formatFloat(*field.Max)
		}
		if field.MinLength != nil {
			row.MinLength = strconv.Itoa(*field.MinLength)
		}
		if field.MaxLength != nil {
			row.MaxLength = strconv.Itoa(*field.MaxLength)
		}
		form.Fields = append(form.Fields, row)
	}
	form.Keys = keyBindingRows(typ.Keys, registry)
	for i, relation := range typ.Relations {
		form.Relations = append(form.Relations, relationRow{
			Index: i, Name: relation.Name, Label: relation.Label, Description: relation.Description,
			Targets: strings.Join(relation.TargetTypes, ", "), Multiple: relation.AllowsMultiple(),
			Required: relation.Required,
		})
	}
	for i, name := range sortedMapKeys(typ.Renderers) {
		renderer := typ.Renderers[name]
		form.Renderers = append(form.Renderers, rendererRow{
			Index: i, Name: name, Scope: string(renderer.ScopeOrEntry()), Template: renderer.Template,
		})
	}
	for i, emit := range typ.Emits {
		form.Emits = append(form.Emits, emitRow{
			Index: i, Name: emit.Name, Kind: emit.Kind, Description: emit.Description, Template: emit.Template,
		})
	}
	if data, err := render.EncodeTypeYAML(typ); err == nil {
		form.YAML = string(data)
	}
	form.ensureBlankRows()
	return form
}

// keyBindingRows lists the type's bindings first, in type order, then the
// rest of the registry by name, so saving an untouched form keeps the order.
func keyBindingRows(bindings []domain.KeyBinding, registry []*domain.KeyDef) []keyBindingRow {
	titles := make(map[string]string, len(registry))
	for _, key := range registry {
		titles[key.Name] = key.Title
	}
	seen := make(map[string]bool, len(bindings))
	rows := make([]keyBindingRow, 0, len(registry))
	for _, binding := range bindings {
		seen[binding.Name] = true
		rows = append(rows, keyBindingRow{Name: binding.Name, Title: titles[binding.Name], Bound: true, Required: binding.Required})
	}
	names := make([]string, 0, len(registry))
	for _, key := range registry {
		if !seen[key.Name] {
			names = append(names, key.Name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		rows = append(rows, keyBindingRow{Name: name, Title: titles[name]})
	}
	return rows
}

func defaultText(field domain.Field) string {
	if len(field.Default) == 0 {
		return ""
	}
	switch field.Type {
	case domain.FieldString, domain.FieldText, domain.FieldMarkdown, domain.FieldEnum:
		var text string
		if err := json.Unmarshal(field.Default, &text); err == nil {
			return text
		}
	case domain.FieldList:
		var values []string
		if err := json.Unmarshal(field.Default, &values); err == nil {
			return strings.Join(values, ", ")
		}
	}
	return string(field.Default)
}

// ensureBlankRows leaves one empty row at the end of each repeatable section
// so a new field, relation, renderer or emit can be added without JavaScript.
func (f *typeForm) ensureBlankRows() {
	if n := len(f.Fields); n == 0 || f.Fields[n-1].Name != "" {
		f.addFieldRow()
	}
	if n := len(f.Relations); n == 0 || f.Relations[n-1].Name != "" {
		f.addRelationRow()
	}
	if n := len(f.Renderers); n == 0 || f.Renderers[n-1].Name != "" {
		f.addRendererRow()
	}
	if n := len(f.Emits); n == 0 || f.Emits[n-1].Name != "" {
		f.addEmitRow()
	}
}

func (f *typeForm) addFieldRow() {
	f.Fields = append(f.Fields, fieldRow{Index: len(f.Fields), Type: "string", Order: strconv.Itoa(len(f.Fields) + 1)})
}

func (f *typeForm) addRelationRow() {
	f.Relations = append(f.Relations, relationRow{Index: len(f.Relations), Multiple: true})
}

func (f *typeForm) addRendererRow() {
	f.Renderers = append(f.Renderers, rendererRow{Index: len(f.Renderers), Scope: "entry"})
}

func (f *typeForm) addEmitRow() {
	f.Emits = append(f.Emits, emitRow{Index: len(f.Emits)})
}

func formCount(r *http.Request, name string) int {
	n, err := strconv.Atoi(r.FormValue(name))
	if err != nil || n < 0 {
		return 0
	}
	if n > maxFormRows {
		return maxFormRows
	}
	return n
}

func formTrim(r *http.Request, name string) string { return strings.TrimSpace(r.FormValue(name)) }

func formBool(r *http.Request, name string) bool { return r.FormValue(name) == "1" }

func parseTypeForm(r *http.Request, registry []*domain.KeyDef, pathName string) typeForm {
	form := typeForm{
		IsNew: pathName == "", BaseRev: r.FormValue("base_rev"),
		Name: formTrim(r, "name"), Title: formTrim(r, "title"), Group: formTrim(r, "group"),
		Description: strings.TrimSpace(formText(r, "description")), DefaultFormat: formTrim(r, "default_format"),
		Inherit: formBool(r, "checks.inherit"), Set: formTrim(r, "checks.set"),
		YAML: formText(r, "definition"), EmitInputs: formText(r, "emit_inputs"),
	}
	if pathName != "" {
		form.Name = pathName
	}
	for i := 0; i < formCount(r, "field_count"); i++ {
		p := fmt.Sprintf("field.%d.", i)
		form.Fields = append(form.Fields, fieldRow{
			Index: i, Name: formTrim(r, p+"name"), Label: formTrim(r, p+"label"),
			Description: formTrim(r, p+"description"), Type: formTrim(r, p+"type"),
			Default: r.FormValue(p + "default"), Min: formTrim(r, p+"min"), Max: formTrim(r, p+"max"),
			MinLength: formTrim(r, p+"min_length"), MaxLength: formTrim(r, p+"max_length"),
			Values: formTrim(r, p+"values"), Pattern: r.FormValue(p + "pattern"),
			Format: formTrim(r, p+"format"), Of: formTrim(r, p+"of"), Order: formTrim(r, p+"order"),
			Required: formBool(r, p+"required"), Delete: formBool(r, p+"delete"),
		})
	}
	// key_order carries the rows' order, so bindings keep the type's order
	// rather than the registry's. Unknown names are ignored.
	known := make(map[string]bool, len(registry))
	for _, key := range registry {
		known[key.Name] = true
	}
	order := make([]string, 0, len(registry))
	listed := make(map[string]bool, len(registry))
	for _, name := range r.Form["key_order"] {
		if known[name] && !listed[name] {
			listed[name] = true
			order = append(order, name)
		}
	}
	for _, key := range registry {
		if !listed[key.Name] {
			order = append(order, key.Name)
		}
	}
	bindings := make([]domain.KeyBinding, 0)
	for _, name := range order {
		if formBool(r, "key."+name+".bound") {
			bindings = append(bindings, domain.KeyBinding{Name: name, Required: formBool(r, "key."+name+".required")})
		}
	}
	form.Keys = keyBindingRows(bindings, registry)
	for _, row := range form.Keys {
		// Keep a required flag the admin ticked on an unbound key, so the
		// form shows exactly what was submitted.
		if !row.Bound && formBool(r, "key."+row.Name+".required") {
			for i := range form.Keys {
				if form.Keys[i].Name == row.Name {
					form.Keys[i].Required = true
				}
			}
		}
	}
	for i := 0; i < formCount(r, "relation_count"); i++ {
		p := fmt.Sprintf("relation.%d.", i)
		form.Relations = append(form.Relations, relationRow{
			Index: i, Name: formTrim(r, p+"name"), Label: formTrim(r, p+"label"),
			Description: formTrim(r, p+"description"), Targets: formTrim(r, p+"targets"),
			Multiple: formBool(r, p+"multiple"), Required: formBool(r, p+"required"),
			Delete: formBool(r, p+"delete"),
		})
	}
	for i := 0; i < formCount(r, "renderer_count"); i++ {
		p := fmt.Sprintf("renderer.%d.", i)
		form.Renderers = append(form.Renderers, rendererRow{
			Index: i, Name: formTrim(r, p+"name"), Scope: formTrim(r, p+"scope"),
			Template: formText(r, p+"template"), Delete: formBool(r, p+"delete"),
		})
	}
	for i := 0; i < formCount(r, "emit_count"); i++ {
		p := fmt.Sprintf("emit.%d.", i)
		form.Emits = append(form.Emits, emitRow{
			Index: i, Name: formTrim(r, p+"name"), Kind: formTrim(r, p+"kind"),
			Description: formTrim(r, p+"description"), Template: formText(r, p+"template"),
			Delete: formBool(r, p+"delete"),
		})
	}
	return form
}

func optionalFloat(raw string) (*float64, bool) {
	if raw == "" {
		return nil, true
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil, false
	}
	return &v, true
}

func optionalInt(raw string) (*int, bool) {
	if raw == "" {
		return nil, true
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return nil, false
	}
	return &v, true
}

// parseFieldDefault turns the form's default text into the JSON default for
// the field's kind: text kinds take the raw text, lists take a comma list or
// a JSON array, numbers and booleans their literal.
func parseFieldDefault(kind domain.FieldType, raw string) (json.RawMessage, error) {
	switch kind {
	case domain.FieldString, domain.FieldText, domain.FieldMarkdown, domain.FieldEnum:
		return json.Marshal(raw)
	case domain.FieldNumber:
		v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return nil, errors.New("must be a number")
		}
		return json.Marshal(v)
	case domain.FieldBool:
		v, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return nil, errors.New("must be true or false")
		}
		return json.Marshal(v)
	case domain.FieldList:
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "[") {
			var values []string
			if err := json.Unmarshal([]byte(trimmed), &values); err != nil {
				return nil, errors.New("must be a JSON array of strings or a comma list")
			}
			return json.Marshal(values)
		}
		return json.Marshal(splitCSV(trimmed))
	default:
		return nil, errors.New("choose the field kind first")
	}
}

// toType converts the form to a type definition. Input errors (a number that
// is not a number, a duplicate renderer) are keyed by input name; the domain
// validator reports everything else when the store saves the type.
func (f typeForm) toType() (*domain.Type, map[string]string) {
	errs := make(map[string]string)
	typ := &domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
		Name: f.Name, Title: f.Title, Group: f.Group, Description: f.Description,
		DefaultFormat: f.DefaultFormat, Fields: []domain.Field{},
	}
	type orderedField struct {
		order float64
		field domain.Field
	}
	var ordered []orderedField
	for _, row := range f.Fields {
		if row.Delete || row.Name == "" {
			continue
		}
		p := fmt.Sprintf("field.%d.", row.Index)
		field := domain.Field{
			Name: row.Name, Label: row.Label, Description: row.Description,
			Type: domain.FieldType(row.Type), Required: row.Required, Pattern: row.Pattern,
			Format: domain.FieldFormat(row.Format), Of: domain.FieldType(row.Of),
		}
		var ok bool
		if field.Min, ok = optionalFloat(row.Min); !ok {
			errs[p+"min"] = "must be a number"
		}
		if field.Max, ok = optionalFloat(row.Max); !ok {
			errs[p+"max"] = "must be a number"
		}
		if field.MinLength, ok = optionalInt(row.MinLength); !ok {
			errs[p+"min_length"] = "must be a whole number"
		}
		if field.MaxLength, ok = optionalInt(row.MaxLength); !ok {
			errs[p+"max_length"] = "must be a whole number"
		}
		if row.Values != "" {
			field.Values = splitCSV(row.Values)
		}
		if row.Default != "" {
			value, err := parseFieldDefault(field.Type, row.Default)
			if err != nil {
				errs[p+"default"] = err.Error()
			} else {
				field.Default = value
			}
		}
		order := float64(row.Index + 1)
		if row.Order != "" {
			v, err := strconv.ParseFloat(row.Order, 64)
			if err != nil {
				errs[p+"order"] = "must be a number"
			} else {
				order = v
			}
		}
		ordered = append(ordered, orderedField{order: order, field: field})
	}
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].order < ordered[j].order })
	for _, item := range ordered {
		typ.Fields = append(typ.Fields, item.field)
	}
	for _, row := range f.Keys {
		if row.Bound {
			typ.Keys = append(typ.Keys, domain.KeyBinding{Name: row.Name, Required: row.Required})
		}
	}
	for _, row := range f.Relations {
		if row.Delete || row.Name == "" {
			continue
		}
		multiple := row.Multiple
		typ.Relations = append(typ.Relations, domain.Relation{
			Name: row.Name, Label: row.Label, Description: row.Description,
			TargetTypes: splitCSV(row.Targets), Multiple: &multiple, Required: row.Required,
		})
	}
	for _, row := range f.Renderers {
		if row.Delete || row.Name == "" {
			continue
		}
		if typ.Renderers == nil {
			typ.Renderers = make(map[string]domain.Renderer)
		}
		if _, dup := typ.Renderers[row.Name]; dup {
			errs[fmt.Sprintf("renderer.%d.name", row.Index)] = "another renderer has this name"
			continue
		}
		typ.Renderers[row.Name] = domain.Renderer{Scope: domain.RendererScope(row.Scope), Template: row.Template}
	}
	for _, row := range f.Emits {
		if row.Delete || row.Name == "" {
			continue
		}
		typ.Emits = append(typ.Emits, domain.Emit{
			Name: row.Name, Kind: row.Kind, Description: row.Description, Template: row.Template,
		})
	}
	inherit := f.Inherit
	typ.Checks = domain.CheckBinding{Inherit: &inherit, Set: f.Set}
	return typ, errs
}

// --- handlers -------------------------------------------------------------

func (s *Server) typeEditPage(w http.ResponseWriter, r *http.Request, status int, data typeEditData) {
	ctx := r.Context()
	if data.Errors == nil {
		data.Errors = map[string]string{}
	}
	data.FieldKinds, data.FieldFormats, data.Scopes = uiFieldKinds, uiFieldFormats, uiScopes
	if sets, err := check.Sets(ctx, s.store); err == nil {
		data.Sets = sortedMapKeys(sets)
		if data.Form.Set != "" {
			if _, ok := sets[data.Form.Set]; !ok {
				data.SetMissing = true
			}
		}
	}
	data.Formats = []string{"markdown", "text"}
	for _, row := range data.Form.Renderers {
		if row.Name != "" && row.Name != "markdown" && row.Name != "text" && !row.Delete {
			data.Formats = append(data.Formats, row.Name)
		}
	}
	if !data.Form.IsNew {
		if page, err := s.store.ListEntries(ctx, store.EntryFilter{Type: data.Form.Name, Limit: 5}); err == nil {
			data.EntryCount, data.Entries = page.Total, page.Entries
		}
		if data.Saved == nil {
			data.Saved, _ = s.store.Type(ctx, data.Form.Name)
		}
	}
	title := "New type"
	if !data.Form.IsNew {
		title = "Type " + data.Form.Name
	}
	page := s.newUIPage(r, title, "types")
	page.Data = data
	s.renderUI(w, r, status, "type_edit", page)
}

func (s *Server) handleUITypeNew(w http.ResponseWriter, r *http.Request) {
	registry, err := s.store.Keys(r.Context())
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Type editor unavailable", err.Error())
		return
	}
	s.typeEditPage(w, r, http.StatusOK, typeEditData{Form: typeFormFrom(starterType(), registry, true)})
}

func (s *Server) handleUITypeEdit(w http.ResponseWriter, r *http.Request) {
	typ, err := s.store.Type(r.Context(), r.PathValue("name"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Type not found", "That type is not registered.")
		return
	}
	registry, err := s.store.Keys(r.Context())
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Type editor unavailable", err.Error())
		return
	}
	s.typeEditPage(w, r, http.StatusOK, typeEditData{Form: typeFormFrom(typ, registry, false), Saved: typ})
}

func (s *Server) handleUITypeSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pathName := r.PathValue("name")
	registry, err := s.store.Keys(ctx)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Type editor unavailable", err.Error())
		return
	}
	form := parseTypeForm(r, registry, pathName)
	action := r.FormValue("_action")
	switch action {
	case "add_field", "add_relation", "add_renderer", "add_emit":
		switch action {
		case "add_field":
			form.addFieldRow()
		case "add_relation":
			form.addRelationRow()
		case "add_renderer":
			form.addRendererRow()
		case "add_emit":
			form.addEmitRow()
		}
		s.typeEditPage(w, r, http.StatusOK, typeEditData{Form: form})
		return
	case "save_yaml":
		s.saveTypeYAML(w, r, form, pathName)
		return
	}
	typ, inputErrors := form.toType()
	if len(inputErrors) == 0 {
		if data, err := render.EncodeTypeYAML(typ); err == nil {
			form.YAML = string(data)
		}
	}
	if action == "preview" {
		data := typeEditData{Form: form, Errors: inputErrors}
		if len(inputErrors) == 0 {
			preview, problems, previewErrors := s.typePreview(ctx, typ, form.IsNew, form.EmitInputs)
			data.Preview, data.Problems = preview, problems
			for name, message := range previewErrors {
				data.Errors[name] = message
			}
		}
		form.ensureBlankRows()
		data.Form = form
		s.typeEditPage(w, r, http.StatusOK, data)
		return
	}
	if len(inputErrors) > 0 {
		form.ensureBlankRows()
		s.typeEditPage(w, r, http.StatusUnprocessableEntity, typeEditData{
			Form: form, Errors: inputErrors, Error: "Some inputs need fixing before the type can be saved.",
		})
		return
	}
	s.putTypeFromUI(w, r, form, typ)
}

func (s *Server) saveTypeYAML(w http.ResponseWriter, r *http.Request, form typeForm, pathName string) {
	typ, err := render.ParseTypeYAML([]byte(form.YAML))
	if err != nil {
		form.ensureBlankRows()
		s.typeEditPage(w, r, http.StatusUnprocessableEntity, typeEditData{Form: form, Error: "YAML: " + err.Error()})
		return
	}
	if pathName != "" && typ.Name != pathName {
		form.ensureBlankRows()
		s.typeEditPage(w, r, http.StatusUnprocessableEntity, typeEditData{Form: form, Error: "The YAML name must stay " + pathName + "; a type cannot be renamed."})
		return
	}
	s.putTypeFromUI(w, r, form, typ)
}

func (s *Server) putTypeFromUI(w http.ResponseWriter, r *http.Request, form typeForm, typ *domain.Type) {
	baseRev := ""
	if !form.IsNew {
		baseRev = form.BaseRev
	}
	saved, err := s.store.PutType(r.Context(), typ, baseRev, s.actor(r))
	if err != nil {
		problems, message := validationOrError(err)
		if errors.Is(err, store.ErrStale) {
			message = "The type changed since this form was opened. Reload it and apply the edit again."
		}
		form.ensureBlankRows()
		s.typeEditPage(w, r, http.StatusUnprocessableEntity, typeEditData{Form: form, Problems: problems, Error: message})
		return
	}
	http.Redirect(w, r, "/admin/types/"+saved.Name+"?notice=Saved", http.StatusSeeOther)
}

// typePreview renders every renderer and emit of a candidate type against a
// sample: the most recent entry of the type, or a generated one.
func (s *Server) typePreview(ctx context.Context, typ *domain.Type, isNew bool, inputsText string) (*typePreview, domain.Problems, map[string]string) {
	snapshot, err := s.store.Snapshot(ctx)
	if err != nil {
		return nil, domain.Problems{domain.NewProblem(domain.RuleInput, "%s", err.Error())}, nil
	}
	snapshot.AddType(typ)
	if problems := domain.ValidateType(typ, snapshot); problems.HasErrors() {
		return nil, problems, nil
	}
	errs := make(map[string]string)
	inputs, err := parseSampleInputs(inputsText)
	if err != nil {
		errs["emit_inputs"] = err.Error()
	}
	preview := &typePreview{Source: "a generated sample entry"}
	var sample *domain.Entry
	if !isNew {
		if page, err := s.store.ListEntries(ctx, store.EntryFilter{Type: typ.Name, Limit: 1}); err == nil && len(page.Entries) > 0 {
			sample = page.Entries[0]
			preview.Source = "the entry " + sample.Slug
		}
	}
	if sample == nil {
		sample = sampleEntry(typ)
	}
	for _, format := range entryFormats(typ) {
		out, problems := s.renderer.Render(ctx, snapshot, typ, []*domain.Entry{sample}, format)
		item := previewOutput{Kind: "renderer", Name: format, Problems: problems}
		if !problems.HasErrors() {
			if format == "markdown" {
				item.HTML = renderMarkdown(out)
			} else {
				item.Text = out
			}
		}
		preview.Outputs = append(preview.Outputs, item)
	}
	for _, emit := range typ.Emits {
		out, problems := s.renderer.Emit(ctx, snapshot, typ, sample, emit.Name, inputs)
		preview.Outputs = append(preview.Outputs, previewOutput{
			Kind: "emit", Name: emit.Name, Problems: problems, Text: prettyRecords(out),
		})
	}
	return preview, nil, errs
}

func parseSampleInputs(text string) ([]any, error) {
	var inputs []any
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var value any
		if err := json.Unmarshal([]byte(line), &value); err != nil {
			return nil, fmt.Errorf("line %d is not a JSON record: %v", i+1, err)
		}
		inputs = append(inputs, value)
	}
	return inputs, nil
}

// prettyRecords indents each JSON line of an emit's output; other text is
// returned as is.
func prettyRecords(out string) string {
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var buf bytes.Buffer
		if err := json.Indent(&buf, []byte(line), "", "  "); err != nil {
			return out
		}
		b.Write(buf.Bytes())
		b.WriteByte('\n')
	}
	return b.String()
}

// sampleEntry builds a preview entry from a type's defaults and placeholder
// values. It is never stored and need not satisfy every constraint.
func sampleEntry(typ *domain.Type) *domain.Entry {
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: sampleEntryID, Type: typ.Name, Slug: "sample-" + typ.Name,
		Title: "Sample " + strings.ToLower(typ.Title), Summary: "A generated sample for previews.",
		Content: map[string]any{}, Tags: []string{"sample"}, Keys: map[string][]string{},
	}
	for _, field := range typ.Fields {
		if len(field.Default) > 0 {
			var value any
			if err := json.Unmarshal(field.Default, &value); err == nil {
				entry.Content[field.Name] = value
				continue
			}
		}
		label := field.LabelText()
		switch field.Type {
		case domain.FieldMarkdown:
			entry.Content[field.Name] = "Sample **" + label + "** text."
		case domain.FieldNumber:
			value := 1.0
			if field.Min != nil {
				value = *field.Min
			} else if field.Max != nil && *field.Max < value {
				value = *field.Max
			}
			entry.Content[field.Name] = value
		case domain.FieldBool:
			entry.Content[field.Name] = true
		case domain.FieldEnum:
			if len(field.Values) > 0 {
				entry.Content[field.Name] = field.Values[0]
			}
		case domain.FieldList:
			entry.Content[field.Name] = []any{"sample"}
		default:
			entry.Content[field.Name] = "Sample " + label
		}
	}
	return entry
}

type typeDeleteData struct {
	Type       *domain.Type
	EntryCount int
	Problems   domain.Problems
	Error      string
}

func (s *Server) handleUITypeDelete(w http.ResponseWriter, r *http.Request) {
	typ, err := s.store.Type(r.Context(), r.PathValue("name"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Type not found", "That type is not registered.")
		return
	}
	data := typeDeleteData{Type: typ}
	if page, err := s.store.ListEntries(r.Context(), store.EntryFilter{Type: typ.Name, Limit: 1}); err == nil {
		data.EntryCount = page.Total
	}
	page := s.newUIPage(r, "Delete type "+typ.Name, "types")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "type_delete", page)
}

func (s *Server) handleUITypeDeleteSubmit(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.store.DeleteType(r.Context(), name, s.actor(r)); err != nil {
		problems, message := validationOrError(err)
		typ, _ := s.store.Type(r.Context(), name)
		if typ == nil {
			typ = &domain.Type{Name: name, Title: name}
		}
		data := typeDeleteData{Type: typ, Problems: problems, Error: message}
		if page, err := s.store.ListEntries(r.Context(), store.EntryFilter{Type: name, Limit: 1}); err == nil {
			data.EntryCount = page.Total
		}
		page := s.newUIPage(r, "Delete type "+name, "types")
		page.Data = data
		s.renderUI(w, r, http.StatusConflict, "type_delete", page)
		return
	}
	http.Redirect(w, r, "/admin/types?notice=Type+deleted", http.StatusSeeOther)
}

func (s *Server) handleUITypeExport(w http.ResponseWriter, r *http.Request) {
	typ, err := s.store.Type(r.Context(), r.PathValue("name"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Type not found", "That type is not registered.")
		return
	}
	data, err := render.EncodeTypeYAML(typ)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Export failed", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+typ.Name+`.yaml"`)
	_, _ = w.Write(data)
}
