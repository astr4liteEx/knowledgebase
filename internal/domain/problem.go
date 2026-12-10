package domain

import (
	"encoding/json"
	"fmt"
	"strings"
)

// The structural problem rules in step 02's contract. They are public: the
// CLI and API prints them, scripts test them, and later steps must not rename
// them. RuleRender belongs to the render and check layers but is defined here
// so every package uses one spelling.
const (
	RuleSchema = "schema"
	RuleKey    = "key"
	RuleLink   = "link"
	RuleSlug   = "slug"
	RuleRev    = "rev"
	RuleLimit  = "limit"
	RuleInput  = "input"
	RuleExists = "exists"
	RuleRender = "render"
)

// Level is how serious a problem is. report owns the vocabulary.
type Level string

const (
	LevelError   Level = "error"
	LevelWarning Level = "warning"
)

// Problem is one report problem record. report owns the kind and its schema; this
// struct mirrors report's fields so knowledgebase can emit and read problems without
// depending on an unpublished module. x-kb-entry and x-kb-field are knowledgebase's
// optional pointers inside an entry (see .design/08-checks.md).
type Problem struct {
	Kind        string   `json:"kind"`
	Path        string   `json:"path"`
	Line        int      `json:"line,omitempty"`
	Column      int      `json:"column,omitempty"`
	Rule        string   `json:"rule"`
	Level       Level    `json:"level"`
	Message     string   `json:"message"`
	Command     string   `json:"command,omitempty"`
	Suggestions []string `json:"suggestions,omitempty"`
	EndColumn   int      `json:"end_column,omitempty"`
	Rev         string   `json:"rev,omitempty"`
	XKBEntry    string   `json:"x-kb-entry,omitempty"`
	XKBField    string   `json:"x-kb-field,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var problemKeys = []string{
	"kind", "path", "line", "column", "rule", "level", "message",
	"command", "suggestions", "end_column", "rev", "x-kb-entry", "x-kb-field",
}

// NewProblem builds an error-level problem with path "-", which is the
// report convention for a record read from a stream.
func NewProblem(rule string, format string, args ...any) Problem {
	return Problem{
		Kind:    KindProblem,
		Path:    "-",
		Rule:    rule,
		Level:   LevelError,
		Message: fmt.Sprintf(format, args...),
	}
}

// NewWarning builds a warning-level problem.
func NewWarning(rule string, format string, args ...any) Problem {
	p := NewProblem(rule, format, args...)
	p.Level = LevelWarning
	return p
}

// WithEntry points the problem at an entry.
func (p Problem) WithEntry(id string) Problem {
	p.XKBEntry = id
	return p
}

// WithField points the problem at a field inside an entry.
func (p Problem) WithField(field string) Problem {
	p.XKBField = field
	return p
}

// WithPath points the problem at a path other than the stream.
func (p Problem) WithPath(path string) Problem {
	p.Path = path
	return p
}

func (p Problem) Error() string { return p.Message }

func (p Problem) MarshalJSON() ([]byte, error) {
	type alias Problem
	return marshalRecord(alias(p), p.Extra)
}

func (p *Problem) UnmarshalJSON(data []byte) error {
	type alias Problem
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, problemKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*p = Problem(a)
	return nil
}

// Problems is an ordered collection. Validation appends problems in a stable
// order: change shape, base revisions, then entries by op order and fields by
// declaration order.
type Problems []Problem

// ValidateProblem checks the shape of one report problem record. report owns the
// schema; this is the subset knowledgebase needs before it stores or re-emits a problem.
func ValidateProblem(prob Problem) Problems {
	var p Problems
	if prob.Kind != KindProblem {
		p.AddAt(RuleInput, "", "", "problem kind must be %q, got %q", KindProblem, prob.Kind)
	}
	if prob.Path == "" {
		p.AddAt(RuleInput, "", "", "problem path is required")
	}
	if prob.Rule == "" {
		p.AddAt(RuleInput, "", "", "problem rule is required")
	}
	if prob.Level != LevelError && prob.Level != LevelWarning {
		p.AddAt(RuleInput, "", "", "problem level %q must be error or warning", prob.Level)
	}
	if prob.Message == "" {
		p.AddAt(RuleInput, "", "", "problem message is required")
	}
	if prob.Line < 0 {
		p.AddAt(RuleInput, "", "", "problem line must be positive")
	}
	if prob.Column < 0 {
		p.AddAt(RuleInput, "", "", "problem column must be positive")
	}
	if prob.EndColumn < 0 {
		p.AddAt(RuleInput, "", "", "problem end_column must be positive")
	}
	if prob.Column != 0 && prob.Line == 0 {
		p.AddAt(RuleInput, "", "", "problem column is set without a line")
	}
	if prob.EndColumn != 0 && prob.Column == 0 {
		p.AddAt(RuleInput, "", "", "problem end_column is set without a column")
	}
	return p
}

// Add appends an error-level problem.
func (p *Problems) Add(rule string, format string, args ...any) {
	*p = append(*p, NewProblem(rule, format, args...))
}

// AddAt appends an error-level problem. entryID and field are recorded as
// x-kb-entry and x-kb-field only when entryID is a valid entry ID, so a
// type, key or change name is never mistaken for an entry pointer.
func (p *Problems) AddAt(rule, entryID, field string, format string, args ...any) {
	prob := NewProblem(rule, format, args...)
	if IsEntryID(entryID) {
		prob.XKBEntry = entryID
		if field != "" {
			prob.XKBField = field
		}
	}
	*p = append(*p, prob)
}

// AddProblem appends existing problems.
func (p *Problems) AddProblem(prob ...Problem) { *p = append(*p, prob...) }

// HasErrors reports whether any problem is error-level.
func (p Problems) HasErrors() bool {
	for _, prob := range p {
		if prob.Level == LevelError {
			return true
		}
	}
	return false
}

// Errors returns only the error-level problems.
func (p Problems) Errors() Problems {
	var out Problems
	for _, prob := range p {
		if prob.Level == LevelError {
			out = append(out, prob)
		}
	}
	return out
}

// Warnings returns only the warning-level problems.
func (p Problems) Warnings() Problems {
	var out Problems
	for _, prob := range p {
		if prob.Level == LevelWarning {
			out = append(out, prob)
		}
	}
	return out
}

// ByRule returns the problems with the given rule, in order.
func (p Problems) ByRule(rule string) Problems {
	var out Problems
	for _, prob := range p {
		if prob.Rule == rule {
			out = append(out, prob)
		}
	}
	return out
}

// Error summarises the first error; callers that need all messages print the
// records. It implements error so validation can return Problems directly.
func (p Problems) Error() string {
	for _, prob := range p {
		if prob.Level == LevelError {
			if len(p) == 1 {
				return prob.Message
			}
			return fmt.Sprintf("%s (and %d more problems)", prob.Message, len(p)-1)
		}
	}
	if len(p) == 0 {
		return "no problems"
	}
	var messages []string
	for _, prob := range p {
		messages = append(messages, prob.Message)
	}
	return strings.Join(messages, "; ")
}
