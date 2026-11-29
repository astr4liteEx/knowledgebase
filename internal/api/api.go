// Package api holds the JSON request and response shapes shared by the
// server and, from step 09, the client. The CLI record types stay in
// internal/domain; these are the HTTP DTOs. See .design/09-api.md.
package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/astr4liteEx/kb/internal/domain"
)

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
	Name   string   `json:"name"`
	Role   string   `json:"role"`
	Scopes []string `json:"scopes"`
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

// SyncResponse is one sync batch.
type SyncResponse struct {
	Cursor  int64          `json:"cursor"`
	More    bool           `json:"more"`
	Types   []SyncType     `json:"types"`
	Keys    []SyncKey      `json:"keys"`
	Entries []SyncEntry    `json:"entries"`
	Deleted []DeletedEntry `json:"deleted"`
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

// SettingsResponse is the application settings map.
type SettingsResponse struct {
	Settings map[string]string `json:"settings"`
}

// SettingsWriteRequest updates settings.
type SettingsWriteRequest struct {
	Settings map[string]string `json:"settings"`
}

// AuditView is one audit row.
type AuditView struct {
	ID        int64  `json:"id"`
	Time      string `json:"time"`
	ActorID   string `json:"actor_id"`
	ActorName string `json:"actor_name"`
	Action    string `json:"action"`
	Target    string `json:"target"`
	Detail    string `json:"detail"`
	RequestID string `json:"request_id,omitempty"`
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
