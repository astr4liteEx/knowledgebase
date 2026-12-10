// Package api holds the JSON request and response shapes shared by the
// server and, from step 09, the client. The CLI record types stay in
// internal/domain; these are the HTTP DTOs. See .design/09-api.md.
package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// Version is the API version, the v1 in /api/v1. A breaking change needs a
// new path and a new version.
const Version = 1

// CapabilityDefinitionTombstones advertises sequenced type and key deletes
// in sync responses.
const CapabilityDefinitionTombstones = "sync-definition-tombstones"

// Error codes used in the envelope. They are public API contract.
const (
	CodeInput       = "input"
	CodeUsage       = "usage"
	CodeAuth        = "auth"
	CodePermission  = "permission"
	CodeForce       = "force"
	CodeExists      = "exists"
	CodeRev         = "rev"
	CodeSlug        = "slug"
	CodeID          = "id"
	CodeLimit       = "limit"
	CodeSchema      = "schema"
	CodeLink        = "link"
	CodeKey         = "key"
	CodeRate        = "rate"
	CodeServer      = "server"
	CodeUnavailable = "unavailable"
	// CodeBusy means the operation waits on one already running, such as a
	// second backup while one is in progress.
	CodeBusy = "busy"
)

// ErrorBody is the error member of a non-2xx response.
type ErrorBody struct {
	Code      string           `json:"code"`
	Message   string           `json:"message"`
	RequestID string           `json:"request_id,omitempty"`
	Problems  []domain.Problem `json:"problems,omitempty"`
}

// ErrorResponse is the complete non-2xx body.
type ErrorResponse struct {
	Error ErrorBody `json:"error"`
}

// MeResponse describes the authenticated token.
type MeResponse struct {
	Name        string   `json:"name"`
	Role        string   `json:"role"`
	Scopes      []string `json:"scopes"`
	AccountID   string   `json:"account_id,omitempty"`
	AccountName string   `json:"account_name,omitempty"`
}

// EntriesResponse is one page of entry records.
type EntriesResponse struct {
	Entries []domain.Entry `json:"entries"`
	Next    *string        `json:"next"`
	Total   int            `json:"total"`
}

// EntryResponse is one entry record, with incoming links added for cleanup.
type EntryResponse struct {
	Entry    domain.Entry
	Incoming []domain.LinkRef
}

func (e EntryResponse) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(e.Entry)
	if err != nil {
		return nil, err
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	if len(e.Incoming) > 0 {
		incoming, err := json.Marshal(e.Incoming)
		if err != nil {
			return nil, err
		}
		object["incoming"] = incoming
	}
	return json.Marshal(object)
}

func (e *EntryResponse) UnmarshalJSON(data []byte) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return err
	}
	if raw, ok := object["incoming"]; ok {
		if err := json.Unmarshal(raw, &e.Incoming); err != nil {
			return err
		}
		delete(object, "incoming")
	}
	raw, err := json.Marshal(object)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, &e.Entry)
}

// HistoryResponse is the revisions endpoint.
type HistoryResponse struct {
	Revisions []domain.Revision `json:"revisions"`
}

// TagCount is one tag and its published entry count.
type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// TagsResponse is the tag list.
type TagsResponse struct {
	Tags []TagCount `json:"tags"`
}

// LookupRequest is the batch key lookup body.
type LookupRequest struct {
	Key    string   `json:"key"`
	Type   string   `json:"type,omitempty"`
	Values []string `json:"values"`
}

// LookupMatch is one requested value and the entries carrying it.
type LookupMatch struct {
	Value   string         `json:"value"`
	Entries []domain.Entry `json:"entries"`
}

// LookupResponse is the batch lookup result.
type LookupResponse struct {
	Matches []LookupMatch `json:"matches"`
}

// LifecycleResponse is the answer to one lifecycle query: the product named,
// or up to 50 similar ones. No records means the source has none, not that
// the product is supported.
type LifecycleResponse struct {
	Records []domain.Lifecycle `json:"records"`
	// Total is how many products match at the source.
	Total     int    `json:"total"`
	FetchedAt string `json:"fetched_at"`
	Stale     bool   `json:"stale,omitempty"`
}

// SyncType is a type record flattened with its sync sequence.
type SyncType struct {
	Record     *domain.Type
	UpdatedSeq int64
}

// SyncKey is a key record flattened with its sync sequence.
type SyncKey struct {
	Record     *domain.KeyDef
	UpdatedSeq int64
}

// SyncEntry is an entry record flattened with its sync sequence.
type SyncEntry struct {
	Record     *domain.Entry
	UpdatedSeq int64
}

// DeletedEntry is a tombstone in a sync batch.
type DeletedEntry struct {
	ID  string `json:"id"`
	Seq int64  `json:"seq"`
}

