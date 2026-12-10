package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"go.yaml.in/yaml/v3"
)

// The YAML authoring form is deliberately separate from the JSON store form:
// YAML uses render/emit and a render.default scalar, while the record uses
// renderers/default_format and emits. See .design/04-type-system.md.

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
}

type keyYAML struct {
	Name     string `yaml:"name"`
	Required bool   `yaml:"required,omitempty"`
}

type relationYAML struct {
	Name        string   `yaml:"name"`
	Label       string   `yaml:"label,omitempty"`
	Description string   `yaml:"description,omitempty"`
	TargetTypes []string `yaml:"target_types,omitempty"`
	Multiple    *bool    `yaml:"multiple,omitempty"`
	Required    bool     `yaml:"required,omitempty"`
}

type rendererYAML struct {
	Scope    domain.RendererScope `yaml:"scope,omitempty"`
	Template string               `yaml:"template,omitempty"`
}

type emitYAML struct {
	Name        string `yaml:"name"`
	Kind        string `yaml:"kind"`
	Description string `yaml:"description,omitempty"`
	Template    string `yaml:"template"`
}

type checksYAML struct {
	Inherit *bool  `yaml:"inherit,omitempty"`
	Set     string `yaml:"set,omitempty"`
}

// ParseTypeYAML decodes one type definition in authoring form. Unknown keys
// are errors. The caller validates the returned type against its key registry
// and the other types.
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
	typ := &domain.Type{
		Kind:          domain.KindType,
		SchemaVersion: y.SchemaVersion,
		Name:          y.Name,
		Title:         y.Title,
		Group:         y.Group,
		Description:   y.Description,
	}
	if typ.SchemaVersion == 0 {
		typ.SchemaVersion = domain.SchemaVersion
	}
	for _, f := range y.Fields {
		field := domain.Field{
			Name: f.Name, Label: f.Label, Description: f.Description,
			Type: f.Type, Required: f.Required, Min: f.Min, Max: f.Max,
			MinLength: f.MinLength, MaxLength: f.MaxLength, Values: f.Values,
			Pattern: f.Pattern, Format: f.Format, Of: f.Of,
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
		typ.Keys = append(typ.Keys, domain.KeyBinding{Name: k.Name, Required: k.Required})
	}
	for _, r := range y.Relations {
		typ.Relations = append(typ.Relations, domain.Relation{
			Name: r.Name, Label: r.Label, Description: r.Description,
			TargetTypes: r.TargetTypes, Multiple: r.Multiple, Required: r.Required,
		})
	}
	renderers, defaultFormat, err := parseRender(y.Render)
	if err != nil {
		return nil, err
	}
	typ.Renderers = renderers
	typ.DefaultFormat = defaultFormat
	for _, e := range y.Emit {
		typ.Emits = append(typ.Emits, domain.Emit{
			Name: e.Name, Kind: e.Kind, Description: e.Description, Template: e.Template,
		})
	}
	if y.Checks != nil {
		typ.Checks = domain.CheckBinding{Inherit: y.Checks.Inherit, Set: y.Checks.Set}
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
		renderer, err := parseRendererNode(&node)
		if err != nil {
			return nil, "", fmt.Errorf("render.%s: %w", name, err)
		}
		renderers[name] = renderer
	}
	return renderers, defaultFormat, nil
}

func parseRendererNode(node *yaml.Node) (domain.Renderer, error) {
	var out domain.Renderer
	if node.Kind == 0 || node.Tag == "!!null" {
		return out, nil
	}
	if node.Kind != yaml.MappingNode {
		return out, fmt.Errorf("renderer must be a mapping")
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i].Value
		value := node.Content[i+1]
		switch key {
		case "scope":
			if err := value.Decode(&out.Scope); err != nil {
				return out, err
			}
		case "template":
			if err := value.Decode(&out.Template); err != nil {
				return out, err
			}
		default:
			return out, fmt.Errorf("unknown renderer member %q", key)
		}
	}
	return out, nil
}

// EncodeTypeYAML writes a type in the authoring form. It omits the revision
// and updated_at, which belong to the store record, and sorts renderer keys so
// exports are stable.
func EncodeTypeYAML(t *domain.Type) ([]byte, error) {
	if t == nil {
		return nil, fmt.Errorf("type is null")
	}
	y := typeYAML{
		Name: t.Name, Title: t.Title, Group: t.Group,
		Description: t.Description, SchemaVersion: t.SchemaVersion,
	}
	for i := range t.Fields {
		field := &t.Fields[i]
		f := fieldYAML{
			Name: field.Name, Label: field.Label, Description: field.Description,
			Type: field.Type, Required: field.Required, Min: field.Min,
			Max: field.Max, MinLength: field.MinLength, MaxLength: field.MaxLength,
			Values: field.Values, Pattern: field.Pattern, Format: field.Format,
			Of: field.Of,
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
		y.Keys = append(y.Keys, keyYAML{Name: k.Name, Required: k.Required})
	}
	for _, r := range t.Relations {
		y.Relations = append(y.Relations, relationYAML{
			Name: r.Name, Label: r.Label, Description: r.Description,
			TargetTypes: r.TargetTypes, Multiple: r.Multiple, Required: r.Required,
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
			var node yaml.Node
			if err := node.Encode(rendererYAML{Scope: renderer.Scope, Template: renderer.Template}); err != nil {
				return nil, err
			}
			y.Render[name] = node
		}
	}
	for _, e := range t.Emits {
		y.Emit = append(y.Emit, emitYAML{
			Name: e.Name, Kind: e.Kind, Description: e.Description, Template: e.Template,
		})
	}
	if t.Checks.Inherit != nil || t.Checks.Set != "" {
		y.Checks = &checksYAML{Inherit: t.Checks.Inherit, Set: t.Checks.Set}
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
