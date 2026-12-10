package api

import (
	"encoding/json"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// GenerateTypeSchema builds the JSON Schema 2020-12 document for one type's
// entries. It is generated from the field model and is not the source of
// truth; renderers, emits and link semantics cannot be expressed in it.
func GenerateTypeSchema(t *domain.Type) map[string]any {
	contentProps := make(map[string]any, len(t.Fields))
	var required []string
	for i := range t.Fields {
		field := &t.Fields[i]
		contentProps[field.Name] = fieldSchema(field)
		if field.Required {
			required = append(required, field.Name)
		}
	}
	content := map[string]any{
		"type":                 "object",
		"properties":           contentProps,
		"additionalProperties": true,
	}
	if len(required) > 0 {
		content["required"] = required
	}
	return map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"title":   "kb-entry: " + t.Title,
		"type":    "object",
		"properties": map[string]any{
			"kind":           map[string]any{"const": domain.KindEntry},
			"schema_version": map[string]any{"const": domain.SchemaVersion},
			"id":             map[string]any{"type": "string", "pattern": "^kb_[0-9a-hjkmnp-tv-z]{26}$"},
			"type":           map[string]any{"const": t.Name},
			"slug":           map[string]any{"type": "string", "pattern": "^[a-z0-9][a-z0-9-]{1,63}$"},
			"title":          map[string]any{"type": "string", "minLength": 1, "maxLength": 200},
			"summary":        map[string]any{"type": "string", "maxLength": 2048},
			"content":        content,
			"tags": map[string]any{
				"type": "array", "maxItems": 50,
				"items": map[string]any{"type": "string", "pattern": "^[a-z0-9][a-z0-9-]{0,63}$"},
			},
			"keys": map[string]any{
				"type": "object",
				"additionalProperties": map[string]any{
					"type": "array", "maxItems": domain.MaxKeyValues,
					"items": map[string]any{"type": "string", "minLength": 1, "maxLength": domain.MaxKeyValueChars},
				},
			},
			"links": map[string]any{
				"type": "array", "maxItems": 500,
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"relation": map[string]any{"type": "string"},
						"target":   map[string]any{"type": "string", "pattern": "^kb_[0-9a-hjkmnp-tv-z]{26}$"},
					},
					"required":             []string{"relation", "target"},
					"additionalProperties": true,
				},
			},
			"rev":        map[string]any{"type": "string"},
			"created_at": map[string]any{"type": "string", "format": "date-time"},
			"updated_at": map[string]any{"type": "string", "format": "date-time"},
			"status":     map[string]any{"enum": []string{"published", "deleted"}},
		},
		"required":             []string{"kind", "schema_version", "id", "type", "slug", "title", "content", "tags", "keys", "links"},
		"additionalProperties": true,
	}
}

func fieldSchema(field *domain.Field) map[string]any {
	schema := map[string]any{}
	switch field.Type {
	case domain.FieldString, domain.FieldText, domain.FieldMarkdown:
		schema["type"] = "string"
		if field.MinLength != nil {
			schema["minLength"] = *field.MinLength
		}
		if field.MaxLength != nil {
			schema["maxLength"] = *field.MaxLength
		}
		if field.Pattern != "" {
			schema["pattern"] = field.Pattern
		}
	case domain.FieldNumber:
		schema["type"] = "number"
		if field.Min != nil {
			schema["minimum"] = *field.Min
		}
		if field.Max != nil {
			schema["maximum"] = *field.Max
		}
	case domain.FieldBool:
		schema["type"] = "boolean"
	case domain.FieldEnum:
		schema["type"] = "string"
		schema["enum"] = field.Values
	case domain.FieldList:
		schema["type"] = "array"
		items := map[string]any{"type": "string"}
		schema["items"] = items
		if field.Max != nil && *field.Max >= 0 {
			schema["maxItems"] = int(*field.Max)
		}
	}
	if len(field.Default) > 0 {
		var value any
		if err := json.Unmarshal(field.Default, &value); err == nil {
			schema["default"] = value
		}
	}
	return schema
}
