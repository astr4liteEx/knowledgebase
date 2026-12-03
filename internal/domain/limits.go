package domain

// The structural limits in .design/03-domain-model.md. The API and store add
// their own transport limits; these are the domain's last line of defence.
const (
	MaxTitleChars        = 200
	MaxSummaryBytes      = 2 * 1024
	MaxFieldValueBytes   = 256 * 1024
	MaxContentBytes      = 1 * 1024 * 1024
	MaxTags              = 50
	MaxTagChars          = 64
	MaxKeyValues         = 10000
	MaxKeyValueChars     = 200
	MaxLinks             = 500
	MaxTypeBytes         = 256 * 1024
	MaxChangeOps         = 500
	MaxChangeBytes       = 16 * 1024 * 1024
	MaxChangeMessageChar = 2000
	MaxCheckOutputBytes  = 4 * 1024 * 1024
	MaxCheckProblems     = 10000
)
