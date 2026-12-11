package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"go.yaml.in/yaml/v3"
)

// The YAML authoring form is deliberately separate from the JSON store form:
// YAML uses render/emit and a render.default scalar, while the record uses
// renderers/default_format and emits. See .design/04-type-system.md.
//
// Unknown members are errors except x-* extras, which are kept at every
// level and round-trip to the record. The store treats those the same way.

type typeYAML struct {
	Name          string               `yaml:"name"`
	Title         string               `yaml:"title"`
	Group         string               `yaml:"group,omitempty"`
	Description   string               `yaml:"description,omitempty"`
	SchemaVersion int                  `yaml:"schema_version,omitempty"`
	Fields        []fieldYAML          `yaml:"fields"`
	Keys          []keyYAML            `yaml:"keys,omitempty"`
	Relations     []relationYAML       `yaml:"relations,omitempty"`
	Render        map[string]yaml.Node `yaml:"render,omitempty"`
	Emit          []emitYAML           `yaml:"emit,omitempty"`
	Checks        *checksYAML          `yaml:"checks,omitempty"`

	Extra map[string]yaml.Node `yaml:",inline"`
}

type fieldYAML struct {
	Name        string             `yaml:"name"`
	Label       string             `yaml:"label,omitempty"`
	Description string             `yaml:"description,omitempty"`
	Type        domain.FieldType   `yaml:"type"`
	Required    bool               `yaml:"required,omitempty"`
	Default     any                `yaml:"default,omitempty"`
	Min         *float64           `yaml:"min,omitempty"`
	Max         *float64           `yaml:"max,omitempty"`
	MinLength   *int               `yaml:"min_length,omitempty"`
	MaxLength   *int               `yaml:"max_length,omitempty"`
	Values      []string           `yaml:"values,omitempty"`
	Pattern     string             `yaml:"pattern,omitempty"`
	Format      domain.FieldFormat `yaml:"format,omitempty"`
	Of          domain.FieldType   `yaml:"of,omitempty"`

	Extra map[string]yaml.Node `yaml:",inline"`
}

type keyYAML struct {
	Name     string `yaml:"name"`
	Required bool   `yaml:"required,omitempty"`

	Extra map[string]yaml.Node `yaml:",inline"`
}

type relationYAML struct {
	Name        string   `yaml:"name"`
	Label       string   `yaml:"label,omitempty"`
	Description string   `yaml:"description,omitempty"`
	TargetTypes []string `yaml:"target_types,omitempty"`
	Multiple    *bool    `yaml:"multiple,omitempty"`
	Required    bool     `yaml:"required,omitempty"`

	Extra map[string]yaml.Node `yaml:",inline"`
}

type rendererYAML struct {
	Scope    domain.RendererScope `yaml:"scope,omitempty"`
	Template string               `yaml:"template,omitempty"`

	Extra map[string]yaml.Node `yaml:",inline"`
}

type emitYAML struct {
	Name        string `yaml:"name"`
	Kind        string `yaml:"kind"`
	Description string `yaml:"description,omitempty"`
	Template    string `yaml:"template"`

	Extra map[string]yaml.Node `yaml:",inline"`
}

type checksYAML struct {
	Inherit *bool  `yaml:"inherit,omitempty"`
	Set     string `yaml:"set,omitempty"`

	Extra map[string]yaml.Node `yaml:",inline"`
}

// ParseTypeYAML decodes one type definition in authoring form. Unknown keys
// are errors; x-* extras are kept. The caller validates the returned type
// against its key registry and the other types.
func ParseTypeYAML(data []byte) (*domain.Type, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var y typeYAML
	if err := dec.Decode(&y); err != nil {
		if err == io.EOF {
			return nil, fmt.Errorf("empty type YAML")
		}
		return nil, err
	}
	if err := yamlEOF(dec); err != nil {
		return nil, err
	}
	return y.toDomain()
}

func yamlEOF(dec *yaml.Decoder) error {
	var extra any
	err := dec.Decode(&extra)
	if err == io.EOF {
		return nil
	}
	if err == nil {
		return fmt.Errorf("more than one YAML document")
	}
	return err
}

