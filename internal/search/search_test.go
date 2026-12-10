package search

import (
	"encoding/json"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func TestFTSQueryQuotesEveryTerm(t *testing.T) {
	for in, want := range map[string]string{
		"":                       `""`,
		"   ":                    `""`,
		"smb signing":            `"smb" AND "signing"`,
		`say "hi" OR NOT x*`:     `"say" AND """hi""" AND "OR" AND "NOT" AND "x*"`,
		"col:value (a) -b ^c +d": `"col:value" AND "(a)" AND "-b" AND "^c" AND "+d"`,
	} {
		if got := FTSQuery(in); got != want {
			t.Errorf("FTSQuery(%q) = %s, want %s", in, got, want)
		}
	}
	if LikePattern("50%") != "%50%%" {
		t.Fatal(LikePattern("50%"))
	}
}

// TestBodyIsDeterministic: the index text does not depend on map order, so
// the server and the cache index an entry alike.
func TestBodyIsDeterministic(t *testing.T) {
	var e domain.Entry
	if err := json.Unmarshal([]byte(`{"kind":"kb-entry","schema_version":1,"id":"kb_01jd0000000000000000000001",
		"type":"note","slug":"a-note","title":"A note","summary":"Short.",
		"content":{"zeta":"last","alpha":["one",2,true],"mid":{"b":"x","a":null}},
		"tags":["web","git"],"keys":{"cve":["CVE-2024-0002","CVE-2024-0001"],"cwe":["CWE-79"]},"links":[]}`), &e); err != nil {
		t.Fatal(err)
	}
	want := "A note Short. web git cve CVE-2024-0001 cve CVE-2024-0002 cwe CWE-79 alpha one 2 true mid a b x zeta last"
	for i := 0; i < 20; i++ {
		if got := Body(&e); got != want {
			t.Fatalf("Body = %q\nwant   %q", got, want)
		}
	}
	if Tags(&e) != "web git" || Keys(&e) != "CVE-2024-0001 CVE-2024-0002 CWE-79" {
		t.Fatalf("tags %q, keys %q", Tags(&e), Keys(&e))
	}
}
