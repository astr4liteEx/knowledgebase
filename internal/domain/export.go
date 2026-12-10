package domain

import (
	"encoding/json"
	"fmt"
)

// ExportFormat names the stream an export header opens. A reader refuses any
// other format rather than guessing.
const ExportFormat = "kb-export"

// ExportHeader is the first record of a knowledgebase export: a JSON Lines stream of the
// header, then kb-type, kb-key and published kb-entry records. The counts let
// an importer detect a truncated stream. An export is for portability and
// review; it is not a backup (no history, changes, checks, audit, settings
// or tokens). See .design/13-operations.md.
type ExportHeader struct {
	Kind          string       `json:"kind"`
	SchemaVersion int          `json:"schema_version"`
	Format        string       `json:"format"`
	ExportedAt    string       `json:"exported_at"`
	Server        ExportServer `json:"server"`
	API           int          `json:"api"`
	Cursor        int64        `json:"cursor"`
	Counts        ExportCounts `json:"counts"`

	Extra map[string]json.RawMessage `json:"-"`
}

// ExportServer names the server that wrote an export.
type ExportServer struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ExportCounts is the number of records of each kind after the header.
type ExportCounts struct {
	Types   int `json:"types"`
	Keys    int `json:"keys"`
	Entries int `json:"entries"`
}

var exportHeaderKeys = []string{
	"kind", "schema_version", "format", "exported_at", "server", "api",
	"cursor", "counts",
}

func (ExportHeader) RecordKind() string       { return KindExport }
func (ExportHeader) RecordSchemaVersion() int { return SchemaVersion }

func (h ExportHeader) MarshalJSON() ([]byte, error) {
	type alias ExportHeader
	return marshalRecord(alias(h), h.Extra)
}

func (h *ExportHeader) UnmarshalJSON(data []byte) error {
	type alias ExportHeader
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, exportHeaderKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*h = ExportHeader(a)
	return nil
}

// Validate checks the header's kind, version, format and counts.
func (h *ExportHeader) Validate() Problems {
	var p Problems
	if h == nil {
		p.Add(RuleInput, "export header is null")
		return p
	}
	if h.Kind != KindExport {
		p.Add(RuleSchema, "the first record must be a %s header, got kind %q", KindExport, h.Kind)
		return p
	}
	if err := CheckSchemaVersion(h.Kind, h.SchemaVersion); err != nil {
		p.Add(RuleSchema, "%v", err)
	}
	if h.Format != ExportFormat {
		p.Add(RuleSchema, "export format %q is not %q", h.Format, ExportFormat)
	}
	if h.ExportedAt != "" {
		if err := ValidateTimestamp(h.ExportedAt); err != nil {
			p.Add(RuleSchema, "exported_at: %v", err)
		}
	}
	if h.Counts.Types < 0 || h.Counts.Keys < 0 || h.Counts.Entries < 0 {
		p.Add(RuleSchema, "export counts must not be negative")
	}
	return p
}

// String summarises the header for messages.
func (h ExportHeader) String() string {
	return fmt.Sprintf("export of %s %s at %s (%d types, %d keys, %d entries)",
		h.Server.Name, h.Server.Version, h.ExportedAt, h.Counts.Types, h.Counts.Keys, h.Counts.Entries)
}
