package lifecycle

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func inventedAliases() []domain.LifecycleAlias {
	return []domain.LifecycleAlias{
		{Kind: domain.LifecycleAliasProduct, Alias: "example reader suite", Target: "tomcat"},
		{Kind: domain.LifecycleAliasCPE, Alias: "cpe:2.3:a:example:tomcat-old", Target: "cpe:2.3:a:apache:tomcat"},
	}
}

func TestSoftwareAliasesResolveProductAndCPE(t *testing.T) {
	d, err := parseDataset(softwareFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	d.applyAliases(inventedAliases())
	for _, tc := range []struct {
		name, product, cpe, wantProduct, wantMatch string
	}{
		{"canonical product", "tomcat", "", "tomcat", "exact-product"},
		{"product alias", "Example Reader Suite", "", "tomcat", "exact-alias"},
		{"canonical CPE", "", "cpe:/a:apache:tomcat", "tomcat", "exact-cpe"},
		{"CPE alias", "", "cpe:/a:example:tomcat-old", "tomcat", "exact-cpe-alias"},
		{"unknown alias", "Example Other Suite", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, err := ParseSoftwareQuery(tc.product, tc.cpe, "8.5.62")
			if err != nil {
				t.Fatal(err)
			}
			answer := d.match(q)
			if tc.wantMatch == "" {
				if answer.Outcome != "not-found" {
					t.Fatalf("answer = %+v", answer)
				}
				return
			}
			if answer.Outcome != "matched" || answer.Match["product"] != tc.wantMatch ||
				answer.Product == nil || answer.Product.ID != tc.wantProduct {
				t.Fatalf("answer = %+v", answer)
			}
		})
	}
	// Applying the same aliases twice must not duplicate identifiers or
	// change an answer.
	before := d.match(SoftwareQuery{Product: "example reader suite", Version: "8.5.62"})
	identifiers := len(d.Products[0].Identifiers)
	d.applyAliases(inventedAliases())
	after := d.match(SoftwareQuery{Product: "example reader suite", Version: "8.5.62"})
	if before.Match["product"] != after.Match["product"] || len(d.Products[0].Identifiers) != identifiers {
		t.Fatalf("alias application is not idempotent: %+v / %+v", before, after)
	}
}

func TestSoftwareAliasesSkipMissingTargetsAndReportCollisions(t *testing.T) {
	d, err := parseDataset(softwareFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	d.applyAliases([]domain.LifecycleAlias{
		{Kind: domain.LifecycleAliasProduct, Alias: "missing target", Target: "not-in-dataset"},
		{Kind: domain.LifecycleAliasCPE, Alias: "cpe:/a:example:missing", Target: "cpe:/a:example:missing"},
	})
	if got := d.match(SoftwareQuery{Product: "missing target", Version: "1"}).Outcome; got != "not-found" {
		t.Fatalf("alias for a missing product = %q, want not-found", got)
	}
	if got := d.match(SoftwareQuery{CPE: "cpe:/a:example:missing", Version: "1"}).Outcome; got != "not-found" {
		t.Fatalf("alias for a missing CPE = %q, want not-found", got)
	}

	d.applyAliases([]domain.LifecycleAlias{
		{Kind: domain.LifecycleAliasProduct, Alias: "shared alias", Target: "tomcat"},
		{Kind: domain.LifecycleAliasProduct, Alias: "shared alias", Target: "overlap"},
	})
	if got := d.match(SoftwareQuery{Product: "shared alias", Version: "8"}); got.Outcome != "ambiguous" || len(got.Candidates) != 2 {
		t.Fatalf("shared alias = %+v, want two candidates", got)
	}
}

func TestSoftwareAliasesComeFromTheStore(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.ReplaceLifecycleAliases(ctx, inventedAliases()); err != nil {
		t.Fatal(err)
	}
	data := softwareFixture(t)
	if err := st.SaveLifecycleDataset(ctx, data, testNow); err != nil {
		t.Fatal(err)
	}
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a fresh stored dataset asked the source")
	}))
	defer source.Close()
	s := NewSoftware(st, Options{BaseURL: source.URL})
	s.Now = func() time.Time { return testNow }
	q, err := ParseSoftwareQuery("Example Reader Suite", "", "8.5.62")
	if err != nil {
		t.Fatal(err)
	}
	answer, err := s.Lookup(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if answer.Outcome != "matched" || answer.Match["product"] != "exact-alias" || answer.Product.ID != "tomcat" {
		t.Fatalf("answer = %+v", answer)
	}
	q, err = ParseSoftwareQuery("", "cpe:/a:example:tomcat-old", "8.5.62")
	if err != nil {
		t.Fatal(err)
	}
	answer, err = s.Lookup(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if answer.Outcome != "matched" || answer.Match["product"] != "exact-cpe-alias" || !strings.EqualFold(answer.Product.ID, "tomcat") {
		t.Fatalf("CPE answer = %+v", answer)
	}
}