// DeletedDefinition is a deleted type or key definition in a sync batch.
type DeletedDefinition struct {
	Name string `json:"name"`
	Seq  int64  `json:"seq"`
}

// SyncResponse is one sync batch.
type SyncResponse struct {
	Cursor       int64               `json:"cursor"`
	More         bool                `json:"more"`
	Types        []SyncType          `json:"types"`
	Keys         []SyncKey           `json:"keys"`
	Entries      []SyncEntry         `json:"entries"`
	Deleted      []DeletedEntry      `json:"deleted"`
	DeletedTypes []DeletedDefinition `json:"deleted_types,omitempty"`
	DeletedKeys  []DeletedDefinition `json:"deleted_keys,omitempty"`
}

func (s SyncType) MarshalJSON() ([]byte, error) {
	return marshalWithSeq(s.Record, s.UpdatedSeq)
}

func (s *SyncType) UnmarshalJSON(data []byte) error {
	seq, raw, err := splitSeq(data)
	if err != nil {
		return err
	}
	var record domain.Type
	if err := json.Unmarshal(raw, &record); err != nil {
		return err
	}
	s.Record = &record
	s.UpdatedSeq = seq
	return nil
}

func (s SyncKey) MarshalJSON() ([]byte, error) {
	return marshalWithSeq(s.Record, s.UpdatedSeq)
}

func (s *SyncKey) UnmarshalJSON(data []byte) error {
	seq, raw, err := splitSeq(data)
	if err != nil {
		return err
	}
	var record domain.KeyDef
	if err := json.Unmarshal(raw, &record); err != nil {
		return err
	}
	s.Record = &record
	s.UpdatedSeq = seq
	return nil
}

func (s SyncEntry) MarshalJSON() ([]byte, error) {
	return marshalWithSeq(s.Record, s.UpdatedSeq)
}

func (s *SyncEntry) UnmarshalJSON(data []byte) error {
	seq, raw, err := splitSeq(data)
	if err != nil {
		return err
	}
	var record domain.Entry
	if err := json.Unmarshal(raw, &record); err != nil {
		return err
	}
	s.Record = &record
	s.UpdatedSeq = seq
	return nil
}

func marshalWithSeq(record any, seq int64) ([]byte, error) {
	if record == nil {
		return nil, fmt.Errorf("sync record is null")
	}
	data, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	seqJSON, _ := json.Marshal(seq)
	object["updated_seq"] = seqJSON
	return json.Marshal(object)
}

func splitSeq(data []byte) (int64, []byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return 0, nil, err
	}
	var seq int64
	if raw, ok := object["updated_seq"]; ok {
		if err := json.Unmarshal(raw, &seq); err != nil {
			return 0, nil, err
		}
		delete(object, "updated_seq")
	}
	raw, err := json.Marshal(object)
	return seq, raw, err
}

// TokenView is the public view of a token.
type TokenView struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Role       string   `json:"role"`
	Scopes     []string `json:"scopes"`
	Prefix     string   `json:"prefix"`
	AccountID  string   `json:"account_id,omitempty"`
	CreatedAt  string   `json:"created_at"`
	LastUsedAt string   `json:"last_used_at,omitempty"`
	Disabled   bool     `json:"disabled"`
	RevokedAt  string   `json:"revoked_at,omitempty"`
}

// TokenCreateRequest creates a token.
type TokenCreateRequest struct {
	Name   string   `json:"name"`
	Role   string   `json:"role"`
	Scopes []string `json:"scopes,omitempty"`
}

// TokenCreateResponse returns the plaintext once and the stored view.
type TokenCreateResponse struct {
	Token string    `json:"token"`
	Meta  TokenView `json:"meta"`
}

// TokensResponse lists tokens.
type TokensResponse struct {
	Tokens []TokenView `json:"tokens"`
}

// TypeWriteRequest is a type create or replace body. BaseRev is empty on
// create and required on update.
type TypeWriteRequest struct {
	BaseRev string      `json:"base_rev,omitempty"`
	Type    domain.Type `json:"type"`
}

// KeyWriteRequest is a key create or replace body.
type KeyWriteRequest struct {
	BaseRev string        `json:"base_rev,omitempty"`
	Key     domain.KeyDef `json:"key"`
}

// TypesResponse lists type definitions.
type TypesResponse struct {
	Types []domain.Type `json:"types"`
}

// KeysResponse lists key definitions.
type KeysResponse struct {
	Keys []domain.KeyDef `json:"keys"`
}

// LogResponse lists changelog rows.
type LogResponse struct {
	Entries []domain.LogEntry `json:"entries"`
}