func (y typeYAML) toDomain() (*domain.Type, error) {
	extras, err := yamlExtraValues(y.Extra, "type")
	if err != nil {
		return nil, err
	}
	typ := &domain.Type{
		Kind:          domain.KindType,
		SchemaVersion: y.SchemaVersion,
		Name:          y.Name,
		Title:         y.Title,
		Group:         y.Group,
		Description:   y.Description,
		Extra:         extras,
	}
	if typ.SchemaVersion == 0 {
		typ.SchemaVersion = domain.SchemaVersion
	}
	for _, f := range y.Fields {
		extras, err := yamlExtraValues(f.Extra, "field "+f.Name)
		if err != nil {
			return nil, err
		}
		field := domain.Field{
			Name: f.Name, Label: f.Label, Description: f.Description,
			Type: f.Type, Required: f.Required, Min: f.Min, Max: f.Max,
			MinLength: f.MinLength, MaxLength: f.MaxLength, Values: f.Values,
			Pattern: f.Pattern, Format: f.Format, Of: f.Of, Extra: extras,
		}
		if f.Default != nil {
			data, err := json.Marshal(f.Default)
			if err != nil {
				return nil, fmt.Errorf("field %q default: %w", f.Name, err)
			}
			field.Default = data
		}
		typ.Fields = append(typ.Fields, field)
	}
	for _, k := range y.Keys {
		extras, err := yamlExtraValues(k.Extra, "key "+k.Name)
		if err != nil {
			return nil, err
		}
		typ.Keys = append(typ.Keys, domain.KeyBinding{Name: k.Name, Required: k.Required, Extra: extras})
	}
	for _, r := range y.Relations {
		extras, err := yamlExtraValues(r.Extra, "relation "+r.Name)
		if err != nil {
			return nil, err
		}
		typ.Relations = append(typ.Relations, domain.Relation{
			Name: r.Name, Label: r.Label, Description: r.Description,
			TargetTypes: r.TargetTypes, Multiple: r.Multiple, Required: r.Required, Extra: extras,
		})
	}
	renderers, defaultFormat, err := parseRender(y.Render)
	if err != nil {
		return nil, err
	}
	typ.Renderers = renderers
	typ.DefaultFormat = defaultFormat
	for _, e := range y.Emit {
		extras, err := yamlExtraValues(e.Extra, "emit "+e.Name)
		if err != nil {
			return nil, err
		}
		typ.Emits = append(typ.Emits, domain.Emit{
			Name: e.Name, Kind: e.Kind, Description: e.Description, Template: e.Template, Extra: extras,
		})
	}
	if y.Checks != nil {
		extras, err := yamlExtraValues(y.Checks.Extra, "checks")
		if err != nil {
			return nil, err
		}
		typ.Checks = domain.CheckBinding{Inherit: y.Checks.Inherit, Set: y.Checks.Set, Extra: extras}
	}
	return typ, nil
}

func parseRender(nodes map[string]yaml.Node) (map[string]domain.Renderer, string, error) {
	renderers := make(map[string]domain.Renderer)
	var defaultFormat string
	for name, node := range nodes {
		if name == "default" {
			if err := node.Decode(&defaultFormat); err != nil {
				return nil, "", fmt.Errorf("render.default: %w", err)
			}
			continue
		}
		renderer, err := parseRendererNode(name, &node)
		if err != nil {
			return nil, "", fmt.Errorf("render.%s: %w", name, err)
		}
		renderers[name] = renderer
	}
	return renderers, defaultFormat, nil
}

func parseRendererNode(name string, node *yaml.Node) (domain.Renderer, error) {
	var out domain.Renderer
	if node.Kind == 0 || node.Tag == "!!null" {
		return out, nil
	}
	if node.Kind != yaml.MappingNode {
		return out, fmt.Errorf("renderer must be a mapping")
	}
	extras := map[string]yaml.Node{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i].Value
		value := node.Content[i+1]
		switch {
		case key == "scope":
			if err := value.Decode(&out.Scope); err != nil {
				return out, err
			}
		case key == "template":
			if err := value.Decode(&out.Template); err != nil {
				return out, err
			}
		case strings.HasPrefix(key, "x-"):
			extras[key] = *value
		default:
			return out, fmt.Errorf("unknown renderer member %q", key)
		}
	}
	extra, err := yamlExtraValues(extras, "renderer "+name)
	if err != nil {
		return out, err
	}
	out.Extra = extra
	return out, nil
}

