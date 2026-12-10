// Package version holds the build version. The release script stamps Value
// with -X, and every other package reads it through Get.
package version

// Value is the version reported by knowledgebase and knowledgebase-server. A release build sets it
// to the tag without its v with
// -ldflags "-X github.com/astr4liteEx/knowledgebase/internal/version.Value=0.1.0"; a
// development build leaves the default.
var Value = "0.0.0-dev"

// Get returns the build version.
func Get() string { return Value }
