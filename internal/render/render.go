// Package render turns entries into Markdown, text, custom formats and record
// projections. Renderers and emits are sandboxed text/template programmes with
// a fixed function set; custom code belongs in checks (ADR 0009). See
// .design/05-rendering-and-projections.md.
package render

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

const (
	// DefaultTimeout is the execution deadline for one template.
	DefaultTimeout = 2 * time.Second
	// DefaultMaxOutput is the output cap for one document.
	DefaultMaxOutput = 4 * 1024 * 1024
)

var (
	errOutputLimit = errors.New("render output limit")
	errDeadline    = errors.New("render deadline")
)

// Engine parses and caches templates and executes them with a fixed function
// set, a clock and a deadline. The zero value behaves like New.
type Engine struct {
	mu        sync.Mutex
	cache     map[string]*template.Template
	now       func() time.Time
	timeout   time.Duration
	maxOutput int
}

// New returns an engine with the real clock and the documented limits.
func New() *Engine {
	return &Engine{now: time.Now}
}

// WithClock sets the clock used for .now and deadlines. A nil clock restores
// time.Now. Tests use this to make output deterministic.
func (e *Engine) WithClock(now func() time.Time) *Engine {
	e.now = now
	return e
}

// WithTimeout sets the per-document deadline. Zero restores the default; a
// negative value makes the next execution time out immediately.
func (e *Engine) WithTimeout(d time.Duration) *Engine {
	e.timeout = d
	return e
}

// WithMaxOutput sets the per-document output cap. Zero restores the default.
func (e *Engine) WithMaxOutput(n int) *Engine {
	e.maxOutput = n
	return e
}

func (e *Engine) clock() time.Time {
	if e.now != nil {
		return e.now()
	}
	return time.Now()
}

func (e *Engine) deadline() time.Duration {
	if e.timeout == 0 {
		return DefaultTimeout
	}
	return e.timeout
}

func (e *Engine) limit() int {
	if e.maxOutput <= 0 {
		return DefaultMaxOutput
	}
	return e.maxOutput
}

// Data is the template data for renderers and emits. Only exported fields are
// visible to templates.
type Data struct {
	Entry   *domain.Entry
	Type    *domain.Type
	Links   map[string][]LinkView
	Entries []*domain.Entry
	Format  string
	Now     string
	Inputs  []any
	Input   any
}

// LinkView is one resolved outgoing link. The default renderers and templates
// use it to name a target without exposing the whole record.
type LinkView struct {
	ID      string
	Slug    string
	Title   string
	Summary string
	Type    string
}

// DefaultFormat returns the format a type uses when none is named.
func (e *Engine) DefaultFormat(t *domain.Type) string {
	if t == nil || t.DefaultFormat == "" {
		return "markdown"
	}
	return t.DefaultFormat
}

// Render renders one or more entries in format. An empty format uses the
// type's default. Entry-scope documents are concatenated with one blank line;
// a selection-scope format produces one document. On error the result is empty
// and p contains a render problem, never a partial document.
func (e *Engine) Render(ctx context.Context, w domain.World, t *domain.Type, entries []*domain.Entry, format string) (string, domain.Problems) {
	if t == nil {
		return "", renderProblem("", "type is null")
	}
	if len(entries) == 0 {
		return "", nil
	}
	for _, entry := range entries {
		if entry == nil {
			return "", renderProblem("", "entry is null")
		}
	}
	if format == "" {
		format = e.DefaultFormat(t)
	}
	if format == "json" {
		return e.renderJSON(entries)
	}

	renderer, defined := t.Renderers[format]
	builtin := format == "markdown" || format == "text"
	if !defined && !builtin {
		return "", renderProblem("", "type %q has no renderer %q", t.Name, format)
	}
	scope := domain.ScopeEntry
	if defined {
		scope = renderer.ScopeOrEntry()
	}
	if scope == domain.ScopeSelection {
		return e.renderDocument(ctx, w, t, entries, format, renderer.Template, true)
	}

	docs := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry == nil {
			return "", renderProblem("", "entry is null")
		}
		doc, p := e.renderDocument(ctx, w, t, []*domain.Entry{entry}, format, renderer.Template, false)
		if p.HasErrors() {
			return "", p
		}
		docs = append(docs, doc)
	}
	out := strings.Join(docs, "\n")
	if len(out) > e.limit() {
		return "", renderProblem("", "render output exceeds %d bytes", e.limit())
	}
	return out, nil
}

