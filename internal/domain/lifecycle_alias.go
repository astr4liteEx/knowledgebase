package domain

// Lifecycle alias kinds. A product alias names a canonical endoflife.date
// product ID; a CPE alias names a CPE the dataset knows by another key.
const (
	LifecycleAliasProduct = "product"
	LifecycleAliasCPE     = "cpe"
)

// LifecycleAlias is one local name for a software lifecycle identifier. It
// is reference data for the software dataset, not knowledge-base content: it
// has no revision, is not synced or exported, and losing it only means that
// a scanner name is not recognised.
//
// Alias and Target are stored normalised: product names are lower-case with
// single spaces, and CPE aliases are lower-case CPE URIs or formatted
// strings.
type LifecycleAlias struct {
	Kind   string
	Alias  string
	Target string
}