// EncodeTypeYAML writes a type in the authoring form. It omits the revision
// and updated_at, which belong to the store record, keeps x-* extras at every
// level, and sorts renderer keys so exports are stable.
func EncodeTypeYAML(t *domain.Type) ([]byte, error) {
	if t == nil {
		return nil, fmt.Errorf("type is null")
	}
	extras, err := yamlExtraNodes(t.Extra)
	if err != nil {
		return nil, err
	}
	y := typeYAML{
		Name: t.Name, Title: t.Title, Group: t.Group,
		Description: t.Description, SchemaVersion: t.SchemaVersion,
		Extra: extras,
	}
	for i := range t.Fields {
		field := &t.Fields[i]
		extras, err := yamlExtraNodes(field.Extra)
		if err != nil {
			return nil, fmt.Errorf("field %q extras: %w", field.Name, err)
		}
		f := fieldYAML{
			Name: field.Name, Label: field.Label, Description: field.Description,
			Type: field.Type, Required: field.Required, Min: field.Min,
			Max: field.Max, MinLength: field.MinLength, MaxLength: field.MaxLength,
			Values: field.Values, Pattern: field.Pattern, Format: field.Format,
			Of: field.Of, Extra: extras,
		}
		if len(field.Default) > 0 {
			var value any
			if err := json.Unmarshal(field.Default, &value); err != nil {
				return nil, fmt.Errorf("field %q default: %w", field.Name, err)
			}
			f.Default = yamlValue(value)
		}
		y.Fields = append(y.Fields, f)
	}
	for _, k := range t.Keys {
		extras, err := yamlExtraNodes(k.Extra)
		if err != nil {
			return nil, fmt.Errorf("key binding %q extras: %w", k.Name, err)
		}
		y.Keys = append(y.Keys, keyYAML{Name: k.Name, Required: k.Required, Extra: extras})
	}
	for _, r := range t.Relations {
		extras, err := yamlExtraNodes(r.Extra)
		if err != nil {
			return nil, fmt.Errorf("relation %q extras: %w", r.Name, err)
		}
		y.Relations = append(y.Relations, relationYAML{
			Name: r.Name, Label: r.Label, Description: r.Description,
			TargetTypes: r.TargetTypes, Multiple: r.Multiple, Required: r.Required, Extra: extras,
		})
	}
	if len(t.Renderers) > 0 || t.DefaultFormat != "" {
		y.Render = make(map[string]yaml.Node)
		if t.DefaultFormat != "" {
			var node yaml.Node
			if err := node.Encode(t.DefaultFormat); err != nil {
				return nil, err
			}
			y.Render["default"] = node
		}
		names := make([]string, 0, len(t.Renderers))
		for name := range t.Renderers {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			renderer := t.Renderers[name]
			extras, err := yamlExtraNodes(renderer.Extra)
			if err != nil {
				return nil, fmt.Errorf("renderer %q extras: %w", name, err)
			}
			var node yaml.Node
			if err := node.Encode(rendererYAML{Scope: renderer.Scope, Template: renderer.Template, Extra: extras}); err != nil {
				return nil, err
			}
			y.Render[name] = node
		}
	}
	for _, e := range t.Emits {
		extras, err := yamlExtraNodes(e.Extra)
		if err != nil {
			return nil, fmt.Errorf("emit %q extras: %w", e.Name, err)
		}
		y.Emit = append(y.Emit, emitYAML{
			Name: e.Name, Kind: e.Kind, Description: e.Description, Template: e.Template, Extra: extras,
		})
	}
	if t.Checks.Inherit != nil || t.Checks.Set != "" || len(t.Checks.Extra) > 0 {
		extras, err := yamlExtraNodes(t.Checks.Extra)
		if err != nil {
			return nil, fmt.Errorf("checks extras: %w", err)
		}
		y.Checks = &checksYAML{Inherit: t.Checks.Inherit, Set: t.Checks.Set, Extra: extras}
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(y); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// yamlExtraValues turns inline YAML members into record extras. KnownFields
// sends every unknown member here, so a non-x name is still an error.
func yamlExtraValues(extra map[string]yaml.Node, where string) (map[string]json.RawMessage, error) {
	if len(extra) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(extra))
	for name := range extra {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make(map[string]json.RawMessage, len(extra))
	for _, name := range names {
		if !strings.HasPrefix(name, "x-") {
			return nil, fmt.Errorf("%s: unknown member %q", where, name)
		}
		node := extra[name]
		var value any
		if err := node.Decode(&value); err != nil {
			return nil, fmt.Errorf("%s: %s: %w", where, name, err)
		}
		data, err := json.Marshal(jsonableYAML(value))
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", where, name, err)
		}
		out[name] = data
	}
	return out, nil
}

// yamlExtraNodes turns record extras into inline YAML nodes.
func yamlExtraNodes(extra map[string]json.RawMessage) (map[string]yaml.Node, error) {
	if len(extra) == 0 {
		return nil, nil
	}
	out := make(map[string]yaml.Node, len(extra))
	for name, raw := range extra {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var value any
		if err := dec.Decode(&value); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		var node yaml.Node
		if err := node.Encode(yamlValue(value)); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[name] = node
	}
	return out, nil
}

// jsonableYAML converts YAML's map[any]any shapes into JSON-ready ones.
func jsonableYAML(v any) any {
	switch value := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for k, item := range value {
			out[k] = jsonableYAML(item)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(value))
		for k, item := range value {
			out[fmt.Sprint(k)] = jsonableYAML(item)
		}
		return out
	case []any:
		for i := range value {
			value[i] = jsonableYAML(value[i])
		}
		return value
	default:
		return value
	}
}

// yamlValue converts json.Number values, which YAML would quote, into numbers
// YAML can emit. Other values are recursed so maps and lists round-trip.
func yamlValue(v any) any {
	switch value := v.(type) {
	case json.Number:
		if i, err := value.Int64(); err == nil {
			return i
		}
		if f, err := value.Float64(); err == nil {
			return f
		}
		return value.String()
	case map[string]any:
		out := make(map[string]any, len(value))
		for k, item := range value {
			out[k] = yamlValue(item)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = yamlValue(item)
		}
		return out
	default:
		return value
	}
}
