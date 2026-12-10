package server

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// seedPerfEntries seeds n notes, the workload the live update measurement
// and this benchmark share.
func seedPerfEntries(b *testing.B, ts *testServer, n int) {
	b.Helper()
	for first := 0; first < n; first += domain.MaxChangeOps {
		ops := make([]domain.Op, 0, domain.MaxChangeOps)
		for i := first; i < first+domain.MaxChangeOps && i < n; i++ {
			e := perfNote(i, "Perf note")
			ops = append(ops, domain.Op{Op: domain.OpAdd, EntryID: e.ID, After: e})
		}
		change := &domain.Change{
			Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
			ID: fmt.Sprintf("chg_01jd%022d", first), Author: domain.Author{ID: "tok_perf", Name: "perf"},
			Message: "perf", Status: domain.ChangePending, Ops: ops,
		}
		if _, err := ts.store.Apply(context.Background(), change, store.ApplyOptions{}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkUIEntriesFragment is the request a live refresh of the entries
// table makes: a paginated htmx fragment over 20,000 entries. The default
// page has no query; a broad query matches every entry, the worst case for a
// full-text search; a narrow one matches a single entry.
func BenchmarkUIEntriesFragment(b *testing.B) {
	ts := newTestServer(b)
	seedPerfEntries(b, ts, perfEnv("KNOWLEDGEBASE_LIVE_PERF_ENTRIES", 20000))
	session, csrf := uiLogin(b, ts, ts.admin)
	for _, tc := range []struct{ name, query string }{
		{"all", ""},
		{"broad", "&q=perf"},
		{"narrow", "&q=needle00001"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			path := "/admin/entries?type=note" + tc.query
			request := func() int {
				rec := uiCall(b, ts, "GET", path, session, csrf, nil, map[string]string{"HX-Request": "true"})
				return rec.Code
			}
			if code := request(); code != http.StatusOK {
				b.Fatalf("fragment = %d", code)
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if code := request(); code != http.StatusOK {
					b.Fatalf("fragment = %d", code)
				}
			}
		})
	}
}
