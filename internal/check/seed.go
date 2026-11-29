package check

import (
	"bytes"
	"fmt"

	"go.yaml.in/yaml/v3"
)

type seedFile struct {
	Definitions []Definition `yaml:"definitions"`
	Sets        []Set        `yaml:"sets"`
}

// ParseSeed decodes and validates the seeded check definitions and sets.
func ParseSeed(data []byte) ([]Definition, []Set, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var file seedFile
	if err := dec.Decode(&file); err != nil {
		return nil, nil, fmt.Errorf("check seed: %w", err)
	}
	definitions := make(map[string]Definition, len(file.Definitions))
	for _, definition := range file.Definitions {
		if err := definition.Validate(); err != nil {
			return nil, nil, err
		}
		definitions[definition.Name] = definition
	}
	for _, set := range file.Sets {
		if err := ValidateSet(set, definitions); err != nil {
			return nil, nil, err
		}
	}
	return file.Definitions, file.Sets, nil
}