// SettingItem is one effective setting and the layer that set it: default,
// file, env, flag, database or fixed. Application settings are editable and
// stored in the database; process settings are read-only and need a restart.
type SettingItem struct {
	Key         string `json:"key"`
	Value       string `json:"value"`
	Default     string `json:"default,omitempty"`
	Source      string `json:"source"`
	Scope       string `json:"scope"`
	Kind        string `json:"kind"`
	Group       string `json:"group"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Editable    bool   `json:"editable"`
	Restart     bool   `json:"restart,omitempty"`
}

// SettingsResponse is every effective setting: the values by key, and the
// items with their sources.
type SettingsResponse struct {
	Settings map[string]string `json:"settings"`
	Items    []SettingItem     `json:"items"`
}

// SettingsWriteRequest updates application settings in one transaction. A
// null value deletes the database value, so the setting falls back to the
// configuration file or its default.
type SettingsWriteRequest struct {
	Settings map[string]*string `json:"settings"`
}

// BackupView is one backup file.
type BackupView struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Time       string `json:"time"`
	Bytes      int64  `json:"bytes"`
	SHA256     string `json:"sha256,omitempty"`
	FromSchema int    `json:"from_schema,omitempty"`
	ToSchema   int    `json:"to_schema,omitempty"`
}

// BackupRunView is the result of one backup attempt.
type BackupRunView struct {
	Trigger    string   `json:"trigger"`
	Status     string   `json:"status"`
	Name       string   `json:"name,omitempty"`
	Bytes      int64    `json:"bytes,omitempty"`
	SHA256     string   `json:"sha256,omitempty"`
	Error      string   `json:"error,omitempty"`
	Pruned     []string `json:"pruned,omitempty"`
	Hook       string   `json:"hook,omitempty"`
	HookOutput string   `json:"hook_output,omitempty"`
	HookError  string   `json:"hook_error,omitempty"`
	StartedAt  string   `json:"started_at"`
	FinishedAt string   `json:"finished_at,omitempty"`
}

// BackupScheduleView is the effective backup schedule.
type BackupScheduleView struct {
	Enabled bool   `json:"enabled"`
	Dir     string `json:"dir"`
	Every   string `json:"every"`
	Keep    int    `json:"keep"`
	OnStart bool   `json:"on_start"`
	After   string `json:"after,omitempty"`
}

// BackupRunningView names the backup in progress.
type BackupRunningView struct {
	Trigger string `json:"trigger"`
	Since   string `json:"since"`
}

// BackupsResponse is the backup schedule, state and files.
type BackupsResponse struct {
	Schedule BackupScheduleView `json:"schedule"`
	Running  *BackupRunningView `json:"running,omitempty"`
	Last     *BackupRunView     `json:"last,omitempty"`
	LastOK   *BackupRunView     `json:"last_ok,omitempty"`
	Next     string             `json:"next,omitempty"`
	Backups  []BackupView       `json:"backups"`
	Warnings []string           `json:"warnings"`
}

// BackupCreateResponse answers a backup request: started in the background,
// or the finished run when the request waited.
type BackupCreateResponse struct {
	Started bool           `json:"started"`
	Run     *BackupRunView `json:"run,omitempty"`
}

// ImportResponse reports an import or a dry run. OK says whether the import
// applied, or would apply.
type ImportResponse struct {
	DryRun         bool                 `json:"dry_run"`
	Applied        bool                 `json:"applied"`
	OK             bool                 `json:"ok"`
	Header         *domain.ExportHeader `json:"header,omitempty"`
	ImportID       string               `json:"import_id,omitempty"`
	TypesCreated   []string             `json:"types_created"`
	TypesUnchanged []string             `json:"types_unchanged"`
	KeysCreated    []string             `json:"keys_created"`
	KeysUnchanged  []string             `json:"keys_unchanged"`
	EntriesCreated int                  `json:"entries_created"`
	ChangeCount    int                  `json:"change_count"`
	Changes        []string             `json:"changes"`
	Problems       []domain.Problem     `json:"problems"`
}

// AuditView is one audit row.
type AuditView struct {
	ID           int64  `json:"id"`
	Time         string `json:"time"`
	ActorID      string `json:"actor_id"`
	ActorName    string `json:"actor_name"`
	CredentialID string `json:"credential_id,omitempty"`
	Action       string `json:"action"`
	Target       string `json:"target"`
	Detail       string `json:"detail"`
	RequestID    string `json:"request_id,omitempty"`
}

// AuditResponse lists audit rows.
type AuditResponse struct {
	Entries []AuditView `json:"entries"`
}

// HealthResponse is the liveness and readiness body.
type HealthResponse struct {
	Status string `json:"status"`
}

// EncodeCursor encodes an offset for the entries next link.
func EncodeCursor(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

// DecodeCursor decodes an opaque entries cursor. An empty cursor is offset 0.
func DecodeCursor(cursor string) (int, error) {
	if cursor == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, fmt.Errorf("invalid cursor")
	}
	n, err := strconv.Atoi(string(raw))
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid cursor")
	}
	return n, nil
}
