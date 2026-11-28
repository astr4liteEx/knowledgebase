package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// NormalizeMode is how a key value is normalised before storage and matching.
type NormalizeMode string

const (
	NormalizeTrim  NormalizeMode = "trim"
	NormalizeLower NormalizeMode = "lower"
	NormalizeUpper NormalizeMode = "upper"
	NormalizeNone  NormalizeMode = "none"
)

var (
	keyNamePattern  = regexp.MustCompile(`^[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)*$`)
	keyInputPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*$`)
)

// KeyDef is the server-wide definition of an external identifier. See
// .design/06-correlation-and-matching.md.
type KeyDef struct {
	Kind          string        `json:"kind"`
	SchemaVersion int           `json:"schema_version"`
	Name          string        `json:"name"`
	Title         string        `json:"title,omitempty"`
	Description   string        `json:"description,omitempty"`
	Input         string        `json:"input,omitempty"`
	Normalize     NormalizeMode `json:"normalize,omitempty"`
	Pattern       string        `json:"pattern,omitempty"`
	Rev           string        `json:"rev,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var keyKeys = []string{
	"kind", "schema_version", "name", "title", "description", "input",
	"normalize", "pattern", "rev",
}

// KeyValue is one key name and one normalised value carried by an entry.
// Entries store the values as a map; this pair is used by indexes, lookups and
// problem messages.
type KeyValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

func (k KeyDef) MarshalJSON() ([]byte, error) {
	type alias KeyDef
	return marshalRecord(alias(k), k.Extra)
}

func (k *KeyDef) UnmarshalJSON(data []byte) error {
	type alias KeyDef
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, keyKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*k = KeyDef(a)
	return nil
}

// ValidateKeyDef checks a key definition before an admin writes it. The
// registry's own name uniqueness is checked by the store, which knows the
// other definitions.
func ValidateKeyDef(k *KeyDef) Problems {
	var p Problems
	if k == nil {
		p.Add(RuleSchema, "key definition is null")
		return p
	}
	if k.Kind != KindKey {
		p.AddAt(RuleSchema, k.Name, "", "key kind must be %q, got %q", KindKey, k.Kind)
	}
	if k.SchemaVersion != SchemaVersion {
		p.AddAt(RuleSchema, k.Name, "", "key schema_version must be %d, got %d", SchemaVersion, k.SchemaVersion)
	}
	switch {
	case k.Name == "":
		p.Add(RuleSchema, "key name is required")
	case !keyNamePattern.MatchString(k.Name):
		p.AddAt(RuleKey, k.Name, "", "key name %q is not a dotted lower-case namespace", k.Name)
	case len(k.Name) > 128:
		p.AddAt(RuleLimit, k.Name, "", "key name is longer than 128 characters")
	}
	if utf8.RuneCountInString(k.Title) > 200 {
		p.AddAt(RuleLimit, k.Name, "", "key title is longer than 200 characters")
	}
	if len(k.Description) > 2*1024 {
		p.AddAt(RuleLimit, k.Name, "", "key description is larger than 2 KiB")
	}
	if k.Input != "" && !keyInputPattern.MatchString(k.Input) {
		p.AddAt(RuleKey, k.Name, "", "key input %q is not a dot path", k.Input)
	}
	if k.Normalize != "" && !k.Normalize.Valid() {
		p.AddAt(RuleSchema, k.Name, "", "key normalize %q must be trim, lower, upper or none", k.Normalize)
	}
	if k.Pattern != "" {
		if _, err := regexp.Compile(k.Pattern); err != nil {
			p.AddAt(RuleKey, k.Name, "", "key pattern %q does not compile: %v", k.Pattern, err)
		}
	}
	for _, name := range sortedKeys(k.Extra) {
		if !strings.HasPrefix(name, "x-") {
			p.AddAt(RuleSchema, k.Name, "", "unknown key member %q", name)
		}
	}
	return p
}

// Valid reports whether m is one of the documented normalisation modes.
func (m NormalizeMode) Valid() bool {
	switch m {
	case "", NormalizeTrim, NormalizeLower, NormalizeUpper, NormalizeNone:
		return true
	default:
		return false
	}
}

// NormalizeKeyValue applies the key definition's normalisation. trim, lower
// and upper all trim first; none preserves the value as given. Empty values
// are refused by validation rather than silently stored.
func NormalizeKeyValue(k *KeyDef, value string) string {
	if k == nil {
		return strings.TrimSpace(value)
	}
	mode := k.Normalize
	if mode == "" {
		mode = NormalizeTrim
	}
	switch mode {
	case NormalizeNone:
		return value
	case NormalizeLower:
		return strings.ToLower(strings.TrimSpace(value))
	case NormalizeUpper:
		return strings.ToUpper(strings.TrimSpace(value))
	default:
		return strings.TrimSpace(value)
	}
}

// ValidateKeyValue normalises value and checks it against the key's pattern.
// It returns the normalised value even when it reports a problem, so callers
// can report the offending form.
func ValidateKeyValue(k *KeyDef, value string) (string, Problems) {
	var p Problems
	if k == nil {
		p.Add(RuleKey, "key definition is not registered")
		return value, p
	}
	normal := NormalizeKeyValue(k, value)
	if normal == "" {
		p.AddAt(RuleKey, "", "", "key %q has an empty value", k.Name)
		return normal, p
	}
	if utf8.RuneCountInString(normal) > MaxKeyValueChars {
		p.AddAt(RuleLimit, "", "", "key %q value is longer than %d characters", k.Name, MaxKeyValueChars)
	}
	if k.Pattern != "" {
		re, err := regexp.Compile(k.Pattern)
		if err != nil {
			p.AddAt(RuleKey, "", "", "key %q pattern does not compile: %v", k.Name, err)
			return normal, p
		}
		if !fullMatch(re, normal) {
			p.AddAt(RuleKey, "", "", "key %q value %q does not match %s", k.Name, normal, k.Pattern)
		}
	}
	return normal, p
}

// fullMatch reports whether re matches all of s. Wrapping the pattern with
// \A(?:...)\z would change the meaning of inline flags and anchors, so the
// match span is checked instead.
func fullMatch(re *regexp.Regexp, s string) bool {
	loc := re.FindStringIndex(s)
	return loc != nil && loc[0] == 0 && loc[1] == len(s)
}

// ComputeKeyRev hashes a canonical form of the key definition, excluding the
// revision itself.
func ComputeKeyRev(k *KeyDef) (string, error) {
	if k == nil {
		return "", fmt.Errorf("key definition is null")
	}
	c := *k
	c.Rev = ""
	data, err := c.MarshalJSON()
	if err != nil {
		return "", err
	}
	data, err = canonicalizeJSON(data)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
