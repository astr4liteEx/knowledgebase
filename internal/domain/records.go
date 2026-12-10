package domain

import "encoding/json"

// Revision is one entry revision shown by `knowledgebase entry history`. The change
// message is the human summary; slug, title and type are display conveniences
// and may be absent in older records.
type Revision struct {
	Kind          string      `json:"kind"`
	SchemaVersion int         `json:"schema_version"`
	EntryID       string      `json:"entry_id"`
	Rev           string      `json:"rev"`
	ChangeID      string      `json:"change_id"`
	Author        Author      `json:"author"`
	Message       string      `json:"message"`
	CreatedAt     string      `json:"created_at"`
	Status        EntryStatus `json:"status,omitempty"`
	Sequence      int64       `json:"sequence,omitempty"`
	Slug          string      `json:"slug,omitempty"`
	Title         string      `json:"title,omitempty"`
	Type          string      `json:"type,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var revisionKeys = []string{
	"kind", "schema_version", "entry_id", "rev", "change_id", "author",
	"message", "created_at", "status", "sequence", "slug", "title", "type",
}

func (r Revision) MarshalJSON() ([]byte, error) {
	type alias Revision
	return marshalRecord(alias(r), r.Extra)
}

func (r *Revision) UnmarshalJSON(data []byte) error {
	type alias Revision
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, revisionKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*r = Revision(a)
	return nil
}

// LogEntry is one row of the client-visible changelog.
type LogEntry struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	Sequence      int64  `json:"sequence"`
	Time          string `json:"time"`
	Author        Author `json:"author"`
	Action        string `json:"action"`
	ChangeID      string `json:"change_id"`
	EntryID       string `json:"entry_id,omitempty"`
	Slug          string `json:"slug,omitempty"`
	Title         string `json:"title,omitempty"`
	Type          string `json:"type,omitempty"`
	Message       string `json:"message"`
	Forced        bool   `json:"forced,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var logKeys = []string{
	"kind", "schema_version", "sequence", "time", "author", "action",
	"change_id", "entry_id", "slug", "title", "type", "message", "forced",
}

func (l LogEntry) MarshalJSON() ([]byte, error) {
	type alias LogEntry
	return marshalRecord(alias(l), l.Extra)
}

func (l *LogEntry) UnmarshalJSON(data []byte) error {
	type alias LogEntry
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, logKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*l = LogEntry(a)
	return nil
}

// ServerInfo is the unauthenticated /info record: identity, versions, cursor
// and capabilities. knowledgebase server info and knowledgebase server login fill in the members
// the server cannot know about the caller: the URL knowledgebase used, the token it
// authenticated as and what that token can read.
type ServerInfo struct {
	Kind          string   `json:"kind"`
	SchemaVersion int      `json:"schema_version"`
	Name          string   `json:"name"`
	Version       string   `json:"version"`
	API           int      `json:"api"`
	Cursor        int64    `json:"cursor"`
	Capabilities  []string `json:"capabilities,omitempty"`
	// ServerURL, Auth and Counts are set by the client, never by /info.
	ServerURL string        `json:"server_url,omitempty"`
	Auth      *ServerAuth   `json:"auth,omitempty"`
	Counts    *ServerCounts `json:"counts,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

// ServerAuth is the token a client authenticated as: its name, role and
// scopes, from /api/v1/me. It never holds the token.
type ServerAuth struct {
	Name   string   `json:"name"`
	Role   string   `json:"role"`
	Scopes []string `json:"scopes"`
}

// ServerCounts are the published entries, types and key definitions a token
// can read.
type ServerCounts struct {
	Entries int `json:"entries"`
	Types   int `json:"types"`
	Keys    int `json:"keys"`
}

var serverInfoKeys = []string{
	"kind", "schema_version", "name", "version", "api", "cursor",
	"capabilities", "server_url", "auth", "counts",
}

func (s ServerInfo) MarshalJSON() ([]byte, error) {
	type alias ServerInfo
	return marshalRecord(alias(s), s.Extra)
}

func (s *ServerInfo) UnmarshalJSON(data []byte) error {
	type alias ServerInfo
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, serverInfoKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*s = ServerInfo(a)
	return nil
}

// Status is `knowledgebase status`: server reachability plus local cache and overlay
// state. It works offline, with reachable false.
type Status struct {
	Kind           string `json:"kind"`
	SchemaVersion  int    `json:"schema_version"`
	ServerURL      string `json:"server_url"`
	Reachable      bool   `json:"reachable"`
	ServerVersion  string `json:"server_version,omitempty"`
	API            int    `json:"api,omitempty"`
	ServerSchema   int    `json:"server_schema_version,omitempty"`
	CachePath      string `json:"cache_path"`
	Cursor         int64  `json:"cursor"`
	LastSync       string `json:"last_sync,omitempty"`
	PendingChanges int    `json:"pending_changes"`
	Error          string `json:"error,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var statusKeys = []string{
	"kind", "schema_version", "server_url", "reachable", "server_version",
	"api", "server_schema_version", "cache_path", "cursor", "last_sync",
	"pending_changes", "error",
}

func (s Status) MarshalJSON() ([]byte, error) {
	type alias Status
	return marshalRecord(alias(s), s.Extra)
}

