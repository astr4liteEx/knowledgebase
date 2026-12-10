package cache

import (
	"fmt"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// benchBatches is a 20,000-entry knowledge base as knowledgebase sync receives it: in
// batches of 2,000, the client's batch size.
func benchBatches() []*api.SyncResponse {
	const total, size = 20000, 2000
	var out []*api.SyncResponse
	for start := 0; start < total; start += size {
		batch := &api.SyncResponse{Cursor: int64(start + size), More: start+size < total}
		for i := start; i < start+size; i++ {
			e := entry(i+1, "report-finding", fmt.Sprintf("bench-entry-%05d", i), fmt.Sprintf("Benchmark entry %d", i),
				[]string{"bench", fmt.Sprintf("group-%d", i%20)},
				map[string][]string{"nessus.plugin_id": {fmt.Sprintf("%05d", i)}}, "2026-11-28T12:00:00Z")
			batch.Entries = append(batch.Entries, api.SyncEntry{Record: e, UpdatedSeq: int64(i + 1)})
		}
		out = append(out, batch)
	}
	return out
}

// BenchmarkCache20k measures the client side of the guardrails in
// .design/15-testing-and-release.md: a full sync of 20,000 entries into the
// cache, then offline reads over them.
func BenchmarkCache20k(b *testing.B) {
	batches := benchBatches()
	c, err := Open(b.TempDir() + "/cache.sqlite")
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close()
	b.Run("full-sync", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			for j, batch := range batches {
				if _, err := c.ApplyBatch(ctx, serverA, 0, batch, j == 0); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("entries-type", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if got, err := c.Entries(ctx, Filter{Types: []string{"report-finding"}, Limit: 1000}); err != nil || len(got) != 1000 {
				b.Fatal(len(got), err)
			}
		}
	})
	b.Run("entries-query", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if got, err := c.Entries(ctx, Filter{Query: "entry 19999"}); err != nil || len(got) == 0 {
				b.Fatal(len(got), err)
			}
		}
	})
	b.Run("entries-key", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if got, err := c.Entries(ctx, Filter{Keys: []domain.KeyValue{{Name: "nessus.plugin_id", Value: "12345"}}}); err != nil || len(got) != 1 {
				b.Fatal(len(got), err)
			}
		}
	})
}
