package api

import "github.com/astr4liteEx/knowledgebase/internal/domain"

// ChangeOpInput is one submitted op. Add and set carry entry; remove carries
// only entry_id and base_rev.
type ChangeOpInput struct {
	Op      string        `json:"op"`
	EntryID string        `json:"entry_id"`
	BaseRev string        `json:"base_rev,omitempty"`
	Entry   *domain.Entry `json:"entry,omitempty"`
}

// ChangeCreateRequest is the submission body.
type ChangeCreateRequest struct {
	ID      string          `json:"id"`
	Message string          `json:"message"`
	Ops     []ChangeOpInput `json:"ops"`
	// AgentAssisted adds review restrictions. Omission cannot remove a mark
	// already stored on an idempotently retried change.
	AgentAssisted bool `json:"agent_assisted,omitempty"`
}

// ChangesResponse lists changes.
type ChangesResponse struct {
	Changes []domain.Change `json:"changes"`
}

// ChangeDetailResponse is one change with its diff.
type ChangeDetailResponse struct {
	Change   domain.Change `json:"change"`
	Diff     any           `json:"diff,omitempty"`
	TextDiff string        `json:"text_diff,omitempty"`
}

// DecisionRequest is the approve/reject/force body.
type DecisionRequest struct {
	Note   string `json:"note,omitempty"`
	Reason string `json:"reason,omitempty"`
}
