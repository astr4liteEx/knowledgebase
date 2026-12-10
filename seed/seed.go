// Package seed embeds the built-in types and key definitions. It is the only
// package that reads the authoring YAML at build time; the store receives
// validated domain records.
package seed

import (
	"bufio"
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"sort"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/render"
	"go.yaml.in/yaml/v3"
)

//go:embed types/*.yaml keys.yaml checks.yaml demo.jsonl lifecycle-aliases.yaml
var files embed.FS

type keyYAML struct {
	Name        string               `yaml:"name"`
	Title       string               `yaml:"title,omitempty"`
	Description string               `yaml:"description,omitempty"`
	Input       string               `yaml:"input,omitempty"`
	Normalize   domain.NormalizeMode `yaml:"normalize,omitempty"`
	Pattern     string               `yaml:"pattern,omitempty"`
}

// Keys returns the seeded key definitions in file order. They are validated
// against the same rules as an admin-created key.
func Keys() ([]*domain.KeyDef, error) {
	data, err := files.ReadFile("keys.yaml")
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var raw []keyYAML
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("seed keys: %w", err)
	}
	if err := yamlEOF(dec); err != nil {
		return nil, err
	}
	keys := make([]*domain.KeyDef, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, k := range raw {
		key := &domain.KeyDef{
			Kind: domain.KindKey, SchemaVersion: domain.SchemaVersion,
			Name: k.Name, Title: k.Title, Description: k.Description,
			Input: k.Input, Normalize: k.Normalize, Pattern: k.Pattern,
		}
		if seen[key.Name] {
			return nil, fmt.Errorf("seed key %q is defined twice", key.Name)
		}
		seen[key.Name] = true
		if p := domain.ValidateKeyDef(key); p.HasErrors() {
			return nil, fmt.Errorf("seed key %q: %w", key.Name, p)
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// Types returns the seeded type definitions in filename order, validated
// against the seeded key registry and each other.
func Types() ([]*domain.Type, error) {
	keys, err := Keys()
	if err != nil {
		return nil, err
	}
	world := domain.NewMapWorld()
	for _, key := range keys {
		world.AddKey(key)
	}

	names, err := fs.Glob(files, "types/*.yaml")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	types := make([]*domain.Type, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		data, err := files.ReadFile(name)
		if err != nil {
			return nil, err
		}
		typ, err := render.ParseTypeYAML(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if seen[typ.Name] {
			return nil, fmt.Errorf("seed type %q is defined twice", typ.Name)
		}
		seen[typ.Name] = true
		world.AddType(typ)
		types = append(types, typ)
	}
	for _, typ := range types {
		if p := domain.ValidateType(typ, world); p.HasErrors() {
			return nil, fmt.Errorf("seed type %q: %w", typ.Name, p)
		}
	}
	return types, nil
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

// Demo returns the hand-written sample entries `knowledgebase-server seed --demo` and
// `knowledgebase-server init --demo` add: two commands, three scanner findings, the four
// report-table findings, a report page and a note, over the seeded types and
// keys. They use documentation names only and are validated against the
// seeded world before they are returned.
func Demo() ([]*domain.Entry, error) {
	data, err := files.ReadFile("demo.jsonl")
	if err != nil {
		return nil, err
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	var entries []*domain.Entry
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var entry domain.Entry
		if err := json.Unmarshal(line, &entry); err != nil {
			return nil, fmt.Errorf("seed demo line %d: %w", len(entries)+1, err)
		}
		if entry.Kind != domain.KindEntry || entry.SchemaVersion != domain.SchemaVersion {
			return nil, fmt.Errorf("seed demo %s: kind or schema_version is wrong", entry.Slug)
		}
		// The store sets the revision and timestamps on apply.
		entry.Rev, entry.CreatedAt, entry.UpdatedAt = "", "", ""
		entries = append(entries, &entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	keys, err := Keys()
	if err != nil {
		return nil, err
	}
	types, err := Types()
	if err != nil {
		return nil, err
	}
	world := domain.NewMapWorld()
	for _, key := range keys {
		world.AddKey(key)
	}
	for _, typ := range types {
		world.AddType(typ)
	}
	ids := make(map[string]bool, len(entries))
	slugs := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if ids[entry.ID] {
			return nil, fmt.Errorf("seed demo entry %s is defined twice", entry.ID)
		}
		if slugs[entry.Slug] {
			return nil, fmt.Errorf("seed demo slug %s is defined twice", entry.Slug)
		}
		ids[entry.ID] = true
		slugs[entry.Slug] = true
		world.AddEntry(entry)
	}
	for _, entry := range entries {
		if p := domain.ValidateEntry(entry, world); p.HasErrors() {
			return nil, fmt.Errorf("seed demo entry %s: %w", entry.Slug, p)
		}
	}
	return entries, nil
}
