package lifecycle

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// MaxQueryChars bounds a query. The longest product IDs are about 60
// characters.
const MaxQueryChars = 100

const maxVendorChars = 40

// Query is a checked question for the lifecycle source.
type Query struct {
	// Text is a product ID or model, with its white space collapsed.
	Text string
	// Vendor limits the answer to one vendor, by the source's short name;
	// empty asks about every vendor.
	Vendor string
}

// key is what the cache knows the query as. The source ignores case but not
// punctuation, so neither does the cache.
func (q Query) key() string { return strings.ToLower(q.Text) }

// InputError is a query that is not asked, because of what it says.
type InputError struct{ Message string }

func (e *InputError) Error() string { return e.Message }

func inputf(format string, args ...any) error {
	return &InputError{Message: fmt.Sprintf(format, args...)}
}

// ParseQuery checks a query before anything leaves the server. A vendor may be
// given by name: the source's short names are the letters and digits of it, so
// "Palo Alto" is paloalto.
func ParseQuery(text, vendor string) (Query, error) {
	if !utf8.ValidString(text) || !utf8.ValidString(vendor) {
		return Query{}, inputf("the query is not valid UTF-8")
	}
	q := Query{Text: strings.Join(strings.Fields(text), " ")}
	known := 0
	for _, r := range q.Text {
		if !unicode.IsPrint(r) {
			return Query{}, inputf("the query has a control character")
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			known++
		}
	}
	if known < 2 {
		return Query{}, inputf("a lifecycle query is a product ID or model with at least two letters or digits")
	}
	if utf8.RuneCountInString(q.Text) > MaxQueryChars {
		return Query{}, inputf("a lifecycle query has at most %d characters", MaxQueryChars)
	}
	for _, word := range strings.Fields(q.Text) {
		if isAddress(word) {
			return Query{}, inputf("the query holds an address or a host name, which knowledgebase does not send to %s; ask for a product ID or model", sourceName)
		}
	}
	if strings.TrimSpace(vendor) != "" {
		q.Vendor = strings.Map(func(r rune) rune {
			if r = unicode.ToLower(r); (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				return r
			}
			return -1
		}, vendor)
		if q.Vendor == "" || len(q.Vendor) > maxVendorChars {
			return Query{}, inputf("the vendor is a name such as cisco or paloalto")
		}
	}
	return q, nil
}

// hostName matches a name of three labels or more that ends in letters, or of
// two that ends in a common suffix. GL.iNet is a vendor and 2.5IN a size.
var hostName = regexp.MustCompile(`(?i)^[a-z0-9_-]+\.(?:[a-z0-9_-]+\.)+[a-z]{2,}\.?$|` +
	`^[a-z0-9_-]+\.(?:com|net|org|io|gov|edu|mil|local|localdomain|lan|corp|internal|intranet|home|test)\.?$`)

// isAddress recognises a word that names a machine rather than a model: an IP
// or MAC address, a URL, an email address or a host name. It guards against
// piping the wrong column of an inventory to a third party. It is best effort;
// it cannot know a serial number from a product ID.
func isAddress(word string) bool {
	if strings.Contains(word, "@") || strings.Contains(word, "://") {
		return true
	}
	if _, err := netip.ParseAddr(word); err == nil {
		return true
	}
	if _, err := netip.ParsePrefix(word); err == nil {
		return true
	}
	if _, err := netip.ParseAddrPort(word); err == nil {
		return true
	}
	if _, err := net.ParseMAC(word); err == nil {
		return true
	}
	return hostName.MatchString(word)
}

// exact picks the records of the product the query names, or none. Where
// several IDs fit, the nearest wins: ASA5505-FIPS-KIT is not also its spare,
// ASA5505-FIPS-KIT=.
func exact(query string, records []domain.Lifecycle) []domain.Lifecycle {
	best := 0
	var out []domain.Lifecycle
	for _, rec := range records {
		n := closeness(query, rec)
		if n == 0 || n < best {
			continue
		}
		if n > best {
			best, out = n, nil
		}
		out = append(out, rec)
	}
	return out
}

// closeness is how nearly the query names a record's product, with or without
// the vendor's name before it; 0 is not at all.
func closeness(query string, rec domain.Lifecycle) int {
	return max(sameProduct(query, rec.ProductID),
		sameProduct(withoutVendor(query, rec.VendorName), rec.ProductID),
		sameProduct(withoutVendor(query, rec.Vendor), rec.ProductID))
}

// sameProduct compares two product IDs: 3 for the same but for case, 2 when a
// trailing = (a spare part's mark) differs too, 1 when separators do, as in
// "FortiGate 60E" and FortiGate-60E, and 0 for different products. Any other
// character counts: WS-C2960X-48FPDL++ is not WS-C2960X-48FPD-L.
func sameProduct(query, id string) int {
	query, id = strings.ToLower(query), strings.ToLower(id)
	if query == "" || id == "" {
		return 0
	}
	if query == id {
		return 3
	}
	query, id = strings.TrimSuffix(query, "="), strings.TrimSuffix(id, "=")
	if query == id {
		return 2
	}
	if squash := separators.Replace(query); squash != "" && squash == separators.Replace(id) {
		return 1
	}
	return 0
}

var separators = strings.NewReplacer(" ", "", "-", "", "_", "", "/", "")

// withoutVendor is the query less a leading vendor name, or empty when it does
// not start with one.
func withoutVendor(query, vendor string) string {
	n := len(vendor)
	if n == 0 || len(query) <= n || query[n] != ' ' || !strings.EqualFold(query[:n], vendor) {
		return ""
	}
	return query[n+1:]
}
