package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// FieldType is one of the value kinds a type may declare.
type FieldType string

const (
	FieldString   FieldType = "string"
	FieldText     FieldType = "text"
	FieldMarkdown FieldType = "markdown"
	FieldNumber   FieldType = "number"
	FieldBool     FieldType = "bool"
	FieldEnum     FieldType = "enum"
	FieldList     FieldType = "list"
)

// FieldFormat is a UI hint on a string or text field. It adds no validation.
type FieldFormat string

const (
	FormatURL     FieldFormat = "url"
	FormatCWE     FieldFormat = "cwe"
	FormatCVE     FieldFormat = "cve"
	FormatCommand FieldFormat = "command"
	FormatCode    FieldFormat = "code"
	FormatHost    FieldFormat = "host"
)

// RendererScope says whether a renderer receives one entry or the selection.
type RendererScope string

const (
	ScopeEntry     RendererScope = "entry"
	ScopeSelection RendererScope = "selection"
)

var (
	fieldNamePattern  = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	recordKindPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// reservedFieldNames are the entry members a content field may not shadow.
var reservedFieldNames = map[string]bool{
	"kind": true, "schema_version": true, "id": true, "type": true,
	"slug": true, "title": true, "summary": true, "tags": true, "keys": true,
	"links": true, "content": true, "rev": true, "created_at": true,
	"updated_at": true, "status": true,
}

// Field is one named content value in a type. Field order drives forms, the
// default renderer and search.
type Field struct {
	Name        string          `json:"name"`
	Label       string          `json:"label,omitempty"`
	Description string          `json:"description,omitempty"`
	Type        FieldType       `json:"type"`
	Required    bool            `json:"required,omitempty"`
	Default     json.RawMessage `json:"default,omitempty"`
	Min         *float64        `json:"min,omitempty"`
	Max         *float64        `json:"max,omitempty"`
	MinLength   *int            `json:"min_length,omitempty"`
	MaxLength   *int            `json:"max_length,omitempty"`
	Values      []string        `json:"values,omitempty"`
	Pattern     string          `json:"pattern,omitempty"`
	Format      FieldFormat     `json:"format,omitempty"`
	Of          FieldType       `json:"of,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var fieldKeys = []string{
	"name", "label", "description", "type", "required", "default", "min",
	"max", "min_length", "max_length", "values", "pattern", "format", "of",
}

// LabelText returns the display label, defaulting to a title-cased name.
func (f Field) LabelText() string {
	if f.Label != "" {
		return f.Label
	}
	return titleCase(f.Name)
}

// OfKind returns the list item kind; v1 only supports string.
func (f Field) OfKind() FieldType {
	if f.Of == "" {
		return FieldString
	}
	return f.Of
}

func titleCase(name string) string {
	var b strings.Builder
	upper := true
	for _, r := range name {
		if r == '_' {
			b.WriteByte(' ')
			upper = true
			continue
		}
		if upper {
			if r >= 'a' && r <= 'z' {
				r -= 'a' - 'A'
			}
			upper = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (f Field) MarshalJSON() ([]byte, error) {
	type alias Field
	return marshalRecord(alias(f), f.Extra)
}

func (f *Field) UnmarshalJSON(data []byte) error {
	type alias Field
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, fieldKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*f = Field(a)
	return nil
}

// KeyBinding says a type may carry a registry key and whether it requires one.
type KeyBinding struct {
	Name     string `json:"name"`
	Required bool   `json:"required,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var keyBindingKeys = []string{"name", "required"}

func (k KeyBinding) MarshalJSON() ([]byte, error) {
	type alias KeyBinding
	return marshalRecord(alias(k), k.Extra)
}

func (k *KeyBinding) UnmarshalJSON(data []byte) error {
	type alias KeyBinding
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, keyBindingKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*k = KeyBinding(a)
	return nil
}

// Relation is a named kind of link a source type allows.
type Relation struct {
	Name        string   `json:"name"`
	Label       string   `json:"label,omitempty"`
	Description string   `json:"description,omitempty"`
	TargetTypes []string `json:"target_types,omitempty"`
	Multiple    *bool    `json:"multiple,omitempty"`
	Required    bool     `json:"required,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var relationKeys = []string{
	"name", "label", "description", "target_types", "multiple", "required",
}

// AllowsMultiple reports whether the relation permits more than one link.
// The documented default is true.
func (r Relation) AllowsMultiple() bool { return r.Multiple == nil || *r.Multiple }

func (r Relation) MarshalJSON() ([]byte, error) {
	type alias Relation
	return marshalRecord(alias(r), r.Extra)
}

func (r *Relation) UnmarshalJSON(data []byte) error {
	type alias Relation
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, relationKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*r = Relation(a)
	return nil
}

// Renderer is one named output format for a type.
type Renderer struct {
	Scope    RendererScope `json:"scope,omitempty"`
	Template string        `json:"template,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var rendererKeys = []string{"scope", "template"}

// ScopeOrEntry returns the scope, defaulting to entry.
func (r Renderer) ScopeOrEntry() RendererScope {
	if r.Scope == "" {
		return ScopeEntry
	}
	return r.Scope
}

func (r Renderer) MarshalJSON() ([]byte, error) {
	type alias Renderer
	return marshalRecord(alias(r), r.Extra)
}

func (r *Renderer) UnmarshalJSON(data []byte) error {
	type alias Renderer
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, rendererKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*r = Renderer(a)
	return nil
}

// Emit is one record projection a type declares.
type Emit struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description,omitempty"`
	Template    string `json:"template"`

	Extra map[string]json.RawMessage `json:"-"`
}

var emitKeys = []string{"name", "kind", "description", "template"}

func (e Emit) MarshalJSON() ([]byte, error) {
	type alias Emit
	return marshalRecord(alias(e), e.Extra)
}

func (e *Emit) UnmarshalJSON(data []byte) error {
	type alias Emit
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, emitKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*e = Emit(a)
	return nil
}

// CheckBinding is a type's policy check configuration. Inherit defaults to
// true; an empty set is a configuration error at check time, not a silent
// skip.
type CheckBinding struct {
	Inherit *bool  `json:"inherit,omitempty"`
	Set     string `json:"set,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var checkBindingKeys = []string{"inherit", "set"}

// Inherits reports whether the global check set runs first.
func (c CheckBinding) Inherits() bool { return c.Inherit == nil || *c.Inherit }

func (c CheckBinding) MarshalJSON() ([]byte, error) {
	type alias CheckBinding
	return marshalRecord(alias(c), c.Extra)
}

func (c *CheckBinding) UnmarshalJSON(data []byte) error {
	type alias CheckBinding
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, checkBindingKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*c = CheckBinding(a)
	return nil
}

// Type is a declarative entry schema. See .design/04-type-system.md.
type Type struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	Name          string `json:"name"`
	Title         string `json:"title"`
	Description   string `json:"description,omitempty"`
	Group         string `json:"group,omitempty"`

	Fields    []Field             `json:"fields"`
	Keys      []KeyBinding        `json:"keys,omitempty"`
	Relations []Relation          `json:"relations,omitempty"`
	Renderers map[string]Renderer `json:"renderers,omitempty"`
	// DefaultFormat names the renderer used when no format is given; empty
	// means markdown.
	DefaultFormat string       `json:"default_format,omitempty"`
	Emits         []Emit       `json:"emits,omitempty"`
	Checks        CheckBinding `json:"checks"`
	Rev           string       `json:"rev,omitempty"`
	UpdatedAt     string       `json:"updated_at,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var typeKeys = []string{
	"kind", "schema_version", "name", "title", "description", "group",
	"fields", "keys", "relations", "renderers", "default_format", "emits",
	"checks", "rev", "updated_at",
}

func (t Type) MarshalJSON() ([]byte, error) {
	if t.Fields == nil {
		t.Fields = []Field{}
	}
	type alias Type
	return marshalRecord(alias(t), t.Extra)
}

func (t *Type) UnmarshalJSON(data []byte) error {
	type alias Type
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, typeKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*t = Type(a)
	return nil
}

// ValidateType checks a type definition before an admin writes it. w supplies
// the key registry and existing types for relation targets; a nil world is
// accepted only for a definition with no cross-references.
func ValidateType(t *Type, w World) Problems {
	var p Problems
	if t == nil {
		p.Add(RuleSchema, "type definition is null")
		return p
	}
	if t.Kind != KindType {
		p.AddAt(RuleSchema, t.Name, "", "type kind must be %q, got %q", KindType, t.Kind)
	}
	if t.SchemaVersion != SchemaVersion {
		p.AddAt(RuleSchema, t.Name, "", "type schema_version must be %d, got %d", SchemaVersion, t.SchemaVersion)
	}
	if !IsSlug(t.Name) {
		p.AddAt(RuleSlug, t.Name, "name", "type name %q must be a lower-case slug", t.Name)
	}
	if strings.TrimSpace(t.Title) == "" {
		p.AddAt(RuleSchema, t.Name, "title", "type title is required")
	} else if utf8.RuneCountInString(t.Title) > MaxTitleChars {
		p.AddAt(RuleLimit, t.Name, "title", "type title is longer than %d characters", MaxTitleChars)
	}
	if len(t.Description) > MaxSummaryBytes {
		p.AddAt(RuleLimit, t.Name, "description", "type description is larger than 2 KiB")
	}
	if utf8.RuneCountInString(t.Group) > 64 {
		p.AddAt(RuleLimit, t.Name, "group", "type group is longer than 64 characters")
	}
	if t.UpdatedAt != "" {
		if err := ValidateTimestamp(t.UpdatedAt); err != nil {
			p.AddAt(RuleSchema, t.Name, "updated_at", "%v", err)
		}
	}

	fields := make(map[string]bool, len(t.Fields))
	for i := range t.Fields {
		field := &t.Fields[i]
		validateTypeField(t.Name, field, fields, &p)
	}

	keys := make(map[string]bool, len(t.Keys))
	for i := range t.Keys {
		binding := &t.Keys[i]
		field := "keys." + binding.Name
		if !keyNamePattern.MatchString(binding.Name) {
			p.AddAt(RuleKey, t.Name, field, "key name %q is not a dotted lower-case namespace", binding.Name)
		}
		if keys[binding.Name] {
			p.AddAt(RuleKey, t.Name, field, "key %q is bound twice", binding.Name)
		}
		keys[binding.Name] = true
		if w != nil {
			if _, ok := w.Key(binding.Name); !ok {
				p.AddAt(RuleKey, t.Name, field, "key %q is not registered", binding.Name)
			}
		}
		for _, name := range sortedKeys(binding.Extra) {
			if !strings.HasPrefix(name, "x-") {
				p.AddAt(RuleSchema, t.Name, field, "unknown key binding member %q", name)
			}
		}
	}

	relations := make(map[string]bool, len(t.Relations))
	for i := range t.Relations {
		relation := &t.Relations[i]
		field := "relations." + relation.Name
		if !IsSlug(relation.Name) {
			p.AddAt(RuleSlug, t.Name, field, "relation name %q must be a lower-case slug", relation.Name)
		}
		if relations[relation.Name] {
			p.AddAt(RuleSchema, t.Name, field, "relation %q is declared twice", relation.Name)
		}
		relations[relation.Name] = true
		if utf8.RuneCountInString(relation.Label) > MaxTitleChars {
			p.AddAt(RuleLimit, t.Name, field, "relation label is longer than %d characters", MaxTitleChars)
		}
		if len(relation.Description) > MaxSummaryBytes {
			p.AddAt(RuleLimit, t.Name, field, "relation description is larger than 2 KiB")
		}
		targets := make(map[string]bool, len(relation.TargetTypes))
		for _, target := range relation.TargetTypes {
			if !IsSlug(target) {
				p.AddAt(RuleSchema, t.Name, field, "relation target type %q is not a lower-case slug", target)
			}
			if targets[target] {
				p.AddAt(RuleSchema, t.Name, field, "relation target type %q is repeated", target)
			}
			targets[target] = true
			if w != nil && target != t.Name {
				if _, ok := w.Type(target); !ok {
					p.AddAt(RuleSchema, t.Name, field, "relation target type %q is not registered", target)
				}
			}
		}
		for _, name := range sortedKeys(relation.Extra) {
			if !strings.HasPrefix(name, "x-") {
				p.AddAt(RuleSchema, t.Name, field, "unknown relation member %q", name)
			}
		}
	}

	renderers := make(map[string]bool, len(t.Renderers))
	for _, name := range sortedKeys(t.Renderers) {
		renderer := t.Renderers[name]
		field := "renderers." + name
		if !IsSlug(name) {
			p.AddAt(RuleSlug, t.Name, field, "renderer name %q must be a lower-case slug", name)
		}
		if name == "json" {
			p.AddAt(RuleSchema, t.Name, field, "renderer %q is built in and cannot be overridden", name)
		}
		if renderer.Scope != "" && renderer.Scope != ScopeEntry && renderer.Scope != ScopeSelection {
			p.AddAt(RuleSchema, t.Name, field, "renderer scope %q must be entry or selection", renderer.Scope)
		}
		if renderer.Template == "" && name != "markdown" && name != "text" {
			p.AddAt(RuleSchema, t.Name, field, "renderer %q has no template", name)
		}
		renderers[name] = true
		for _, extra := range sortedKeys(renderer.Extra) {
			if !strings.HasPrefix(extra, "x-") {
				p.AddAt(RuleSchema, t.Name, field, "unknown renderer member %q", extra)
			}
		}
	}
	def := t.DefaultFormat
	if def == "" {
		def = "markdown"
	}
	if def != "markdown" && def != "text" && def != "json" && !renderers[def] {
		p.AddAt(RuleSchema, t.Name, "default_format", "default format %q is not a renderer", def)
	}

	emits := make(map[string]bool, len(t.Emits))
	for i := range t.Emits {
		emit := &t.Emits[i]
		field := "emits." + emit.Name
		if !IsSlug(emit.Name) {
			p.AddAt(RuleSlug, t.Name, field, "emit name %q must be a lower-case slug", emit.Name)
		}
		if emits[emit.Name] {
			p.AddAt(RuleSchema, t.Name, field, "emit %q is declared twice", emit.Name)
		}
		emits[emit.Name] = true
		if emit.Kind == "" {
			p.AddAt(RuleSchema, t.Name, field, "emit %q has no kind", emit.Name)
		} else if !recordKindPattern.MatchString(emit.Kind) {
			p.AddAt(RuleSchema, t.Name, field, "emit kind %q is not a record kind", emit.Kind)
		}
		if len(emit.Description) > MaxSummaryBytes {
			p.AddAt(RuleLimit, t.Name, field, "emit description is larger than 2 KiB")
		}
		if emit.Template == "" {
			p.AddAt(RuleSchema, t.Name, field, "emit %q has no template", emit.Name)
		}
		for _, extra := range sortedKeys(emit.Extra) {
			if !strings.HasPrefix(extra, "x-") {
				p.AddAt(RuleSchema, t.Name, field, "unknown emit member %q", extra)
			}
		}
	}

	if t.Checks.Set != "" && !IsSlug(t.Checks.Set) {
		p.AddAt(RuleSchema, t.Name, "checks.set", "check set %q must be a lower-case slug", t.Checks.Set)
	}
	for _, name := range sortedKeys(t.Checks.Extra) {
		if !strings.HasPrefix(name, "x-") {
			p.AddAt(RuleSchema, t.Name, "checks", "unknown check binding member %q", name)
		}
	}
	for _, name := range sortedKeys(t.Extra) {
		if !strings.HasPrefix(name, "x-") {
			p.AddAt(RuleSchema, t.Name, "", "unknown type member %q", name)
		}
	}

	if data, err := t.CanonicalBytes(); err == nil && len(data) > MaxTypeBytes {
		p.AddAt(RuleLimit, t.Name, "", "type definition is larger than %d bytes", MaxTypeBytes)
	}
	return p
}

func validateTypeField(typeName string, field *Field, seen map[string]bool, p *Problems) {
	path := "fields." + field.Name
	if field.Name == "" {
		p.AddAt(RuleSchema, typeName, "fields", "field has no name")
		return
	}
	if !fieldNamePattern.MatchString(field.Name) || len(field.Name) > 64 {
		p.AddAt(RuleSchema, typeName, path, "field name %q must match %s and be at most 64 characters", field.Name, fieldNamePattern)
	}
	if reservedFieldNames[field.Name] || strings.HasPrefix(field.Name, "x-") {
		p.AddAt(RuleSchema, typeName, path, "field name %q is reserved", field.Name)
	}
	if seen[field.Name] {
		p.AddAt(RuleSchema, typeName, path, "field %q is declared twice", field.Name)
	}
	seen[field.Name] = true
	if utf8.RuneCountInString(field.Label) > MaxTitleChars {
		p.AddAt(RuleLimit, typeName, path, "field label is longer than %d characters", MaxTitleChars)
	}
	if len(field.Description) > MaxSummaryBytes {
		p.AddAt(RuleLimit, typeName, path, "field description is larger than 2 KiB")
	}

	switch field.Type {
	case FieldString, FieldText, FieldMarkdown, FieldNumber, FieldBool, FieldEnum, FieldList:
	case "":
		p.AddAt(RuleSchema, typeName, path, "field %q has no kind", field.Name)
		return
	default:
		p.AddAt(RuleSchema, typeName, path, "field %q has unknown kind %q", field.Name, field.Type)
		return
	}

	if field.Min != nil || field.Max != nil {
		switch field.Type {
		case FieldNumber:
			if field.Min != nil && field.Max != nil && *field.Min > *field.Max {
				p.AddAt(RuleSchema, typeName, path, "field %q has min greater than max", field.Name)
			}
		case FieldList:
			if field.Min != nil {
				p.AddAt(RuleSchema, typeName, path, "field %q is a list; min does not apply", field.Name)
			}
			if field.Max != nil && (*field.Max < 0 || *field.Max != float64(int(*field.Max))) {
				p.AddAt(RuleSchema, typeName, path, "field %q list max must be a non-negative integer", field.Name)
			}
		default:
			p.AddAt(RuleSchema, typeName, path, "field %q has min or max but is not a number or list", field.Name)
		}
	}
	if field.MinLength != nil || field.MaxLength != nil {
		switch field.Type {
		case FieldString, FieldText, FieldMarkdown:
		default:
			p.AddAt(RuleSchema, typeName, path, "field %q has min_length or max_length but is not text", field.Name)
		}
		if field.MinLength != nil && *field.MinLength < 0 {
			p.AddAt(RuleSchema, typeName, path, "field %q min_length is negative", field.Name)
		}
		if field.MaxLength != nil && *field.MaxLength < 0 {
			p.AddAt(RuleSchema, typeName, path, "field %q max_length is negative", field.Name)
		}
		if field.MinLength != nil && field.MaxLength != nil && *field.MinLength > *field.MaxLength {
			p.AddAt(RuleSchema, typeName, path, "field %q has min_length greater than max_length", field.Name)
		}
	}
	if field.Values != nil || field.Type == FieldEnum {
		if field.Type != FieldEnum {
			p.AddAt(RuleSchema, typeName, path, "field %q has values but is not an enum", field.Name)
		}
		if len(field.Values) == 0 {
			p.AddAt(RuleSchema, typeName, path, "field %q enum has no values", field.Name)
		}
		values := make(map[string]bool, len(field.Values))
		for _, value := range field.Values {
			if value == "" {
				p.AddAt(RuleSchema, typeName, path, "field %q enum has an empty value", field.Name)
			}
			if values[value] {
				p.AddAt(RuleSchema, typeName, path, "field %q enum repeats %q", field.Name, value)
			}
			values[value] = true
		}
	}
	if field.Pattern != "" {
		if field.Type != FieldString {
			p.AddAt(RuleSchema, typeName, path, "field %q has pattern but is not a string", field.Name)
		}
		if _, err := regexp.Compile(field.Pattern); err != nil {
			p.AddAt(RuleSchema, typeName, path, "field %q pattern does not compile: %v", field.Name, err)
		}
	}
	if field.Format != "" {
		switch field.Type {
		case FieldString, FieldText:
		default:
			p.AddAt(RuleSchema, typeName, path, "field %q has format but is not a string or text", field.Name)
		}
		switch field.Format {
		case FormatURL, FormatCWE, FormatCVE, FormatCommand, FormatCode, FormatHost:
		default:
			p.AddAt(RuleSchema, typeName, path, "field %q has unknown format %q", field.Name, field.Format)
		}
	}
	if field.Of != "" {
		if field.Type != FieldList {
			p.AddAt(RuleSchema, typeName, path, "field %q has of but is not a list", field.Name)
		} else if field.Of != FieldString {
			p.AddAt(RuleSchema, typeName, path, "field %q list of %q is not supported in v1", field.Name, field.Of)
		}
	}
	if len(field.Default) > 0 {
		value, err := decodeAny(field.Default)
		if err != nil {
			p.AddAt(RuleSchema, typeName, path, "field %q default is not JSON: %v", field.Name, err)
		} else if value == nil {
			p.AddAt(RuleSchema, typeName, path, "field %q default is null", field.Name)
		} else {
			check := *field
			check.Required = false
			validateFieldValue(&check, value, "", p)
		}
	}
	for _, name := range sortedKeys(field.Extra) {
		if !strings.HasPrefix(name, "x-") {
			p.AddAt(RuleSchema, typeName, path, "unknown field option %q", name)
		}
	}
}

// CanonicalBytes returns a deterministic encoding of the type definition,
// with revision members excluded. The type's field order is preserved because
// it drives forms and rendering; object members are sorted.
func (t *Type) CanonicalBytes() ([]byte, error) {
	if t == nil {
		return nil, fmt.Errorf("type is null")
	}
	c := *t
	c.Rev = ""
	data, err := c.MarshalJSON()
	if err != nil {
		return nil, err
	}
	return canonicalizeJSON(data)
}

// ComputeTypeRev hashes the canonical type definition.
func ComputeTypeRev(t *Type) (string, error) {
	data, err := t.CanonicalBytes()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
