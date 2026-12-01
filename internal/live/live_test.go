package live

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
)

var (
	reader   = Viewer{Principal: "tok_reader", Read: true}
	reviewer = Viewer{Principal: "acct_reviewer", Read: true, Review: true}
	admin    = Viewer{Principal: "tok_admin", Read: true, Review: true, Admin: true}
)

func subscribe(t *testing.T, h *Hub, v Viewer, since string) *Stream {
	t.Helper()
	st, err := h.Subscribe(v, since)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	return st
}

// connected subscribes from the hub's current position and takes the first,
// empty batch, as a stream owner does on connect.
func connected(t *testing.T, h *Hub, v Viewer) *Stream {
	t.Helper()
	st := subscribe(t, h, v, h.Position())
	if b := st.Take(); !b.Empty() {
		t.Fatalf("first batch from the current position = %+v", b)
	}
	return st
}

func woken(st *Stream) bool {
	select {
	case <-st.Wake():
		return true
	default:
		return false
	}
}

func TestPublishCoalescesAndFilters(t *testing.T) {
	h := NewHub(Limits{})
	r, rv, a := connected(t, h, reader), connected(t, h, reviewer), connected(t, h, admin)
	own := connected(t, h, Viewer{Principal: "acct_author", Read: true})

	h.Publish(
		Invalidation{Kind: Sync, Cursor: 7},
		Invalidation{Kind: Sync, Cursor: 9},
		Invalidation{Kind: Sync, Cursor: 8},
		Invalidation{Kind: Change, ID: "chg_b", Owner: "acct_other"},
		Invalidation{Kind: Change, ID: "chg_a", Owner: "acct_author"},
		Invalidation{Kind: Change, ID: "chg_a", Owner: "acct_author"},
		Invalidation{Kind: Backup},
	)
	for _, st := range []*Stream{r, rv, a, own} {
		if !woken(st) {
			t.Fatal("a stream with something to take was not woken")
		}
	}
	check := func(name string, st *Stream, want Batch) {
		t.Helper()
		got := st.Take()
		got.Position = ""
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s batch = %+v, want %+v", name, got, want)
		}
		if again := st.Take(); !again.Empty() {
			t.Errorf("%s second take = %+v", name, again)
		}
	}
	check("reader", r, Batch{Cursor: 9})
	check("reviewer", rv, Batch{Cursor: 9, Changes: []string{"chg_a", "chg_b"}})
	check("admin", a, Batch{Cursor: 9, Changes: []string{"chg_a", "chg_b"}, Backup: true})
	// Without review, a principal hears only of its own changes.
	check("author", own, Batch{Cursor: 9, Changes: []string{"chg_a"}})
}

func TestViewerWithoutReadGetsNoSync(t *testing.T) {
	h := NewHub(Limits{})
	st := connected(t, h, Viewer{Principal: "tok_proposer"})
	h.Publish(Invalidation{Kind: Sync, Cursor: 3}, Invalidation{Kind: Backup},
		Invalidation{Kind: Change, ID: "chg_x", Owner: "tok_other"})
	if woken(st) {
		t.Fatal("a stream was woken for invalidations it may not see")
	}
	if b := st.Take(); !b.Empty() {
		t.Fatalf("batch = %+v", b)
	}
}

func TestManyChangesCollapse(t *testing.T) {
	h := NewHub(Limits{})
	st := connected(t, h, reviewer)
	for i := 0; i <= maxPendingChanges; i++ {
		h.Publish(Invalidation{Kind: Change, ID: fmt.Sprintf("chg_%03d", i), Owner: "x"})
	}
	b := st.Take()
	if !b.AllChanges || len(b.Changes) != 0 {
		t.Fatalf("overflowing batch = %+v", b)
	}
	h.Publish(Invalidation{Kind: Change, ID: "chg_next", Owner: "x"})
	if b := st.Take(); b.AllChanges || len(b.Changes) != 1 {
		t.Fatalf("batch after a collapse = %+v", b)
	}
}

func TestSubscribeReplaysOrResets(t *testing.T) {
	h := NewHub(Limits{})
	before := h.Position()
	h.Publish(Invalidation{Kind: Sync, Cursor: 1}, Invalidation{Kind: Change, ID: "chg_a", Owner: "x"})
	middle := h.Position()
	h.Publish(Invalidation{Kind: Sync, Cursor: 2})

	got := subscribe(t, h, reviewer, before).Take()
	if got.Reset || got.Cursor != 2 || !reflect.DeepEqual(got.Changes, []string{"chg_a"}) || got.Position != h.Position() {
		t.Fatalf("replay from before = %+v", got)
	}
	if got := subscribe(t, h, reviewer, middle).Take(); got.Reset || got.Cursor != 2 || len(got.Changes) != 0 {
		t.Fatalf("replay from the middle = %+v", got)
	}
	// A replay is filtered by the viewer like a live delivery.
	if got := subscribe(t, h, Viewer{Principal: "p"}, before).Take(); !got.Empty() {
		t.Fatalf("replay for a viewer that may see nothing = %+v", got)
	}
	for _, since := range []string{"", "garbage", "000000000000-0", before + "x", "-1",
		h.Position()[:12] + "-999"} {
		if got := subscribe(t, h, reader, since).Take(); !got.Reset {
			t.Errorf("subscribe from %q = %+v, want a reset", since, got)
		}
	}
	// Another hub, as after a restart, does not know this hub's positions.
	if got := subscribe(t, NewHub(Limits{}), reader, middle).Take(); !got.Reset {
		t.Fatalf("subscribe to a restarted hub = %+v", got)
	}
}

