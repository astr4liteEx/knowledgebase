package cli

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// knowledgebase mcp's input schemas are written out, so that each carries its bounds;
// the MCP SDK checks every call's arguments against them before a tool
// runs, refusing unknown members. TestMCPInputSchemasMatchInputs checks that
// each names the same members as the Go input it decodes into.

// Name patterns, as internal/domain checks them, so that a malformed name
// fails before any request.
const (
	mcpEntryRefPattern = `^(kb_[0-9a-hjkmnp-tv-z]{26}|[a-z0-9][a-z0-9-]{1,63})$`
	mcpSlugPattern     = `^[a-z0-9][a-z0-9-]{1,63}$`
	mcpKeyNamePattern  = `^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`
	mcpChangeIDPattern = `^chg_[0-9a-hjkmnp-tv-z]{26}$`
)

// mcpObject is an object schema that refuses members it does not list.
func mcpObject(properties map[string]*jsonschema.Schema, required ...string) *jsonschema.Schema {
	if properties == nil {
		properties = map[string]*jsonschema.Schema{}
	}
	return &jsonschema.Schema{
		Type: "object", Properties: properties, Required: required,
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}

// mcpText is a string of at most maxLength characters.
func mcpText(description string, maxLength int) *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Description: description, MaxLength: jsonschema.Ptr(maxLength)}
}

// mcpName is a non-empty string, matching pattern unless it is empty.
func mcpName(description, pattern string, maxLength int) *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "string", Description: description, Pattern: pattern,
		MinLength: jsonschema.Ptr(1), MaxLength: jsonschema.Ptr(maxLength),
	}
}

// Names the read and proposal tools share, each a new schema so that each
// property keeps its own description.
func mcpEntryRef(description string) *jsonschema.Schema {
	return mcpName(description, mcpEntryRefPattern, 64)
}

func mcpTypeName(description string) *jsonschema.Schema {
	return mcpName(description, mcpSlugPattern, 64)
}

func mcpKeyName(description string) *jsonschema.Schema {
	return mcpName(description, mcpKeyNamePattern, 100)
}

func mcpArray(description string, items *jsonschema.Schema, minItems, maxItems int) *jsonschema.Schema {
	s := &jsonschema.Schema{Type: "array", Description: description, Items: items, MaxItems: jsonschema.Ptr(maxItems)}
	if minItems > 0 {
		s.MinItems = jsonschema.Ptr(minItems)
	}
	return s
}

func mcpInteger(description string, minimum, maximum, def int) *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "integer", Description: description,
		Minimum: jsonschema.Ptr(float64(minimum)), Maximum: jsonschema.Ptr(float64(maximum)), Default: mcpJSON(def),
	}
}

func mcpBoolean(description string) *jsonschema.Schema {
	return &jsonschema.Schema{Type: "boolean", Description: description, Default: mcpJSON(false)}
}

func mcpEnum(description string, values ...string) *jsonschema.Schema {
	enum := make([]any, len(values))
	for i, v := range values {
		enum[i] = v
	}
	return &jsonschema.Schema{Type: "string", Description: description, Enum: enum}
}

// mcpLists is an object whose members are lists of strings, as an entry's
// keys and links are: a key name or relation, then its values or targets.
func mcpLists(description, namePattern string, maxNames, maxItems, maxLength int) *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "object", Description: description, MaxProperties: jsonschema.Ptr(maxNames),
		PropertyNames: &jsonschema.Schema{Type: "string", Pattern: namePattern, MaxLength: jsonschema.Ptr(100)},
		AdditionalProperties: &jsonschema.Schema{
			Type: "array", MaxItems: jsonschema.Ptr(maxItems),
			Items: &jsonschema.Schema{Type: "string", MinLength: jsonschema.Ptr(1), MaxLength: jsonschema.Ptr(maxLength)},
		},
	}
}

func mcpJSON(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

// mcpRecordSchemas describe knowledgebase's records in tool results as objects. Their
// full JSON Schemas are in schema/; a schema inferred from the Go types
// would refuse the x-* members records may carry.
var mcpRecordSchemas = map[reflect.Type]*jsonschema.Schema{
	reflect.TypeFor[domain.Entry]():   {Type: "object", Description: "A kb-entry record, as knowledgebase entry get --json prints it"},
	reflect.TypeFor[domain.Type]():    {Type: "object", Description: "A kb-type record, as knowledgebase type get --json prints it"},
	reflect.TypeFor[domain.KeyDef]():  {Type: "object", Description: "A kb-key record, as knowledgebase key get --json prints it"},
	reflect.TypeFor[domain.Problem](): {Type: "object", Description: "An report problem record"},
}

// mcpOutput is the output schema of a tool whose results are T. The SDK
// checks every result against it.
func mcpOutput[T any]() *jsonschema.Schema {
	s, err := jsonschema.For[T](&jsonschema.ForOptions{TypeSchemas: mcpRecordSchemas})
	if err != nil {
		panic(fmt.Sprintf("knowledgebase mcp: output schema for %v: %v", reflect.TypeFor[T](), err))
	}
	return s
}

// mcpReadOnly marks a read tool: it only reads knowledgebase-server, a closed world.
func mcpReadOnly(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: jsonschema.Ptr(false)}
}

// mcpProposes marks a proposal tool: it adds a change for review, which
// replaces or removes an entry only once a reviewer approves it.
func mcpProposes(title string, destructive bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, DestructiveHint: jsonschema.Ptr(destructive), OpenWorldHint: jsonschema.Ptr(false)}
}
