package seed

import (
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func TestLifecycleAliasesParseInventedData(t *testing.T) {
	data := []byte(`
products:
  - alias: "  Example   Reader Suite "
    product: "example-reader"
  - alias: "Example Reader"
    product: "example-reader"
cpes:
  - alias: "CPE:2.3:a:example:reader-old"
    cpe: "cpe:2.3:a:example:reader"
`)
	aliases, err := ParseLifecycleAliases(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(aliases) != 3 {
		t.Fatalf("aliases = %#v", aliases)
	}
	// CPE sorts before product.
	if aliases[0].Kind != domain.LifecycleAliasCPE || aliases[0].Alias != "cpe:2.3:a:example:reader-old" ||
		aliases[0].Target != "cpe:2.3:a:example:reader" {
		t.Errorf("CPE alias = %#v", aliases[0])
	}
	if aliases[1].Kind != domain.LifecycleAliasProduct || aliases[1].Alias != "example reader" ||
		aliases[1].Target != "example-reader" {
		t.Errorf("product alias = %#v", aliases[1])
	}
	if aliases[2].Alias != "example reader suite" {
		t.Errorf("white space and case were not normalised: %#v", aliases[2])
	}
}

func TestLifecycleAliasesRejectBadData(t *testing.T) {
	for _, data := range []string{
		"products:\n  - alias: \"x\"\n    product: \"example\"\n",
		"products:\n  - alias: \"example\"\n    product: \"Example\"\n",
		"products:\n  - alias: \"example\"\n    product: \"example\"\n    cpe: \"cpe:/a:example:x\"\n",
		"products:\n  - alias: \"example\"\n    product: \"example\"\n  - alias: \"EXAMPLE\"\n    product: \"other\"\n",
		"cpes:\n  - alias: \"cpe:/a:example:x\"\n    cpe: \"not a cpe\"\n",
		"cpes:\n  - alias: \"host.example.test\"\n    cpe: \"cpe:/a:example:x\"\n",
		"products:\n  - alias: \"example\"\n    product: \"example\"\n    extra: true\n",
	} {
		if _, err := ParseLifecycleAliases([]byte(data)); err == nil {
			t.Errorf("accepted invalid aliases:\n%s", data)
		}
	}
}

func TestSeededLifecycleAliases(t *testing.T) {
	aliases, err := LifecycleAliases()
	if err != nil {
		t.Fatal(err)
	}
	if len(aliases) != 8 {
		t.Fatalf("seeded aliases = %d, want 7 products and 1 CPE", len(aliases))
	}
	byKey := map[string]domain.LifecycleAlias{}
	for _, a := range aliases {
		byKey[a.Kind+"\x00"+a.Alias] = a
	}
	for _, want := range []domain.LifecycleAlias{
		{Kind: domain.LifecycleAliasProduct, Alias: "microsoft windows server", Target: "windows-server"},
		{Kind: domain.LifecycleAliasProduct, Alias: "palo alto networks pan-os", Target: "panos"},
		{Kind: domain.LifecycleAliasCPE, Alias: "cpe:2.3:a:nginx:nginx", Target: "cpe:2.3:a:f5:nginx"},
	} {
		if got := byKey[want.Kind+"\x00"+want.Alias]; got != want {
			t.Errorf("alias %s/%s = %#v, want %#v", want.Kind, want.Alias, got, want)
		}
	}
}