func (e *Engine) renderDocument(ctx context.Context, w domain.World, t *domain.Type, entries []*domain.Entry, format, text string, selection bool) (string, domain.Problems) {
	var doc string
	var p domain.Problems
	if text == "" {
		if format != "markdown" && format != "text" {
			return "", renderProblem(entryID(entries), "type %q renderer %q has no template", t.Name, format)
		}
		docs := make([]string, 0, len(entries))
		for _, entry := range entries {
			var one string
			if format == "markdown" {
				one = defaultMarkdown(w, t, entry)
			} else {
				one = defaultText(w, t, entry)
			}
			normalized, ok := normalizeDocument(one)
			if !ok {
				return "", renderProblem(entry.ID, "default %s renderer produced no output", format)
			}
			docs = append(docs, normalized)
		}
		doc = strings.Join(docs, "\n")
	} else {
		data := e.data(w, t, entries, format, selection, nil)
		doc, p = e.execute(ctx, "render", t.Name+"\x00"+format, text, data)
		if p.HasErrors() {
			return "", withEntry(p, entryID(entries))
		}
	}
	normalized, ok := normalizeDocument(doc)
	if !ok {
		return "", renderProblem(entryID(entries), "renderer %q produced no output for a non-empty entry", format)
	}
	if len(normalized) > e.limit() {
		return "", renderProblem(entryID(entries), "render output exceeds %d bytes", e.limit())
	}
	return normalized, nil
}

func (e *Engine) data(w domain.World, t *domain.Type, entries []*domain.Entry, format string, selection bool, inputs []any) Data {
	data := Data{
		Type:    t,
		Entries: []*domain.Entry{},
		Links:   map[string][]LinkView{},
		Format:  format,
		Now:     e.clock().UTC().Format(time.RFC3339),
		Inputs:  []any{},
	}
	if len(inputs) > 0 {
		data.Inputs = inputs
		data.Input = inputs[0]
	}
	if selection {
		data.Entries = entries
		return data
	}
	if len(entries) > 0 {
		data.Entry = entries[0]
		data.Links = resolveLinks(w, entries[0])
	}
	return data
}

// templateData exposes the documented lower-case names: .entry, .type,
// .links, .entries, .format, .now, .inputs and .input. Entry and type fields
// are maps with the record's JSON names, because Go template field names are
// case-sensitive and the record names are lower-case.
func (d Data) templateData() map[string]any {
	var entry any
	if d.Entry != nil {
		entry = entryTemplateView(d.Entry)
	}
	entries := make([]map[string]any, 0, len(d.Entries))
	for _, e := range d.Entries {
		if e != nil {
			entries = append(entries, entryTemplateView(e))
		}
	}
	links := make(map[string][]map[string]any, len(d.Links))
	for relation, views := range d.Links {
		for _, view := range views {
			links[relation] = append(links[relation], map[string]any{
				"id": view.ID, "slug": view.Slug, "title": view.Title,
				"summary": view.Summary, "type": view.Type,
			})
		}
	}
	var typ any
	if d.Type != nil {
		typ = typeTemplateView(d.Type)
	}
	return map[string]any{
		"entry":   entry,
		"type":    typ,
		"links":   links,
		"entries": entries,
		"format":  d.Format,
		"now":     d.Now,
		"inputs":  d.Inputs,
		"input":   d.Input,
	}
}

func entryTemplateView(e *domain.Entry) map[string]any {
	links := make([]map[string]any, 0, len(e.Links))
	for _, link := range e.Links {
		links = append(links, map[string]any{
			"relation": link.Relation, "target": link.Target,
		})
	}
	extra, _ := e.TopLevelExtras()
	used, _ := e.UsedFields()
	return map[string]any{
		"kind":           e.Kind,
		"schema_version": e.SchemaVersion,
		"id":             e.ID,
		"type":           e.Type,
		"slug":           e.Slug,
		"title":          e.Title,
		"summary":        e.Summary,
		"content":        e.Content,
		"extra":          extra,
		"used_fields":    used,
		"tags":           e.Tags,
		"keys":           e.Keys,
		"links":          links,
		"rev":            e.Rev,
		"created_at":     e.CreatedAt,
		"updated_at":     e.UpdatedAt,
		"status":         e.Status,
	}
}

