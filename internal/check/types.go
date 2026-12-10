// Package check defines policy checks, check sets and the runner that
// executes builtin, command and HTTP checks against a staged change. Structural
// validation lives in internal/domain and is never a policy check (ADR 0007).
package check

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// Kind is a check implementation.
type Kind string

const (
	KindBuiltin Kind = "builtin"
	KindCommand Kind = "command"
	KindHTTP    Kind = "http"
)

// Definition is one configured check.
type Definition struct {
	Name        string         `json:"name" yaml:"name"`
	Title       string         `json:"title,omitempty" yaml:"title,omitempty"`
	Description string         `json:"description,omitempty" yaml:"description,omitempty"`
	Kind        Kind           `json:"kind" yaml:"kind"`
	Enabled     bool           `json:"enabled" yaml:"enabled"`
	Required    bool           `json:"required" yaml:"required"`
	Timeout     string         `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	Config      map[string]any `json:"config,omitempty" yaml:"config,omitempty"`
}

// Set is one ordered set of check stages.
type Set struct {
	Name        string     `json:"name" yaml:"name"`
	Title       string     `json:"title,omitempty" yaml:"title,omitempty"`
	StopOnError bool       `json:"stop_on_error,omitempty" yaml:"stop_on_error,omitempty"`
	Strict      bool       `json:"strict,omitempty" yaml:"strict,omitempty"`
	Stages      [][]string `json:"stages" yaml:"stages"`
}

// TimeoutDuration returns the per-check deadline.
func (d Definition) TimeoutDuration() time.Duration {
	if d.Timeout == "" {
		return 120 * time.Second
	}
	value, err := time.ParseDuration(d.Timeout)
	if err != nil || value <= 0 {
		return 120 * time.Second
	}
	return value
}

// Validate checks a definition before it is stored.
func (d Definition) Validate() error {
	if !domain.IsSlug(d.Name) {
		return fmt.Errorf("check name %q must be a lower-case slug", d.Name)
	}
	if d.Timeout != "" {
		timeout, err := time.ParseDuration(d.Timeout)
		if err != nil || timeout <= 0 {
			return fmt.Errorf("check %q timeout %q must be a positive duration", d.Name, d.Timeout)
		}
	}
	switch d.Kind {
	case KindBuiltin:
		switch d.Name {
		case "required-tags", "required-links", "key-collisions", "title-unique", "render":
		default:
			return fmt.Errorf("check %q is not a known builtin", d.Name)
		}
		return d.validateBuiltin()
	case KindCommand:
		return d.validateCommand()
	case KindHTTP:
		return d.validateHTTP()
	default:
		return fmt.Errorf("check %q kind %q must be builtin, command or http", d.Name, d.Kind)
	}
}

func (d Definition) validateBuiltin() error {
	for _, key := range []string{"tags", "relation"} {
		if value, ok := d.Config[key]; ok {
			switch key {
			case "tags":
				if _, err := stringList(value); err != nil {
					return fmt.Errorf("check %q config tags: %w", d.Name, err)
				}
			case "relation":
				if _, ok := value.(string); !ok {
					return fmt.Errorf("check %q config relation must be a string", d.Name)
				}
			}
		}
	}
	return nil
}

func (d Definition) validateCommand() error {
	if command, _ := d.Config["command"].(string); strings.TrimSpace(command) == "" {
		return fmt.Errorf("check %q command config needs a command", d.Name)
	}
	if value, ok := d.Config["args"]; ok {
		if _, err := stringList(value); err != nil {
			return fmt.Errorf("check %q config args: %w", d.Name, err)
		}
	}
	format, _ := d.Config["format"].(string)
	switch format {
	case "", "markdown", "text", "records", "none":
	default:
		return fmt.Errorf("check %q format %q must be markdown, text, records or none", d.Name, format)
	}
	if value, ok := d.Config["env"]; ok {
		if _, ok := value.(map[string]any); !ok {
			return fmt.Errorf("check %q config env must be a map", d.Name)
		}
	}
	return nil
}

func (d Definition) validateHTTP() error {
	raw, _ := d.Config["url"].(string)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("check %q config url must be an absolute http or https URL", d.Name)
	}
	return nil
}

// ValidateSet checks names and stage shape. definitions must contain every
// referenced check.
func ValidateSet(set Set, definitions map[string]Definition) error {
	if !domain.IsSlug(set.Name) {
		return fmt.Errorf("check set name %q must be a lower-case slug", set.Name)
	}
	for stageIndex, stage := range set.Stages {
		if len(stage) == 0 {
			return fmt.Errorf("check set %q stage %d is empty", set.Name, stageIndex+1)
		}
		for _, name := range stage {
			if _, ok := definitions[name]; !ok {
				return fmt.Errorf("check set %q references unknown check %q", set.Name, name)
			}
		}
	}
	return nil
}

func stringList(value any) ([]string, error) {
	switch v := value.(type) {
	case []string:
		return v, nil
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("must be a list of strings")
			}
			out = append(out, s)
		}
		return out, nil
	case nil:
		return nil, nil
	default:
		return nil, fmt.Errorf("must be a list of strings")
	}
}

// --- persistence --------------------------------------------------------

// SaveDefinition stores one check definition.
func SaveDefinition(ctx context.Context, st *store.Store, d Definition, actor store.Actor) error {
	if err := d.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return st.PutCheck(ctx, d.Name, string(data), actor)
}

// Definition loads one check definition.
func DefinitionByName(ctx context.Context, st *store.Store, name string) (*Definition, error) {
	data, err := st.Check(ctx, name)
	if err != nil {
		return nil, err
	}
	var d Definition
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// Definitions loads every check definition.
func Definitions(ctx context.Context, st *store.Store) (map[string]Definition, error) {
	raw, err := st.Checks(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Definition, len(raw))
	for name, data := range raw {
		var d Definition
		if err := json.Unmarshal(data, &d); err != nil {
			return nil, fmt.Errorf("check %q: %w", name, err)
		}
		out[name] = d
	}
	return out, nil
}

// DeleteDefinition removes a check that no set uses.
func DeleteDefinition(ctx context.Context, st *store.Store, name string, actor store.Actor) error {
	sets, err := Sets(ctx, st)
	if err != nil {
		return err
	}
	for _, set := range sets {
		for _, stage := range set.Stages {
			for _, used := range stage {
				if used == name {
					return fmt.Errorf("%w: check %q is used by set %q", store.ErrInUse, name, set.Name)
				}
			}
		}
	}
	return st.DeleteCheck(ctx, name, actor)
}

// SaveSet stores one check set and validates its references.
func SaveSet(ctx context.Context, st *store.Store, set Set, actor store.Actor) error {
	definitions, err := Definitions(ctx, st)
	if err != nil {
		return err
	}
	if err := ValidateSet(set, definitions); err != nil {
		return err
	}
	data, err := json.Marshal(set)
	if err != nil {
		return err
	}
	return st.PutCheckSet(ctx, set.Name, string(data), actor)
}

// SetByName loads one check set.
func SetByName(ctx context.Context, st *store.Store, name string) (*Set, error) {
	data, err := st.CheckSet(ctx, name)
	if err != nil {
		return nil, err
	}
	var set Set
	if err := json.Unmarshal(data, &set); err != nil {
		return nil, err
	}
	return &set, nil
}

// Sets loads every check set.
func Sets(ctx context.Context, st *store.Store) (map[string]Set, error) {
	raw, err := st.CheckSets(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Set, len(raw))
	for name, data := range raw {
		var set Set
		if err := json.Unmarshal(data, &set); err != nil {
			return nil, fmt.Errorf("check set %q: %w", name, err)
		}
		out[name] = set
	}
	return out, nil
}

// DeleteSet removes a check set.
func DeleteSet(ctx context.Context, st *store.Store, name string, actor store.Actor) error {
	return st.DeleteCheckSet(ctx, name, actor)
}
