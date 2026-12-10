package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func lifecycleRecord(id string) domain.Lifecycle {
	return domain.Lifecycle{
		Kind: domain.KindLifecycle, SchemaVersion: domain.SchemaVersion,
		Query: id, Match: domain.LifecycleExact, Vendor: "example", ProductID: id, Status: "supported",
		EndOfSupport: "2030-01-31",
		Source:       domain.LifecycleSource{Name: "eol.network", URL: "https://eol.network/example/s/" + id},
		FetchedAt:    storeFixed.Format(time.RFC3339),
	}
}

func TestLifecycleAnswerRoundTripAndReplace(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	if _, err := s.LifecycleAnswer(ctx, "sw-100", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("uncached query = %v, want ErrNotFound", err)
	}
	first := LifecycleAnswer{Query: "sw-100", Records: []domain.Lifecycle{lifecycleRecord("SW-100")}, Total: 1, FetchedAt: storeFixed}
	if err := s.SaveLifecycleAnswer(ctx, first); err != nil {
		t.Fatal(err)
	}
	got, err := s.LifecycleAnswer(ctx, "sw-100", "")
	if err != nil || !reflect.DeepEqual(*got, first) {
		t.Fatalf("cached answer = %+v, %v", got, err)
	}
	// A vendor makes another query.
	if _, err := s.LifecycleAnswer(ctx, "sw-100", "example"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the same text in one vendor = %v, want ErrNotFound", err)
	}
	// A later answer replaces the earlier one, and "none" is an answer.
	later := LifecycleAnswer{Query: "sw-100", FetchedAt: storeFixed.Add(time.Hour)}
	if err := s.SaveLifecycleAnswer(ctx, later); err != nil {
		t.Fatal(err)
	}
	got, err = s.LifecycleAnswer(ctx, "sw-100", "")
	if err != nil || len(got.Records) != 0 || got.Total != 0 || !got.FetchedAt.Equal(later.FetchedAt) {
		t.Fatalf("replaced answer = %+v, %v", got, err)
	}
	for _, bad := range []LifecycleAnswer{{FetchedAt: storeFixed}, {Query: "x"}} {
		if err := s.SaveLifecycleAnswer(ctx, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("saved %+v: %v", bad, err)
		}
	}
}

func TestLifecycleCacheIsBounded(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	for i := range 6 {
		if err := s.saveLifecycleAnswer(ctx, LifecycleAnswer{
			Query: fmt.Sprintf("q%d", i), FetchedAt: storeFixed.Add(time.Duration(i) * time.Minute),
		}, 4); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 6 {
		_, err := s.LifecycleAnswer(ctx, fmt.Sprintf("q%d", i), "")
		if kept := err == nil; kept != (i >= 2) {
			t.Errorf("q%d kept = %t (%v); the oldest two should have gone", i, kept, err)
		}
	}
}

// The cache is not knowledge-base content: filling it moves no sync cursor
// and sends no live invalidation. A backup does hold it.
func TestLifecycleCacheIsNotContent(t *testing.T) {
	ctx := context.Background()
	s := seedStore(t)
	cursor, err := s.Cursor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	commits := 0
	s.OnCommit(func(Commit) { commits++ })
	if err := s.SaveLifecycleAnswer(ctx, LifecycleAnswer{
		Query: "sw-100", Records: []domain.Lifecycle{lifecycleRecord("SW-100")}, Total: 1, FetchedAt: storeFixed,
	}); err != nil {
		t.Fatal(err)
	}
	if after, err := s.Cursor(ctx); err != nil || after != cursor || commits != 0 {
		t.Fatalf("cursor %d to %d (%v), %d commits reported", cursor, after, err, commits)
	}
	copyPath := filepath.Join(t.TempDir(), "copy.sqlite")
	if _, err := s.read.ExecContext(ctx, "VACUUM INTO ?", copyPath); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if got, err := restored.LifecycleAnswer(ctx, "sw-100", ""); err != nil || len(got.Records) != 1 {
		t.Fatalf("a backup lost the cache: %+v, %v", got, err)
	}
}