func (s *Status) UnmarshalJSON(data []byte) error {
	type alias Status
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, statusKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*s = Status(a)
	return nil
}

// Sync is the record `knowledgebase sync` prints after a successful run.
type Sync struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	Cursor        int64  `json:"cursor"`
	Full          bool   `json:"full,omitempty"`
	Types         int    `json:"types"`
	Keys          int    `json:"keys"`
	Entries       int    `json:"entries"`
	Deleted       int    `json:"deleted"`

	Extra map[string]json.RawMessage `json:"-"`
}

var syncKeys = []string{
	"kind", "schema_version", "cursor", "full", "types", "keys", "entries",
	"deleted",
}

func (s Sync) MarshalJSON() ([]byte, error) {
	type alias Sync
	return marshalRecord(alias(s), s.Extra)
}

func (s *Sync) UnmarshalJSON(data []byte) error {
	type alias Sync
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, syncKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*s = Sync(a)
	return nil
}

// CacheInfo is the record knowledgebase cache verify and knowledgebase cache clear print: where the
// cache is, the server it is bound to, its sync cursor, what it holds and,
// from verify, SQLite's integrity verdict. See
// .design/11-client-cache-and-sync.md.
type CacheInfo struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	Path          string `json:"path"`
	// ServerURL is the server the cache is bound to; empty until the first
	// sync or read writes to it.
	ServerURL string `json:"server_url,omitempty"`
	// Schema is the cache's own schema version (SQLite's user_version).
	Schema   int    `json:"schema"`
	Cursor   int64  `json:"cursor"`
	LastSync string `json:"last_sync,omitempty"`
	// Search is fts5, or like when SQLite has no FTS5.
	Search    string `json:"search"`
	Types     int    `json:"types"`
	Keys      int    `json:"keys"`
	Entries   int    `json:"entries"`
	Deleted   int    `json:"deleted"`
	Revisions int    `json:"revisions"`
	// PendingChanges are the client's own open changes kept in the cache.
	PendingChanges int `json:"pending_changes"`
	// Integrity is "ok", or what PRAGMA integrity_check found; set only by
	// knowledgebase cache verify.
	Integrity string `json:"integrity,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var cacheInfoKeys = []string{
	"kind", "schema_version", "path", "server_url", "schema", "cursor",
	"last_sync", "search", "types", "keys", "entries", "deleted", "revisions",
	"pending_changes", "integrity",
}

func (c CacheInfo) MarshalJSON() ([]byte, error) {
	type alias CacheInfo
	return marshalRecord(alias(c), c.Extra)
}

func (c *CacheInfo) UnmarshalJSON(data []byte) error {
	type alias CacheInfo
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, cacheInfoKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*c = CacheInfo(a)
	return nil
}

// Render is one `knowledgebase render --json` record: a rendered document, not a path.
type Render struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	EntryID       string `json:"entry_id"`
	Format        string `json:"format"`
	Content       string `json:"content"`

	Extra map[string]json.RawMessage `json:"-"`
}

var renderKeys = []string{"kind", "schema_version", "entry_id", "format", "content"}

func (r Render) MarshalJSON() ([]byte, error) {
	type alias Render
	return marshalRecord(alias(r), r.Extra)
}

func (r *Render) UnmarshalJSON(data []byte) error {
	type alias Render
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, renderKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*r = Render(a)
	return nil
}

// CheckInput is the change.json manifest a checker receives. The author is a
// display string here, not the change record's author object.
type CheckInput struct {
	Kind          string           `json:"kind"`
	SchemaVersion int              `json:"schema_version"`
	Change        CheckInputChange `json:"change"`
	Types         []Type           `json:"types"`
	Entries       []Entry          `json:"entries"`
	Removed       []Entry          `json:"removed"`

	Extra map[string]json.RawMessage `json:"-"`
}

// CheckInputChange identifies the change being checked.
type CheckInputChange struct {
	ID      string `json:"id"`
	Message string `json:"message"`
	Author  string `json:"author"`

	Extra map[string]json.RawMessage `json:"-"`
}

var checkInputChangeKeys = []string{"id", "message", "author"}

func (c CheckInputChange) MarshalJSON() ([]byte, error) {
	type alias CheckInputChange
	return marshalRecord(alias(c), c.Extra)
}

func (c *CheckInputChange) UnmarshalJSON(data []byte) error {
	type alias CheckInputChange
	var out alias
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	extra, err := extraFrom(data, checkInputChangeKeys)
	if err != nil {
		return err
	}
	out.Extra = extra
	*c = CheckInputChange(out)
	return nil
}

var checkInputKeys = []string{
	"kind", "schema_version", "change", "types", "entries", "removed",
}

func (c CheckInput) MarshalJSON() ([]byte, error) {
	if c.Types == nil {
		c.Types = []Type{}
	}
	if c.Entries == nil {
		c.Entries = []Entry{}
	}
	if c.Removed == nil {
		c.Removed = []Entry{}
	}
	type alias CheckInput
	return marshalRecord(alias(c), c.Extra)
}

func (c *CheckInput) UnmarshalJSON(data []byte) error {
	type alias CheckInput
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, checkInputKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*c = CheckInput(a)
	return nil
}
