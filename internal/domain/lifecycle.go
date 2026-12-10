package domain

import (
	"encoding/json"
	"time"
)

// LifecycleSourceName is the service knowledgebase-server asks for lifecycle data.
const LifecycleSourceName = "eol.network"

// LifecycleMatch says how a lifecycle record answers its query.
type LifecycleMatch string

const (
	// LifecycleExact: the product ID is the query, apart from case,
	// separators and a leading vendor name.
	LifecycleExact LifecycleMatch = "exact"
	// LifecycleSimilar: the source's search found the product, but it is not
	// the one named. Its dates may not be the queried product's dates.
	LifecycleSimilar LifecycleMatch = "similar"
)

// Lifecycle statuses knowledgebase derives from a record's dates. A record without a
// date that has passed keeps the status its source gives, such as supported,
// legacy or discontinued.
const (
	LifecycleEndOfLife = "end_of_life"
	LifecycleEndOfSale = "end_of_sale"
	LifecycleSupported = "supported"
	LifecycleUnknown   = "unknown"
)

// Lifecycle is what the lifecycle source says about one hardware product: the
// dates its vendor published for the end of its sale and support. It is
// reference data knowledgebase-server looks up and caches, not an entry: it has no
// revision, no review and no place in sync. The vendor's own notice is the
// authority. See docs/lifecycle.md.
type Lifecycle struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	// Query is the text that was asked for, and Match how this product
	// answers it.
	Query string         `json:"query"`
	Match LifecycleMatch `json:"match"`
	// Vendor is the source's short name for the vendor, such as paloalto.
	Vendor      string   `json:"vendor"`
	VendorName  string   `json:"vendor_name,omitempty"`
	ProductID   string   `json:"product_id"`
	Name        string   `json:"name,omitempty"`
	ProductType string   `json:"product_type,omitempty"`
	Series      []string `json:"series,omitempty"`
	Status      string   `json:"status"`
	// The milestones are dates, YYYY-MM-DD; one the source lacks is absent.
	Announced                string `json:"announced,omitempty"`
	EndOfSale                string `json:"end_of_sale,omitempty"`
	EndOfSoftwareMaintenance string `json:"end_of_software_maintenance,omitempty"`
	EndOfSecuritySupport     string `json:"end_of_security_support,omitempty"`
	EndOfSupport             string `json:"end_of_support,omitempty"`
	// Replacement is the vendor's suggestion, as text.
	Replacement string          `json:"replacement,omitempty"`
	Notes       string          `json:"notes,omitempty"`
	Source      LifecycleSource `json:"source"`
	// FetchedAt is when knowledgebase-server asked the source.
	FetchedAt string `json:"fetched_at"`
	// Stale marks a cached record past its age because the source could not
	// be asked again.
	Stale bool `json:"stale,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

// LifecycleSource says where a lifecycle record comes from: the source's page
// for the product, which links to the vendor's notice, and that notice.
type LifecycleSource struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	// Document and Title are the vendor notice's ID and title.
	Document string `json:"document,omitempty"`
	Title    string `json:"title,omitempty"`
	// CollectedAt is when the source read the notice.
	CollectedAt string `json:"collected_at,omitempty"`
}

var lifecycleKeys = []string{
	"kind", "schema_version", "query", "match", "vendor", "vendor_name",
	"product_id", "name", "product_type", "series", "status", "announced",
	"end_of_sale", "end_of_software_maintenance", "end_of_security_support",
	"end_of_support", "replacement", "notes", "source", "fetched_at", "stale",
}

func (l Lifecycle) MarshalJSON() ([]byte, error) {
	type alias Lifecycle
	return marshalRecord(alias(l), l.Extra)
}

func (l *Lifecycle) UnmarshalJSON(data []byte) error {
	type alias Lifecycle
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, lifecycleKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*l = Lifecycle(a)
	return nil
}

// StatusOn is the record's status on now's UTC date. A date that has passed
// decides it, so a cached record never claims support that has since ended.
// The last date of support is itself a supported day, and the last day of
// sale a day of sale.
func (l *Lifecycle) StatusOn(now time.Time) string {
	today := now.UTC().Format(time.DateOnly)
	switch {
	case l.EndOfSupport != "" && l.EndOfSupport < today:
		return LifecycleEndOfLife
	case l.EndOfSale != "" && l.EndOfSale < today:
		return LifecycleEndOfSale
	case l.Status == "":
		return LifecycleUnknown
	}
	return l.Status
}
