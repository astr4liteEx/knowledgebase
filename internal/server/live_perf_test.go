package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/live"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// TestLivePerformance measures what step 16 asks of live updates: with
// 20,000 published entries and 100 open admin UI streams, the time from a
// committed change to its invalidation reaching every stream, and to a
// visible refresh, which is the client reading its filtered entry list
// again as live.js does (the browser's parse and swap are not included).
// It runs only on request, with the production stream timings:
//
//	KNOWLEDGEBASE_LIVE_PERF=1 go test -run TestLivePerformance -v ./internal/server
func TestLivePerformance(t *testing.T) {
	if os.Getenv("KNOWLEDGEBASE_LIVE_PERF") == "" {
		t.Skip("set KNOWLEDGEBASE_LIVE_PERF=1 to measure live updates")
	}
	entries := perfEnv("KNOWLEDGEBASE_LIVE_PERF_ENTRIES", 20000)
	streams := perfEnv("KNOWLEDGEBASE_LIVE_PERF_STREAMS", 100)
	changes := perfEnv("KNOWLEDGEBASE_LIVE_PERF_CHANGES", 30)
	settle := time.Duration(perfEnv("KNOWLEDGEBASE_LIVE_PERF_SETTLE_MS", 2000)) * time.Millisecond
	const spacing = 300 * time.Millisecond
	ts := newTestServer(t)
	ctx := context.Background()

	start := time.Now()
	for first := 0; first < entries; first += domain.MaxChangeOps {
		ops := make([]domain.Op, 0, domain.MaxChangeOps)
		for n := first; n < first+domain.MaxChangeOps && n < entries; n++ {
			e := perfNote(n, "Perf note")
			ops = append(ops, domain.Op{Op: domain.OpAdd, EntryID: e.ID, After: e})
		}
		perfApply(t, ts, fmt.Sprintf("chg_01jd%022d", first), ops)
	}
	t.Logf("workload: %d entries seeded in %s", entries, time.Since(start).Round(time.Millisecond))

	// One session holds every stream here, so the per-principal limit is
	// lifted; each stream is still authenticated and rechecked as usual.
	ts.server.live = live.NewHub(live.Limits{})
	srv := httptest.NewServer(ts.server.Handler())
	defer srv.Close()
	defer ts.server.Close()
	session, _ := uiLogin(t, ts, ts.admin)
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 2 * streams}}
	query := os.Getenv("KNOWLEDGEBASE_LIVE_PERF_VIEW")
	if query == "" {
		query = "type=note"
	}
	view := srv.URL + "/admin/entries?" + query

	type event struct {
		at     time.Time
		cursor int64
	}
	type refresh struct {
		cursor int64
		done   time.Time
	}
	type observer struct {
		mu        sync.Mutex
		events    []event
		refreshes []refresh
		readerErr string
		latest    atomic.Int64
		wake      chan struct{}
	}
	observers := make([]*observer, streams)
	streamCtx, stopStreams := context.WithCancel(ctx)
	defer stopStreams()
	var ready, done sync.WaitGroup
	for i := range observers {
		o := &observer{wake: make(chan struct{}, 1)}
		observers[i] = o
		req, _ := http.NewRequestWithContext(streamCtx, "GET", srv.URL+"/admin/live", nil)
		req.Header.Set("Cookie", sessionCookie+"="+session.Value)
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("stream %d: %v %v", i, err, resp)
		}
		ready.Add(1)
		done.Add(2)
		// The reader records each sync invalidation and wakes the refresher.
		go func() {
			defer done.Done()
			defer resp.Body.Close()
			reader := bufio.NewReader(resp.Body)
			name, first := "", true
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					if streamCtx.Err() == nil {
						o.mu.Lock()
						o.readerErr = err.Error()
						o.mu.Unlock()
					}
					return
				}
				line = strings.TrimSpace(line)
				switch {
				case strings.HasPrefix(line, "event: "):
					name = line[len("event: "):]
				case strings.HasPrefix(line, "data: ") && name == "ready" && first:
					first = false
					ready.Done()
				case strings.HasPrefix(line, "data: ") && name == "sync":
					var cursor int64
					fmt.Sscanf(line, `data: {"cursor":%d}`, &cursor)
					o.mu.Lock()
					o.events = append(o.events, event{at: time.Now(), cursor: cursor})
					o.mu.Unlock()
					o.latest.Store(cursor)
					select {
					case o.wake <- struct{}{}:
					default:
					}
				}
			}
		}()
		// The refresher reads the filtered list again, one read at a time,
		// as live.js does for the entries table.
		go func() {
			defer done.Done()
			for {
				select {
				case <-streamCtx.Done():
					return
				case <-o.wake:
				}
				cursor := o.latest.Load()
				req, _ := http.NewRequestWithContext(streamCtx, "GET", view, nil)
				req.Header.Set("Cookie", sessionCookie+"="+session.Value)
				req.Header.Set("HX-Request", "true")
				resp, err := client.Do(req)
				if err != nil {
					if streamCtx.Err() == nil {
						o.mu.Lock()
						o.readerErr = "refresh: " + err.Error()
						o.mu.Unlock()
					}
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					o.mu.Lock()
					o.readerErr = fmt.Sprintf("refresh answered %d", resp.StatusCode)
					o.mu.Unlock()
					return
				}
				o.mu.Lock()
				o.refreshes = append(o.refreshes, refresh{cursor: cursor, done: time.Now()})
				o.mu.Unlock()
			}
		}()
	}
	ready.Wait()
	t.Logf("workload: %d streams open on /admin/entries?%s", streams, query)

	// Adds, edits and removals of notes, a change every 300 ms.
	type committed struct {
		at  time.Time
		seq int64
	}
	var made []committed
	for i := 0; i < changes; i++ {
		var op domain.Op
		switch i % 3 {
		case 0:
			e := perfNote(entries+i, "Perf note added")
			op = domain.Op{Op: domain.OpAdd, EntryID: e.ID, After: e}
		case 1:
			before, err := ts.store.Entry(ctx, perfNote(i, "").ID)
			if err != nil {
				t.Fatal(err)
			}
			after := *before
			after.Title = "Perf note edited"
			op = domain.Op{Op: domain.OpSet, EntryID: before.ID, BaseRev: before.Rev, Before: before, After: &after}
		default:
			before, err := ts.store.Entry(ctx, perfNote(i, "").ID)
			if err != nil {
				t.Fatal(err)
			}
			op = domain.Op{Op: domain.OpRemove, EntryID: before.ID, BaseRev: before.Rev, Before: before}
		}
		at := time.Now()
		seq := perfApply(t, ts, fmt.Sprintf("chg_01je%022d", i), []domain.Op{op})
		made = append(made, committed{at: at, seq: seq})
		time.Sleep(spacing)
	}
	// Let the last refreshes finish.
	time.Sleep(settle)
	stopStreams()
	done.Wait()

	var delivery, visible []time.Duration
	var unheard, unshown int
	reported := 0
	for i, o := range observers {
		o.mu.Lock()
		for j, c := range made {
			var heard time.Time
			for _, ev := range o.events {
				if ev.cursor >= c.seq {
					heard = ev.at
					break
				}
			}
			var shown time.Time
			for _, r := range o.refreshes {
				if r.cursor >= c.seq {
					shown = r.done
					break
				}
			}
			if heard.IsZero() {
				unheard++
			}
			if shown.IsZero() {
				unshown++
			}
			if heard.IsZero() || shown.IsZero() {
				if reported < 10 {
					reported++
					last := int64(0)
					if n := len(o.events); n > 0 {
						last = o.events[n-1].cursor
					}
					t.Logf("miss: stream %d change %d (seq %d): heard %t, shown %t; "+
						"%d events (last cursor %d), %d refreshes, err %q",
						i, j, c.seq, !heard.IsZero(), !shown.IsZero(), len(o.events), last, len(o.refreshes), o.readerErr)
				}
				continue
			}
			delivery = append(delivery, heard.Sub(c.at))
			visible = append(visible, shown.Sub(c.at))
		}
		o.mu.Unlock()
	}
	if missing := unheard + unshown - min(unheard, unshown); missing > 0 {
		both := unheard + unshown - missing
		t.Fatalf("%d of %d (stream, change) pairs never converged: %d never heard of the change, "+
			"%d never refreshed past it, %d missed both", missing, streams*changes, unheard, unshown, both)
	}
	d50, d95, dmax := percentiles(delivery)
	v50, v95, vmax := percentiles(visible)
	t.Logf("host: %s/%s, %d CPUs, %s", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.Version())
	t.Logf("delivered invalidation over %d samples: p50 %s, p95 %s, max %s", len(delivery), d50, d95, dmax)
	t.Logf("visible refresh over %d samples: p50 %s, p95 %s, max %s", len(visible), v50, v95, vmax)
	if d95 >= 2*time.Second {
		t.Errorf("p95 delivery %s is not under 2s", d95)
	}
	if v95 >= 3*time.Second {
		t.Errorf("p95 visible refresh %s is not under 3s", v95)
	}
}

func perfNote(n int, title string) *domain.Entry {
	return &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: fmt.Sprintf("kb_01jd%022d", n), Type: "note", Slug: fmt.Sprintf("perf-note-%05d", n),
		Title: fmt.Sprintf("%s %d", title, n),
		// The unique word lets a benchmark ask for exactly one entry.
		Content: map[string]any{"body": fmt.Sprintf("A perf fixture note, needle%05d.", n)},
		Tags:    []string{"perf"},
	}
}

func perfApply(t *testing.T, ts *testServer, id string, ops []domain.Op) int64 {
	t.Helper()
	change := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: id, Author: domain.Author{ID: "tok_perf", Name: "perf"},
		Message: "perf", Status: domain.ChangePending, Ops: ops,
	}
	result, err := ts.store.Apply(context.Background(), change, store.ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return result.Sequence
}

func perfEnv(name string, fallback int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return fallback
}

func percentiles(samples []time.Duration) (p50, p95, highest time.Duration) {
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	at := func(q float64) time.Duration {
		return sorted[int(q*float64(len(sorted)-1))].Round(time.Millisecond)
	}
	return at(0.50), at(0.95), sorted[len(sorted)-1].Round(time.Millisecond)
}
