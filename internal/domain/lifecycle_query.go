package domain

import "encoding/json"

// LifecycleQuery is an opt-in pipeline input. ID is local to the client and
// must never be included in an API request or a shared cache.
type LifecycleQuery struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	ID            string `json:"id"`
	Type          string `json:"type"`
	Model         string `json:"model,omitempty"`
	Product       string `json:"product,omitempty"`
	CPE           string `json:"cpe,omitempty"`
	Version       string `json:"version,omitempty"`
}

type LifecycleProduct struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// LifecycleRelease preserves the source's member names and JSON nulls. An
// absent evidence member is different from a present member whose value is
// null or false.
type LifecycleRelease struct {
	ID              string                     `json:"id"`
	Label           string                     `json:"label"`
	SuppliedVersion string                     `json:"supplied_version"`
	Evidence        map[string]json.RawMessage `json:"evidence"`
}

type LifecycleCandidate struct {
	Product  *LifecycleProduct `json:"product,omitempty"`
	Release  string            `json:"release,omitempty"`
	Label    string            `json:"label,omitempty"`
	Hardware *Lifecycle        `json:"hardware,omitempty"`
}

type LifecycleProvenance struct {
	Name        string `json:"name"`
	URL         string `json:"url,omitempty"`
	GeneratedAt string `json:"generated_at,omitempty"`
	FetchedAt   string `json:"fetched_at"`
	Stale       bool   `json:"stale"`
}

// LifecycleLookup is the ID-free server answer. Candidates do not carry
// software lifecycle evidence; they are not claims about the queried asset.
type LifecycleLookup struct {
	Outcome    string                     `json:"outcome"`
	Match      map[string]string          `json:"match,omitempty"`
	Product    *LifecycleProduct          `json:"product,omitempty"`
	Release    *LifecycleRelease          `json:"release,omitempty"`
	Labels     map[string]json.RawMessage `json:"labels,omitempty"`
	Hardware   *Lifecycle                 `json:"hardware,omitempty"`
	Candidates []LifecycleCandidate       `json:"candidates,omitempty"`
	Source     *LifecycleProvenance       `json:"source,omitempty"`
}

type LifecycleAnswer struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	// Null is used only when a malformed input has no recoverable unique ID.
	ID *string `json:"id"`
	LifecycleLookup
}
