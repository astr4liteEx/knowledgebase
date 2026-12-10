package store

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func TestSearchFallback(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	entry := testEntry(testEntryID, "smb-signing", "SMB signing")
	entry.Content["description"] = "SMB signing is not required."
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(entry)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	s.fts = false // force the indexed LIKE path for this test
	page, err := s.ListEntries(ctx, EntryFilter{Query: "SMB signing"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Entries[0].ID != testEntryID {
		t.Fatalf("fallback search = %#v", page)
	}
}

func TestConcurrentReadersAndWriter(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	entry := testEntry(testEntryID, "reflected-xss", "Original")
	if _, err := s.Apply(ctx, testChange(testChangeID, addOp(entry)), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if _, err := s.Entry(ctx, testEntryID); err != nil {
					errs <- err
					return
				}
				if _, err := s.ListEntries(ctx, EntryFilter{Type: "report-finding"}); err != nil {
					errs <- err
					return
				}
				if _, err := s.Lookup(ctx, "nessus.plugin_id", []string{"12345"}, "report-finding"); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	for i := 0; i < 20; i++ {
		current, err := s.Entry(ctx, testEntryID)
		if err != nil {
			t.Fatal(err)
		}
		after := *current
		after.Title = fmt.Sprintf("Revision %d", i+1)
		after.Rev = current.Rev
		changeID, err := domain.NewChangeIDAt(storeFixed.Add(time.Duration(i)*time.Second), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		change := testChange(changeID, setOp(current, &after))
		if _, err := s.Apply(ctx, change, ApplyOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	got, err := s.Entry(ctx, testEntryID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Revision 20" {
		t.Fatalf("final title = %q", got.Title)
	}
}

func benchEntry(i int) *domain.Entry {
	id, err := domain.NewEntryIDAt(time.UnixMilli(int64(i)), rand.Reader)
	if err != nil {
		panic(err)
	}
	entry := testEntry(id, fmt.Sprintf("bench-entry-%05d", i), fmt.Sprintf("Benchmark entry %d", i))
	entry.Keys = map[string][]string{"nessus.plugin_id": {fmt.Sprintf("%05d", i)}}
	entry.Tags = []string{"bench"}
	return entry
}

func benchChange(prefix int, ops []domain.Op) *domain.Change {
	id, err := domain.NewChangeIDAt(time.UnixMilli(int64(prefix)), rand.Reader)
	if err != nil {
		panic(err)
	}
	return testChange(id, ops...)
}

func BenchmarkStore20k(b *testing.B) {
	s := seedStore(b)
	ctx := context.Background()
	const total = 20000
	const batch = 500
	for start := 0; start < total; start += batch {
		ops := make([]domain.Op, 0, batch)
		for i := start; i < start+batch; i++ {
			ops = append(ops, addOp(benchEntry(i)))
		}
		if _, err := s.Apply(ctx, benchChange(start, ops), ApplyOptions{}); err != nil {
			b.Fatal(err)
		}
	}
	var allValues []string
	for i := 0; i < 10000; i++ {
		allValues = append(allValues, fmt.Sprintf("%05d", i))
	}
	b.Run("full-sync", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var cursor int64
			for {
				batch, err := s.Sync(ctx, cursor, 5000)
				if err != nil {
					b.Fatal(err)
				}
				cursor = batch.Cursor
				if !batch.More {
					break
				}
			}
		}
	})
	b.Run("list-type", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, err := s.ListEntries(ctx, EntryFilter{Type: "report-finding", Limit: 1000}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("fts-query", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			page, err := s.ListEntries(ctx, EntryFilter{Query: "Benchmark entry 19999"})
			if err != nil || page.Total != 1 {
				b.Fatalf("search: %v, %v", page, err)
			}
		}
	})
	b.Run("lookup-10k", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, err := s.Lookup(ctx, "nessus.plugin_id", allValues, "report-finding"); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("backup", func(b *testing.B) {
		path := filepath.Join(b.TempDir(), "backup.sqlite")
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				b.Fatal(err)
			}
			b.StartTimer()
			if err := s.VacuumInto(ctx, path); err != nil {
				b.Fatal(err)
			}
		}
	})
	// Keep IDs unique across benchmark calibration runs; write benchmarks
	// follow the reads so those always measure the original 20,000 entries.
	next := total
	b.Run("incremental-sync", func(b *testing.B) {
		cursor, err := s.Cursor(ctx)
		if err != nil {
			b.Fatal(err)
		}
		start := next
		next += batch
		ops := make([]domain.Op, 0, batch)
		for i := 0; i < batch; i++ {
			ops = append(ops, addOp(benchEntry(start+i)))
		}
		if _, err := s.Apply(ctx, benchChange(start, ops), ApplyOptions{}); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			result, err := s.Sync(ctx, cursor, 5000)
			if err != nil {
				b.Fatal(err)
			}
			if len(result.Entries) != batch {
				b.Fatalf("incremental sync: %d entries, want %d", len(result.Entries), batch)
			}
		}
	})
	b.Run("apply-500", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			start := next
			next += batch
			ops := make([]domain.Op, 0, batch)
			for j := 0; j < batch; j++ {
				ops = append(ops, addOp(benchEntry(start+j)))
			}
			change := benchChange(start, ops)
			b.StartTimer()
			if _, err := s.Apply(ctx, change, ApplyOptions{}); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkApply500(b *testing.B) {
	s := seedStore(b)
	ctx := context.Background()
	for i := 0; i < b.N; i++ {
		ops := make([]domain.Op, 0, 500)
		for j := 0; j < 500; j++ {
			ops = append(ops, addOp(benchEntry(i*500+j)))
		}
		if _, err := s.Apply(ctx, benchChange(i, ops), ApplyOptions{}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecodeEntry(b *testing.B) {
	entry := benchEntry(1)
	data, err := json.Marshal(entry)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var out domain.Entry
		if err := json.Unmarshal(data, &out); err != nil {
			b.Fatal(err)
		}
	}
}
