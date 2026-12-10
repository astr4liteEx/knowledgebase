package seed

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"go.yaml.in/yaml/v3"
)

// LifecycleAliases returns the seeded local names for software lifecycle
// identifiers, validated and ordered by kind and alias. They are reference
// data for the software dataset, not entries.
func LifecycleAliases() ([]domain.LifecycleAlias, error) {
	data, err := files.ReadFile("lifecycle-aliases.yaml")
	if err != nil {
		return nil, err
	}
	return ParseLifecycleAliases(data)
}

type lifecycleAliasFile struct {
	Products []lifecycleAliasEntry `yaml:"products"`
	CPEs     []lifecycleAliasEntry `yaml:"cpes"`
}

type lifecycleAliasEntry struct {
	Alias   string `yaml:"alias"`
	Product string `yaml:"product,omitempty"`
	CPE     string `yaml:"cpe,omitempty"`
}

var canonicalProductID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,99}$`)

// ParseLifecycleAliases reads the alias data. Unknown members and duplicate
// aliases are refused. Tests use invented data through this entry point; the
// running server only seeds the embedded file.
func ParseLifecycleAliases(data []byte) ([]domain.LifecycleAlias, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var raw lifecycleAliasFile
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("lifecycle aliases: %w", err)
	}
	if err := yamlEOF(dec); err != nil {
		return nil, err
	}
	var out []domain.LifecycleAlias
	seen := map[string]bool{}
	add := func(a domain.LifecycleAlias) error {
		key := a.Kind + "\x00" + a.Alias
		if seen[key] {
			return fmt.Errorf("lifecycle alias %q is defined twice", a.Alias)
		}
		seen[key] = true
		out = append(out, a)
		return nil
	}
	for _, p := range raw.Products {
		alias, err := productAlias(p.Alias)
		if err != nil {
			return nil, err
		}
		if p.Product == "" || p.CPE != "" || !canonicalProductID.MatchString(p.Product) {
			return nil, fmt.Errorf("lifecycle product alias %q needs a canonical product ID", p.Alias)
		}
		if err := add(domain.LifecycleAlias{Kind: domain.LifecycleAliasProduct, Alias: alias, Target: p.Product}); err != nil {
			return nil, err
		}
	}
	for _, c := range raw.CPEs {
		alias, err := cpeAlias(c.Alias)
		if err != nil {
			return nil, err
		}
		if c.CPE == "" || c.Product != "" || !validCPE(c.CPE) {
			return nil, fmt.Errorf("lifecycle CPE alias %q needs a CPE", c.Alias)
		}
		if err := add(domain.LifecycleAlias{Kind: domain.LifecycleAliasCPE, Alias: alias, Target: strings.ToLower(c.CPE)}); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b domain.LifecycleAlias) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.Alias, b.Alias)
	})
	return out, nil
}

// productAlias normalises a scanner's product name the way lifecycle queries
// are normalised: valid UTF-8, printable, collapsed white space and lower
// case, with at least two letters or digits. The query path separately
// refuses names that look like an address or host name.
func productAlias(value string) (string, error) {
	if !utf8.ValidString(value) {
		return "", fmt.Errorf("lifecycle product alias is not valid UTF-8")
	}
	alias := strings.Join(strings.Fields(value), " ")
	known := 0
	for _, r := range alias {
		if !unicode.IsPrint(r) {
			return "", fmt.Errorf("lifecycle product alias has a control character")
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			known++
		}
	}
	if known < 2 || utf8.RuneCountInString(alias) > 100 {
		return "", fmt.Errorf("lifecycle product alias %q needs two letters or digits and at most 100 characters", value)
	}
	return strings.ToLower(alias), nil
}

func cpeAlias(value string) (string, error) {
	alias := strings.TrimSpace(value)
	if !validCPE(alias) {
		return "", fmt.Errorf("lifecycle CPE alias %q is not a CPE 2.2 URI or 2.3 string", value)
	}
	return strings.ToLower(alias), nil
}

func validCPE(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) > 512 || !utf8.ValidString(value) ||
		!(strings.HasPrefix(value, "cpe:2.3:") || strings.HasPrefix(value, "cpe:/")) {
		return false
	}
	for _, r := range value {
		if unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
