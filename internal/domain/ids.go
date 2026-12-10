package domain

import (
	"crypto/rand"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

// The lower-case Crockford base32 alphabet used by ULIDs. It omits i, l, o
// and u so the identifiers are unambiguous when read aloud.
const ulidAlphabet = "0123456789abcdefghjkmnpqrstvwxyz"

const (
	// EntryIDPrefix and ChangeIDPrefix are the only prefixes knowledgebase generates.
	EntryIDPrefix  = "kb_"
	ChangeIDPrefix = "chg_"

	ulidLength    = 26
	maxULIDMillis = int64(1)<<48 - 1
)

var (
	entryIDPattern  = regexp.MustCompile(`^kb_[0-9a-hjkmnp-tv-z]{26}$`)
	changeIDPattern = regexp.MustCompile(`^chg_[0-9a-hjkmnp-tv-z]{26}$`)
	slugPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)
	tagPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
)

var ulidValues = func() [256]int8 {
	var table [256]int8
	for i := range table {
		table[i] = -1
	}
	for i := 0; i < len(ulidAlphabet); i++ {
		table[ulidAlphabet[i]] = int8(i)
	}
	return table
}()

var big31 = big.NewInt(31)

// NewEntryID returns a client-generated kb_<ulid> entry ID.
func NewEntryID() (string, error) {
	return newPrefixedID(EntryIDPrefix, time.Now().UTC(), rand.Reader)
}

// NewChangeID returns a client-generated chg_<ulid> change ID.
func NewChangeID() (string, error) {
	return newPrefixedID(ChangeIDPrefix, time.Now().UTC(), rand.Reader)
}

// NewEntryIDAt is NewEntryID with a fixed clock and entropy source, for
// deterministic tests.
func NewEntryIDAt(now time.Time, entropy io.Reader) (string, error) {
	return newPrefixedID(EntryIDPrefix, now, entropy)
}

// NewChangeIDAt is NewChangeID with a fixed clock and entropy source.
func NewChangeIDAt(now time.Time, entropy io.Reader) (string, error) {
	return newPrefixedID(ChangeIDPrefix, now, entropy)
}

func newPrefixedID(prefix string, now time.Time, entropy io.Reader) (string, error) {
	ms := now.UnixMilli()
	if ms < 0 || ms > maxULIDMillis {
		return "", fmt.Errorf("time %s is outside the ULID range", now.Format(time.RFC3339))
	}
	var random [10]byte
	if _, err := io.ReadFull(entropy, random[:]); err != nil {
		return "", fmt.Errorf("read ULID entropy: %w", err)
	}
	return prefix + encodeULID(ms, random), nil
}

// NewULID returns a 26-character lower-case ULID for the current time.
func NewULID() (string, error) {
	return NewULIDAt(time.Now().UTC(), rand.Reader)
}

// NewULIDAt returns a ULID for now, reading 80 bits of entropy from entropy.
func NewULIDAt(now time.Time, entropy io.Reader) (string, error) {
	id, err := newPrefixedID("", now, entropy)
	if err != nil {
		return "", err
	}
	return id, nil
}

func encodeULID(ms int64, entropy [10]byte) string {
	var n big.Int
	n.SetInt64(ms)
	n.Lsh(&n, 80)
	var e big.Int
	e.SetBytes(entropy[:])
	n.Or(&n, &e)

	var out [26]byte
	var digit big.Int
	for i := ulidLength - 1; i >= 0; i-- {
		digit.And(&n, big31)
		out[i] = ulidAlphabet[digit.Int64()]
		n.Rsh(&n, 5)
	}
	return string(out[:])
}

// DecodeULID returns the millisecond timestamp and 80 bits of entropy in s.
// It refuses a length, alphabet or timestamp outside the ULID range.
func DecodeULID(s string) (time.Time, [10]byte, error) {
	var entropy [10]byte
	if len(s) != ulidLength {
		return time.Time{}, entropy, fmt.Errorf("ULID must be %d characters", ulidLength)
	}
	var n big.Int
	for i := 0; i < len(s); i++ {
		v := ulidValues[s[i]]
		if v < 0 {
			return time.Time{}, entropy, fmt.Errorf("ULID has invalid character %q", s[i])
		}
		n.Lsh(&n, 5)
		n.Or(&n, big.NewInt(int64(v)))
	}
	if n.BitLen() > 128 {
		return time.Time{}, entropy, fmt.Errorf("ULID exceeds 128 bits")
	}
	b := n.Bytes()
	if len(b) > len(entropy) {
		b = b[len(b)-len(entropy):]
	}
	copy(entropy[len(entropy)-len(b):], b)
	var msBig big.Int
	msBig.Rsh(&n, 80)
	return time.UnixMilli(msBig.Int64()).UTC(), entropy, nil
}

// IsULID reports whether s is a valid lower-case ULID.
func IsULID(s string) bool {
	_, _, err := DecodeULID(s)
	return err == nil
}

// IsEntryID reports whether s matches ADR 0010's entry ID format.
func IsEntryID(s string) bool {
	return entryIDPattern.MatchString(s) && IsULID(strings.TrimPrefix(s, EntryIDPrefix))
}

// IsChangeID reports whether s matches ADR 0010's change ID format.
func IsChangeID(s string) bool {
	return changeIDPattern.MatchString(s) && IsULID(strings.TrimPrefix(s, ChangeIDPrefix))
}

// IsSlug reports whether s is a lower-case entry, type or relation name.
// ADR 0010 makes slugs global and immutable; the format is 2-64 characters.
func IsSlug(s string) bool { return slugPattern.MatchString(s) }

// Slugify derives a lower-case ASCII slug from a title. It lower-cases ASCII
// letters, keeps digits, turns every run of other characters into one hyphen,
// trims hyphens and truncates to 64 characters. A title with no usable ASCII
// characters gives an empty string; the caller must ask for a slug.
func Slugify(title string) string {
	var b strings.Builder
	lastHyphen := false
	for _, r := range title {
		switch {
		case r >= 'A' && r <= 'Z':
			b.WriteByte(byte(r + ('a' - 'A')))
			lastHyphen = false
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastHyphen = false
		default:
			if b.Len() > 0 && !lastHyphen {
				b.WriteByte('-')
				lastHyphen = true
			}
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 64 {
		s = strings.TrimRight(s[:64], "-")
	}
	return s
}

// IsTag reports whether tag is a normalised, lower-case entry label.
func IsTag(tag string) bool { return tagPattern.MatchString(tag) }

// NormalizeTag applies the server-side tag rules from the glossary: trim,
// lower-case, collapse spaces to hyphens. It does not remove other
// punctuation; validation reports a tag that is still not a valid label.
func NormalizeTag(tag string) string {
	tag = strings.ToLower(strings.TrimSpace(tag))
	var b strings.Builder
	lastHyphen := false
	for _, r := range tag {
		if unicode.IsSpace(r) {
			if b.Len() > 0 && !lastHyphen {
				b.WriteByte('-')
				lastHyphen = true
			}
			continue
		}
		b.WriteRune(r)
		lastHyphen = false
	}
	return b.String()
}

// NormalizeTags normalises, de-duplicates and sorts tags. Empty results are
// dropped; a tag that normalises to empty is not a useful label.
func NormalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(tags))
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		tag = NormalizeTag(tag)
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
	}
	sort.Strings(out)
	return out
}