func TestReplayOlderThanTheRingResets(t *testing.T) {
	h := NewHub(Limits{})
	start := h.Position()
	for i := 0; i < ringSize; i++ {
		h.Publish(Invalidation{Kind: Sync, Cursor: int64(i + 1)})
	}
	// Exactly a ring's worth since start: every missed invalidation is kept.
	if got := subscribe(t, h, reader, start).Take(); got.Reset || got.Cursor != ringSize {
		t.Fatalf("replay of a full ring = %+v", got)
	}
	h.Publish(Invalidation{Kind: Sync, Cursor: ringSize + 1})
	if got := subscribe(t, h, reader, start).Take(); !got.Reset {
		t.Fatalf("replay past the ring = %+v, want a reset", got)
	}
}

func TestSetViewerResets(t *testing.T) {
	h := NewHub(Limits{})
	st := connected(t, h, reviewer)
	h.Publish(Invalidation{Kind: Change, ID: "chg_other", Owner: "acct_other"})
	st.SetViewer(reviewer)
	if b := st.Take(); b.Reset || len(b.Changes) != 1 {
		t.Fatalf("an unchanged viewer = %+v", b)
	}
	h.Publish(Invalidation{Kind: Change, ID: "chg_other", Owner: "acct_other"})
	// Losing review drops what was chosen under it, for a reset.
	demoted := Viewer{Principal: reviewer.Principal, Read: true}
	st.SetViewer(demoted)
	if !woken(st) {
		t.Fatal("a changed viewer did not wake the stream")
	}
	if b := st.Take(); !b.Reset {
		t.Fatalf("batch after a demotion = %+v", b)
	}
	h.Publish(Invalidation{Kind: Change, ID: "chg_other", Owner: "acct_other"})
	if b := st.Take(); !b.Empty() {
		t.Fatalf("a demoted viewer received %+v", b)
	}
}

func TestLimits(t *testing.T) {
	h := NewHub(Limits{Streams: 3, PerPrincipal: 2})
	a1 := subscribe(t, h, reader, "")
	subscribe(t, h, reader, "")
	if _, err := h.Subscribe(reader, ""); !errors.Is(err, ErrLimit) {
		t.Fatalf("third stream of one principal = %v", err)
	}
	subscribe(t, h, admin, "")
	if _, err := h.Subscribe(reviewer, ""); !errors.Is(err, ErrLimit) {
		t.Fatalf("stream over the total = %v", err)
	}
	a1.Close()
	a1.Close()
	if h.Streams() != 2 {
		t.Fatalf("streams after close = %d", h.Streams())
	}
	subscribe(t, h, reader, "")
}

func TestCloseEndsStreams(t *testing.T) {
	h := NewHub(Limits{})
	st := subscribe(t, h, reader, "")
	h.Close()
	select {
	case <-st.Done():
	default:
		t.Fatal("closing the hub did not end its stream")
	}
	if _, err := h.Subscribe(reader, ""); !errors.Is(err, ErrClosed) {
		t.Fatalf("subscribe after close = %v", err)
	}
	h.Publish(Invalidation{Kind: Sync, Cursor: 1})
	st.Close()
}

func TestRecheckWakesEveryStream(t *testing.T) {
	h := NewHub(Limits{})
	a, b := connected(t, h, reader), connected(t, h, Viewer{Principal: "p"})
	h.Recheck()
	if !woken(a) || !woken(b) {
		t.Fatal("recheck did not wake every stream")
	}
}

// A page that took its position before reading never misses a commit that
// raced its read: the stream it opens replays the invalidation.
func TestPositionBeforeReadReplaysARacingCommit(t *testing.T) {
	h := NewHub(Limits{})
	pos := h.Position()
	h.Publish(Invalidation{Kind: Sync, Cursor: 5})
	if b := subscribe(t, h, reader, pos).Take(); b.Cursor != 5 {
		t.Fatalf("racing commit = %+v", b)
	}
}

func TestConcurrentPublishAndTake(t *testing.T) {
	h := NewHub(Limits{})
	const publishers, each = 8, 200
	streams := make([]*Stream, 16)
	for i := range streams {
		streams[i] = connected(t, h, admin)
	}
	var wg sync.WaitGroup
	for p := 0; p < publishers; p++ {
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				h.Publish(Invalidation{Kind: Sync, Cursor: int64(p*each + i + 1)})
				if i%50 == 0 {
					h.Recheck()
				}
			}
		}(p)
	}
	results := make([]int64, len(streams))
	var readers sync.WaitGroup
	stop := make(chan struct{})
	for i, st := range streams {
		readers.Add(1)
		go func(i int, st *Stream) {
			defer readers.Done()
			for {
				select {
				case <-st.Wake():
					if b := st.Take(); b.Cursor > results[i] {
						results[i] = b.Cursor
					}
				case <-stop:
					if b := st.Take(); b.Cursor > results[i] {
						results[i] = b.Cursor
					}
					return
				}
			}
		}(i, st)
	}
	wg.Wait()
	// Every publish has finished; a final take drains what is left.
	close(stop)
	readers.Wait()
	for i, got := range results {
		if got != publishers*each {
			t.Errorf("stream %d saw cursor %d, want %d", i, got, publishers*each)
		}
	}
}
