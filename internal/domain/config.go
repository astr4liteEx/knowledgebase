package domain

import "encoding/json"

// ConfigValue is one knowledgebase client setting, as knowledgebase config get prints it: the
// key, the effective value and the layer that set it (default, file, env or
// flag), with the file or variable for the last three. Tokens are never
// settings, so a record never carries one.
type ConfigValue struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	Key           string `json:"key"`
	Value         string `json:"value"`
	Source        string `json:"source"`
	From          string `json:"from,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var configValueKeys = []string{"kind", "schema_version", "key", "value", "source", "from"}

func (ConfigValue) RecordKind() string       { return KindConfig }
func (ConfigValue) RecordSchemaVersion() int { return SchemaVersion }

func (c ConfigValue) MarshalJSON() ([]byte, error) {
	type alias ConfigValue
	return marshalRecord(alias(c), c.Extra)
}

func (c *ConfigValue) UnmarshalJSON(data []byte) error {
	type alias ConfigValue
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, configValueKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*c = ConfigValue(a)
	return nil
}