func typeTemplateView(t *domain.Type) map[string]any {
	fields := make([]map[string]any, 0, len(t.Fields))
	for i := range t.Fields {
		f := &t.Fields[i]
		var def any
		if len(f.Default) > 0 {
			_ = json.Unmarshal(f.Default, &def)
		}
		fields = append(fields, map[string]any{
			"name": f.Name, "label": f.LabelText(), "description": f.Description,
			"type": f.Type, "required": f.Required, "default": def,
			"min": f.Min, "max": f.Max, "min_length": f.MinLength,
			"max_length": f.MaxLength, "values": f.Values, "pattern": f.Pattern,
			"format": f.Format, "of": f.Of,
		})
	}
	keys := make([]map[string]any, 0, len(t.Keys))
	for _, key := range t.Keys {
		keys = append(keys, map[string]any{"name": key.Name, "required": key.Required})
	}
	relations := make([]map[string]any, 0, len(t.Relations))
	for _, relation := range t.Relations {
		relations = append(relations, map[string]any{
			"name": relation.Name, "label": relation.Label,
			"description": relation.Description, "target_types": relation.TargetTypes,
			"multiple": relation.AllowsMultiple(), "required": relation.Required,
		})
	}
	renderers := make(map[string]map[string]any, len(t.Renderers))
	for name, renderer := range t.Renderers {
		renderers[name] = map[string]any{
			"scope": renderer.ScopeOrEntry(), "template": renderer.Template,
		}
	}
	emits := make([]map[string]any, 0, len(t.Emits))
	for _, emit := range t.Emits {
		emits = append(emits, map[string]any{
			"name": emit.Name, "kind": emit.Kind,
			"description": emit.Description, "template": emit.Template,
		})
	}
	return map[string]any{
		"name": t.Name, "title": t.Title, "description": t.Description,
		"group": t.Group, "fields": fields, "keys": keys,
		"relations": relations, "renderers": renderers,
		"default_format": t.DefaultFormat, "emits": emits,
		"checks": map[string]any{"inherit": t.Checks.Inherits(), "set": t.Checks.Set},
		"rev":    t.Rev, "updated_at": t.UpdatedAt,
	}
}

func (e *Engine) execute(ctx context.Context, kind, key, text string, data Data) (string, domain.Problems) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", renderProblem("", "render cancelled: %v", err)
	}
	tmpl, err := e.compile(kind, key, text)
	if err != nil {
		return "", renderProblem("", "parse template: %v", err)
	}
	deadline := e.clock().Add(e.deadline())
	if e.clock().After(deadline) {
		return "", renderProblem("", "render timed out after %s", e.deadline())
	}
	writer := &outputWriter{ctx: ctx, max: e.limit(), deadline: deadline, now: e.clock}
	if err := tmpl.Execute(writer, data.templateData()); err != nil {
		switch {
		case errors.Is(err, errOutputLimit):
			return "", renderProblem("", "render output exceeds %d bytes", e.limit())
		case errors.Is(err, errDeadline):
			return "", renderProblem("", "render timed out after %s", e.deadline())
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return "", renderProblem("", "render cancelled: %v", err)
		default:
			return "", renderProblem("", "execute template: %v", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return "", renderProblem("", "render cancelled: %v", err)
	}
	return writer.buf.String(), nil
}

func (e *Engine) compile(kind, key, text string) (*template.Template, error) {
	cacheKey := kind + "\x00" + key + "\x00" + text
	e.mu.Lock()
	if e.cache != nil {
		if tmpl := e.cache[cacheKey]; tmpl != nil {
			e.mu.Unlock()
			return tmpl, nil
		}
	}
	e.mu.Unlock()

	tmpl, err := template.New(kind).Option("missingkey=zero").Funcs(funcMap()).Parse(text)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.cache == nil {
		e.cache = make(map[string]*template.Template)
	}
	e.cache[cacheKey] = tmpl
	e.mu.Unlock()
	return tmpl, nil
}

func (e *Engine) renderJSON(entries []*domain.Entry) (string, domain.Problems) {
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry == nil {
			continue
		}
		line, err := toJSON(entry)
		if err != nil {
			return "", renderProblem(entry.ID, "encode entry: %v", err)
		}
		lines = append(lines, line)
	}
	out := strings.Join(lines, "\n")
	if out != "" {
		out += "\n"
	}
	if len(out) > e.limit() {
		return "", renderProblem("", "render output exceeds %d bytes", e.limit())
	}
	return out, nil
}

