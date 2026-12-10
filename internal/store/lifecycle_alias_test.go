package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func TestReplaceAndReadLifecycleAliases(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	aliases := []domain.LifecycleAlias{
		{Kind: domain.LifecycleAliasProduct, Alias: "example reader suite", Target: "example-reader"},
		{Kind: domain.LifecycleAliasCPE, Alias: "cpe:/a:example:reader-old", Target: "cpe:/a:example:reader"},
	}
	if err := s.ReplaceLifecycleAliases(ctx, aliases); err != nil {
		t.Fatal(err)
	}
	got, err := s.LifecycleAliases(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The read is ordered by kind and alias, not insertion order.
	want := []domain.LifecycleAlias{aliases[1], aliases[0]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("aliases = %#v, want %#v", got, want)
	}
	if err := s.ReplaceLifecycleAliases(ctx, aliases[:1]); err != nil {
		t.Fatal(err)
	}
	if got, err := s.LifecycleAliases(ctx); err != nil || !reflect.DeepEqual(got, aliases[:1]) {
		t.Fatalf("replacement = %#v, %v", got, err)
	}
}

func TestLifecycleAliasesRejectInvalid(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, a := range []domain.LifecycleAlias{
		{Kind: "other", Alias: "example", Target: "example"},
		{Kind: domain.LifecycleAliasProduct, Alias: "", Target: "example"},
		{Kind: domain.LifecycleAliasProduct, Alias: "example", Target: ""},
	} {
		if err := s.ReplaceLifecycleAliases(context.Background(), []domain.LifecycleAlias{a}); err == nil {
			t.Errorf("accepted invalid alias %#v", a)
		}
	}
}
