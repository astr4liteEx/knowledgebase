package lifecycle

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	productIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,99}$`)
	versionPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,99}$`)
	cpePartPattern   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	cpeHasAlnum      = regexp.MustCompile(`[A-Za-z0-9]`)
)

// SoftwareQuery contains only the identifiers sent to knowledgebase-server.
type SoftwareQuery struct {
	Product string
	CPE     string
	Version string
}

type parsedCPE struct {
	key, version string
	qualified    bool
}

// parseCPE supports the common unescaped product bindings in both CPE 2.2
// URI and CPE 2.3 formatted-string form. Unrecognised encodings are refused,
// not widened into a different product.
func parseCPE(value string) (parsedCPE, error) {
	var fields []string
	switch {
	case strings.HasPrefix(strings.ToLower(value), "cpe:2.3:"):
		fields = strings.Split(value[len("cpe:2.3:"):], ":")
		if len(fields) < 3 || len(fields) > 11 {
			return parsedCPE{}, inputf("invalid CPE 2.3 product identifier")
		}
	case strings.HasPrefix(strings.ToLower(value), "cpe:/"):
		fields = strings.Split(value[len("cpe:/"):], ":")
		if len(fields) < 3 || len(fields) > 7 {
			return parsedCPE{}, inputf("invalid CPE 2.2 product identifier")
		}
	default:
		return parsedCPE{}, inputf("CPE must use a CPE 2.2 URI or CPE 2.3 formatted string")
	}
	if (fields[0] != "a" && fields[0] != "o" && fields[0] != "h") ||
		!cpePartPattern.MatchString(fields[1]) || !cpeHasAlnum.MatchString(fields[1]) ||
		!cpePartPattern.MatchString(fields[2]) || !cpeHasAlnum.MatchString(fields[2]) {
		return parsedCPE{}, inputf("CPE must name a specific part, vendor and product without escapes or wildcards")
	}
	if isAddress(fields[1]) || isAddress(fields[2]) {
		return parsedCPE{}, inputf("CPE components cannot contain addresses or host names")
	}
	out := parsedCPE{key: strings.ToLower(strings.Join(fields[:3], ":"))}
	if len(fields) > 3 && fields[3] != "" && fields[3] != "*" {
		if !versionPattern.MatchString(fields[3]) || fields[3] == "-" {
			return parsedCPE{}, inputf("CPE version is not a supported literal")
		}
		if isAddress(fields[3]) {
			return parsedCPE{}, inputf("CPE version cannot be an address or host name")
		}
		out.version = fields[3]
	}
	for _, field := range fields[min(len(fields), 4):] {
		if field != "" && field != "*" {
			if field != "-" && !cpePartPattern.MatchString(field) {
				return parsedCPE{}, inputf("CPE qualifiers must be unescaped literals")
			}
			if isAddress(field) {
				return parsedCPE{}, inputf("CPE qualifiers cannot contain addresses or host names")
			}
			// Edition, update, language and other constraints cannot be
			// discarded when the source maps only a generic product.
			out.qualified = true
		}
	}
	return out, nil
}

// parseProduct accepts a canonical endoflife.date product ID or a local
// product alias. Both are checked before they leave the server: aliases can
// hold spaces and capitals, but never an address or host name.
func parseProduct(value string) (string, error) {
	if !utf8.ValidString(value) {
		return "", inputf("software product is not valid UTF-8")
	}
	product := strings.Join(strings.Fields(value), " ")
	known := 0
	for _, r := range product {
		if !unicode.IsPrint(r) {
			return "", inputf("software product has a control character")
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			known++
		}
	}
	if utf8.RuneCountInString(product) > MaxQueryChars || (known < 2 && !productIDPattern.MatchString(product)) {
		return "", inputf("software product must be a product ID or alias with two letters or digits and at most %d characters", MaxQueryChars)
	}
	for _, word := range strings.Fields(product) {
		if isAddress(word) {
			return "", inputf("software product cannot contain an address or host name")
		}
	}
	return product, nil
}

// ParseSoftwareQuery checks identifiers before any request. It rejects
// conflicting embedded and separate versions instead of choosing one.
func ParseSoftwareQuery(product, cpe, version string) (SoftwareQuery, error) {
	if (product == "") == (cpe == "") {
		return SoftwareQuery{}, inputf("supply exactly one software product ID or CPE")
	}
	if !versionPattern.MatchString(version) {
		return SoftwareQuery{}, inputf("software version must be a literal of at most 100 letters, digits or ._+-")
	}
	if isAddress(version) {
		return SoftwareQuery{}, inputf("software version cannot be an address or host name")
	}
	if product != "" {
		normalized, err := parseProduct(product)
		if err != nil {
			return SoftwareQuery{}, err
		}
		product = normalized
	}
	if cpe != "" {
		if len(cpe) > 512 {
			return SoftwareQuery{}, inputf("CPE is too long")
		}
		parsed, err := parseCPE(cpe)
		if err != nil {
			return SoftwareQuery{}, err
		}
		if parsed.version != "" && !strings.EqualFold(parsed.version, version) {
			return SoftwareQuery{}, inputf("CPE version conflicts with the separately supplied version")
		}
	}
	return SoftwareQuery{Product: product, CPE: cpe, Version: version}, nil
}