// Emit executes one named emit for entry and returns one compact JSON object
// without a trailing newline. It never returns a partial or invalid record.
func (e *Engine) Emit(ctx context.Context, w domain.World, t *domain.Type, entry *domain.Entry, name string, inputs []any) (string, domain.Problems) {
	if t == nil {
		return "", renderProblem("", "type is null")
	}
	if entry == nil {
		return "", renderProblem("", "entry is null")
	}
	var emit *domain.Emit
	for i := range t.Emits {
		if t.Emits[i].Name == name {
			emit = &t.Emits[i]
			break
		}
	}
	if emit == nil {
		return "", renderProblem(entry.ID, "type %q has no emit %q", t.Name, name)
	}
	if emit.Template == "" {
		return "", renderProblem(entry.ID, "emit %q has no template", name)
	}
	data := e.data(w, t, []*domain.Entry{entry}, name, false, inputs)
	out, p := e.execute(ctx, "emit", t.Name+"\x00"+name+"\x00"+emit.Kind, emit.Template, data)
	if p.HasErrors() {
		return "", withEntry(p, entry.ID)
	}
	return finishEmit(out, emit.Kind, entry.ID, e.limit())
}

func finishEmit(raw, wantKind, entryID string, limit int) (string, domain.Problems) {
	if len(raw) > limit {
		return "", renderProblem(entryID, "emit output exceeds %d bytes", limit)
	}
	value, err := decodeOne(raw)
	if err != nil {
		return "", renderProblem(entryID, "emit output is not one JSON value: %v", err)
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return "", renderProblem(entryID, "emit output is not a JSON object")
	}
	kind, ok := obj["kind"].(string)
	if !ok {
		return "", renderProblem(entryID, "emit output has no string kind")
	}
	if kind != wantKind {
		return "", renderProblem(entryID, "emit output kind is %q, want %q", kind, wantKind)
	}
	data, err := toJSON(obj)
	if err != nil {
		return "", renderProblem(entryID, "encode emit output: %v", err)
	}
	if len(data) > limit {
		return "", renderProblem(entryID, "emit output exceeds %d bytes", limit)
	}
	return data, nil
}

func decodeOne(raw string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return nil, errors.New("more than one JSON value")
	} else if !errors.Is(err, io.EOF) {
		return nil, err
	}
	return v, nil
}

func resolveLinks(w domain.World, e *domain.Entry) map[string][]LinkView {
	out := make(map[string][]LinkView)
	if e == nil || w == nil {
		return out
	}
	for _, link := range e.Links {
		target, ok := w.Entry(link.Target)
		if !ok || target == nil || target.Status == domain.StatusDeleted {
			continue
		}
		out[link.Relation] = append(out[link.Relation], LinkView{
			ID: target.ID, Slug: target.Slug, Title: target.Title,
			Summary: target.Summary, Type: target.Type,
		})
	}
	for relation := range out {
		sort.Slice(out[relation], func(i, j int) bool {
			if out[relation][i].ID != out[relation][j].ID {
				return out[relation][i].ID < out[relation][j].ID
			}
			return out[relation][i].Slug < out[relation][j].Slug
		})
	}
	return out
}

func normalizeDocument(s string) (string, bool) {
	s = strings.TrimRight(s, "\n")
	if strings.TrimSpace(s) == "" {
		return "", false
	}
	return s + "\n", true
}

func renderProblem(entryID, format string, args ...any) domain.Problems {
	prob := domain.NewProblem(domain.RuleRender, format, args...)
	if domain.IsEntryID(entryID) {
		prob = prob.WithEntry(entryID)
	}
	return domain.Problems{prob}
}

