package domain

import "fmt"

// The record kinds knowledgebase owns. Each kind has exactly one owner: this package for
// the kb-* kinds, report for problem. See .design/02-architecture.md.
const (
	KindEntry           = "kb-entry"
	KindType            = "kb-type"
	KindKey             = "kb-key"
	KindChange          = "kb-change"
	KindRevision        = "kb-revision"
	KindLog             = "kb-log"
	KindStatus          = "kb-status"
	KindSync            = "kb-sync"
	KindServerInfo      = "kb-server-info"
	KindRender          = "kb-render"
	KindCheckInput      = "kb-check-input"
	KindExport          = "kb-export"
	KindConfig          = "kb-config"
	KindCache           = "kb-cache"
	KindLifecycle       = "kb-lifecycle"
	KindLifecycleQuery  = "kb-lifecycle-query"
	KindLifecycleAnswer = "kb-lifecycle-answer"

	// KindProblem is report's record kind; report owns its schema. knowledgebase reads and
	// emits it but never publishes a second definition.
	KindProblem = "problem"
)

// SchemaVersion is the current schema version of every kb-* record. Versions
// are per owning tool, not per API version, as in .design/09-api.md.
const SchemaVersion = 1

var schemaVersions = map[string]int{
	KindEntry:           SchemaVersion,
	KindType:            SchemaVersion,
	KindKey:             SchemaVersion,
	KindChange:          SchemaVersion,
	KindRevision:        SchemaVersion,
	KindLog:             SchemaVersion,
	KindStatus:          SchemaVersion,
	KindSync:            SchemaVersion,
	KindServerInfo:      SchemaVersion,
	KindRender:          SchemaVersion,
	KindCheckInput:      SchemaVersion,
	KindExport:          SchemaVersion,
	KindConfig:          SchemaVersion,
	KindCache:           SchemaVersion,
	KindLifecycle:       SchemaVersion,
	KindLifecycleQuery:  SchemaVersion,
	KindLifecycleAnswer: SchemaVersion,
}

// CurrentSchemaVersion returns the schema version this package reads and
// writes for kind. A reader must refuse a version it does not know rather
// than guess; see CheckSchemaVersion.
func CurrentSchemaVersion(kind string) (int, bool) {
	v, ok := schemaVersions[kind]
	return v, ok
}

// SchemaVersions returns every kind this package owns with its schema
// version, for knowledgebase version.
func SchemaVersions() map[string]int {
	out := make(map[string]int, len(schemaVersions))
	for kind, v := range schemaVersions {
		out[kind] = v
	}
	return out
}

// Compatible reports whether this package understands a record of kind at
// version. Unknown kinds and versions are not compatible.
func Compatible(kind string, version int) bool {
	want, ok := schemaVersions[kind]
	return ok && version == want
}

// CheckSchemaVersion is the compatibility helper used on records read from
// the API, a cache or another process. It refuses an unknown kind or version.
func CheckSchemaVersion(kind string, version int) error {
	want, ok := schemaVersions[kind]
	if !ok {
		return fmt.Errorf("unknown record kind %q", kind)
	}
	if version != want {
		return fmt.Errorf("record kind %q has schema_version %d; this build reads %d", kind, version, want)
	}
	return nil
}

// Record is implemented by every kind this package defines. report's problem
// record implements it too but has no knowledgebase schema version.
type Record interface {
	RecordKind() string
}

// VersionedRecord is a Record whose kind carries a schema_version.
type VersionedRecord interface {
	Record
	RecordSchemaVersion() int
}

func (Entry) RecordKind() string           { return KindEntry }
func (Type) RecordKind() string            { return KindType }
func (KeyDef) RecordKind() string          { return KindKey }
func (Change) RecordKind() string          { return KindChange }
func (Revision) RecordKind() string        { return KindRevision }
func (LogEntry) RecordKind() string        { return KindLog }
func (Status) RecordKind() string          { return KindStatus }
func (Sync) RecordKind() string            { return KindSync }
func (ServerInfo) RecordKind() string      { return KindServerInfo }
func (Render) RecordKind() string          { return KindRender }
func (CheckInput) RecordKind() string      { return KindCheckInput }
func (CacheInfo) RecordKind() string       { return KindCache }
func (Lifecycle) RecordKind() string       { return KindLifecycle }
func (LifecycleQuery) RecordKind() string  { return KindLifecycleQuery }
func (LifecycleAnswer) RecordKind() string { return KindLifecycleAnswer }
func (Problem) RecordKind() string         { return KindProblem }

func (Entry) RecordSchemaVersion() int           { return SchemaVersion }
func (Type) RecordSchemaVersion() int            { return SchemaVersion }
func (KeyDef) RecordSchemaVersion() int          { return SchemaVersion }
func (Change) RecordSchemaVersion() int          { return SchemaVersion }
func (Revision) RecordSchemaVersion() int        { return SchemaVersion }
func (LogEntry) RecordSchemaVersion() int        { return SchemaVersion }
func (Status) RecordSchemaVersion() int          { return SchemaVersion }
func (Sync) RecordSchemaVersion() int            { return SchemaVersion }
func (ServerInfo) RecordSchemaVersion() int      { return SchemaVersion }
func (Render) RecordSchemaVersion() int          { return SchemaVersion }
func (CheckInput) RecordSchemaVersion() int      { return SchemaVersion }
func (CacheInfo) RecordSchemaVersion() int       { return SchemaVersion }
func (Lifecycle) RecordSchemaVersion() int       { return SchemaVersion }
func (LifecycleQuery) RecordSchemaVersion() int  { return SchemaVersion }
func (LifecycleAnswer) RecordSchemaVersion() int { return SchemaVersion }