func withEntry(p domain.Problems, entryID string) domain.Problems {
	if !domain.IsEntryID(entryID) {
		return p
	}
	for i := range p {
		if p[i].XKBEntry == "" {
			p[i].XKBEntry = entryID
		}
	}
	return p
}

func entryID(entries []*domain.Entry) string {
	if len(entries) == 1 && entries[0] != nil {
		return entries[0].ID
	}
	return ""
}

// outputWriter aborts template execution at the deadline or output cap. It
// refuses the whole write that would exceed the cap, so the buffer never holds
// more than the limit.
type outputWriter struct {
	buf      bytes.Buffer
	ctx      context.Context
	max      int
	deadline time.Time
	now      func() time.Time
}

func (w *outputWriter) Write(p []byte) (int, error) {
	if w.ctx != nil {
		if err := w.ctx.Err(); err != nil {
			return 0, err
		}
	}
	if w.now().After(w.deadline) {
		return 0, errDeadline
	}
	if w.buf.Len()+len(p) > w.max {
		return 0, errOutputLimit
	}
	return w.buf.Write(p)
}

// fieldPresent is the default renderer's notion of a value worth showing.
// False and zero remain meaningful values; only missing, empty text and empty
// lists are skipped.
// fieldShown reports whether a default renderer may show the field. Required
// fields always show; an optional field shows only when the entry explicitly
// uses it or, for entries written before the used marker existed, when it
// carries a value.
func fieldShown(e *domain.Entry, field *domain.Field) bool {
	if field.Required {
		return true
	}
	if e.FieldUsed(field.Name) {
		return true
	}
	value, ok := e.Content[field.Name]
	return ok && fieldPresent(value)
}

func fieldPresent(v any) bool {
	switch value := v.(type) {
	case nil:
		return false
	case string:
		return value != ""
	case []string:
		return len(value) > 0
	case []any:
		return len(value) > 0
	default:
		return true
	}
}

func stringList(v any) ([]string, bool) {
	switch values := v.(type) {
	case []string:
		return values, true
	case []any:
		out := make([]string, 0, len(values))
		for _, item := range values {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	default:
		return nil, false
	}
}

func scalarText(v any) string {
	switch value := v.(type) {
	case string:
		return value
	case bool:
		if value {
			return "Yes"
		}
		return "No"
	case json.Number:
		return value.String()
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(value), 'f', -1, 32)
	default:
		return fmt.Sprint(value)
	}
}

func defaultMarkdown(w domain.World, t *domain.Type, e *domain.Entry) string {
	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(e.Title)
	b.WriteString("\n\n")
	if e.Summary != "" {
		b.WriteString(strings.TrimRight(e.Summary, "\n"))
		b.WriteString("\n\n")
	}
	for i := range t.Fields {
		field := &t.Fields[i]
		if !fieldShown(e, field) {
			continue
		}
		value, ok := e.Content[field.Name]
		if !ok {
			continue
		}
		b.WriteString("## ")
		b.WriteString(field.LabelText())
		b.WriteString("\n\n")
		b.WriteString(markdownFieldValue(field, value))
		b.WriteString("\n\n")
	}
	b.WriteString(markdownLinks(w, e))
	return b.String()
}

func markdownFieldValue(field *domain.Field, value any) string {
	if values, ok := stringList(value); ok {
		var b strings.Builder
		for _, item := range values {
			b.WriteString("- ")
			b.WriteString(item)
			b.WriteByte('\n')
		}
		return strings.TrimRight(b.String(), "\n")
	}
	if s, ok := value.(string); ok {
		switch {
		case field.Type == domain.FieldMarkdown:
			return strings.TrimRight(s, "\n")
		case field.Format == domain.FormatCommand:
			return code("bash", s)
		case field.Format == domain.FormatCode:
			return code("", s)
		case field.Type == domain.FieldText && strings.Contains(s, "\n"):
			return code("", s)
		case looksLikeCommand(s):
			return code("bash", s)
		default:
			return s
		}
	}
	return scalarText(value)
}

func looksLikeCommand(s string) bool {
	if strings.HasPrefix(s, "$ ") || strings.HasPrefix(s, "sudo ") ||
		strings.HasPrefix(s, "git ") || strings.HasPrefix(s, "curl ") ||
		strings.HasPrefix(s, "nmap ") || strings.HasPrefix(s, "ssh ") {
		return true
	}
	return strings.ContainsAny(s, "|&;<>") || strings.Contains(s, " --")
}

func markdownLinks(w domain.World, e *domain.Entry) string {
	links := resolveLinks(w, e)
	if len(links) == 0 {
		return ""
	}
	relations := make([]string, 0, len(links))
	for relation := range links {
		relations = append(relations, relation)
	}
	sort.Strings(relations)
	var b strings.Builder
	b.WriteString("## Related\n\n")
	for _, relation := range relations {
		for _, link := range links[relation] {
			title := link.Title
			if title == "" {
				title = link.Slug
			}
			if relation != "related" {
				fmt.Fprintf(&b, "- %s: %s (%s)\n", relation, title, link.Slug)
			} else {
				fmt.Fprintf(&b, "- %s (%s)\n", title, link.Slug)
			}
		}
	}
	return b.String()
}

func defaultText(w domain.World, t *domain.Type, e *domain.Entry) string {
	var b strings.Builder
	b.WriteString(e.Title)
	b.WriteString("\n\n")
	if e.Summary != "" {
		b.WriteString(strings.TrimRight(e.Summary, "\n"))
		b.WriteString("\n\n")
	}
	for i := range t.Fields {
		field := &t.Fields[i]
		if !fieldShown(e, field) {
			continue
		}
		value, ok := e.Content[field.Name]
		if !ok {
			continue
		}
		b.WriteString(field.LabelText())
		b.WriteString("\n\n")
		b.WriteString(textFieldValue(value))
		b.WriteString("\n\n")
	}
	b.WriteString(textLinks(w, e))
	return b.String()
}

func textFieldValue(value any) string {
	if values, ok := stringList(value); ok {
		return strings.Join(values, "\n")
	}
	if s, ok := value.(string); ok {
		return strings.TrimRight(s, "\n")
	}
	return scalarText(value)
}

func textLinks(w domain.World, e *domain.Entry) string {
	links := resolveLinks(w, e)
	if len(links) == 0 {
		return ""
	}
	relations := make([]string, 0, len(links))
	for relation := range links {
		relations = append(relations, relation)
	}
	sort.Strings(relations)
	var b strings.Builder
	b.WriteString("Related\n\n")
	for _, relation := range relations {
		for _, link := range links[relation] {
			title := link.Title
			if title == "" {
				title = link.Slug
			}
			if relation != "related" {
				fmt.Fprintf(&b, "%s: %s (%s)\n", relation, title, link.Slug)
			} else {
				fmt.Fprintf(&b, "%s (%s)\n", title, link.Slug)
			}
		}
	}
	return b.String()
}

// ValidateTemplates compiles every custom renderer and emit template in t
// without executing it. The store keeps type writes structural, so a command
// that authors a type calls this before saving; a syntax error would
// otherwise be found only when a reader renders an entry.
func (e *Engine) ValidateTemplates(t *domain.Type) domain.Problems {
	var p domain.Problems
	if t == nil {
		p.Add(domain.RuleSchema, "type is null")
		return p
	}
	for _, name := range sortedMapKeys(t.Renderers) {
		renderer := t.Renderers[name]
		if name == "markdown" || name == "text" || renderer.Template == "" {
			continue
		}
		if _, err := e.compile("render", t.Name+"\x00"+name, renderer.Template); err != nil {
			p.AddAt(domain.RuleRender, t.Name, "renderers."+name, "renderer %q does not parse: %v", name, err)
		}
	}
	for _, emit := range t.Emits {
		if emit.Template == "" {
			continue
		}
		if _, err := e.compile("emit", t.Name+"\x00"+emit.Name+"\x00"+emit.Kind, emit.Template); err != nil {
			p.AddAt(domain.RuleRender, t.Name, "emits."+emit.Name, "emit %q does not parse: %v", emit.Name, err)
		}
	}
	return p
}

func sortedMapKeys[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
