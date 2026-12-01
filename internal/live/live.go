// Package live delivers live invalidations: signals, sent after a commit,
// that tell an open stream which authoritative views to read again. An
// invalidation never carries a record, and delivery is best effort: there is
// no durable replay and no exactly-once delivery. Each stream's pending
// invalidations are coalesced and bounded, and a gap a stream cannot replay
// becomes a reset, so a slow, dropped or restarted stream converges by
// reading current state rather than diverging silently.
package live

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Kind is what an invalidation says may have changed.
type Kind string

const (
	// Sync means published entries, types or keys changed. Cursor is the
	// committed sync cursor.
	Sync Kind = "sync"
	// Change means one change's status or content changed. ID names it and
	// Owner is its author's principal.
	Change Kind = "change"
	// Backup means a backup started or finished.
	Backup Kind = "backup"
)

// Invalidation is one committed signal, as published.
type Invalidation struct {
	Kind   Kind
	Cursor int64
	ID     string
	Owner  string
}

// Viewer is what a stream's credential may see now. A stream rechecks its
// credential before it delivers anything and records the result with
// SetViewer.
type Viewer struct {
	Principal string
	// Read allows published state and the sync cursor.
	Read bool
	// Review allows every change; without it only the principal's own.
	Review bool
	// Admin allows backups.
	Admin bool
}

// Allows reports whether the viewer may receive inv.
func (v Viewer) Allows(inv Invalidation) bool {
	switch inv.Kind {
	case Sync:
		return v.Read
	case Change:
		return v.Review || (inv.Owner != "" && inv.Owner == v.Principal)
	case Backup:
		return v.Admin
	}
	return false
}

// Batch is a stream's pending invalidations, taken at once.
type Batch struct {
	// Position is where a client resumes after this batch.
	Position string
	// Reset means what changed since the stream's position is unknown, so
	// every view must be read again. A reset batch carries nothing else.
	Reset bool
	// Cursor, when above zero, is the sync cursor published state changed up to.
	Cursor int64
	// Changes names the changes that changed, sorted.
	Changes []string
	// AllChanges means more changes changed than a batch names: every change
	// view must be read again.
	AllChanges bool
	// Backup means the backup status changed.
	Backup bool
}

// Empty reports whether the batch has nothing to deliver.
func (b Batch) Empty() bool {
	return !b.Reset && b.Cursor == 0 && len(b.Changes) == 0 && !b.AllChanges && !b.Backup
}

// Limits bound the open streams. Zero means no limit.
type Limits struct {
	Streams      int
	PerPrincipal int
}

var (
	// ErrLimit refuses a stream over the hub's limits.
	ErrLimit = errors.New("live: too many open streams")
	// ErrClosed refuses a stream after the hub has shut down.
	ErrClosed = errors.New("live: closed")
)

const (
	// ringSize is how many recent invalidations a reconnecting stream can
	// replay. An older position gets a reset.
	ringSize = 1024
	// maxPendingChanges is how many change IDs a stream holds before it
	// collapses them into AllChanges.
	maxPendingChanges = 64
)

type recorded struct {
	serial uint64
	inv    Invalidation
}

// Hub fans committed invalidations out to open streams. It is safe for
// concurrent use and never blocks a publisher.
type Hub struct {
	mu       sync.Mutex
	instance string
	serial   uint64
	ring     []recorded
	next     int
	count    int
	streams  map[*Stream]struct{}
	open     map[string]int
	limits   Limits
	closed   bool
}

// NewHub returns a hub with the given limits. Positions it hands out name
// this hub, so a position from before a restart gets a reset.
func NewHub(limits Limits) *Hub {
	var id [6]byte
	_, _ = rand.Read(id[:])
	return &Hub{
		instance: hex.EncodeToString(id[:]),
		ring:     make([]recorded, ringSize),
		streams:  make(map[*Stream]struct{}),
		open:     make(map[string]int),
		limits:   limits,
	}
}

// Position returns the current position. A page takes it before it reads
// what it shows, so a stream opened from that page replays whatever was
// published after the read began.
func (h *Hub) Position() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.position()
}

func (h *Hub) position() string {
	return h.instance + "-" + strconv.FormatUint(h.serial, 10)
}

// Publish records committed invalidations and queues each for the streams
// whose viewer allows it. Call it only after the commit it describes.
func (h *Hub) Publish(invs ...Invalidation) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	for _, inv := range invs {
		h.serial++
		h.ring[h.next] = recorded{serial: h.serial, inv: inv}
		h.next = (h.next + 1) % len(h.ring)
		if h.count < len(h.ring) {
			h.count++
		}
		for st := range h.streams {
			if st.viewer.Allows(inv) {
				st.pending.add(inv)
				st.signal()
			}
		}
	}
}

// Recheck wakes every stream so it rechecks its credential, after an access
// change such as a revocation, a disabled account or a role change.
func (h *Hub) Recheck() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for st := range h.streams {
		st.signal()
	}
}

// Subscribe opens a stream for viewer. since is the position the client last
// saw, or "" for none: the stream starts with the invalidations published
// after it that the viewer may see, or with a reset when they are no longer
// known, such as after a restart or a long disconnection.
func (h *Hub) Subscribe(v Viewer, since string) (*Stream, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrClosed
	}
	if h.limits.Streams > 0 && len(h.streams) >= h.limits.Streams {
		return nil, ErrLimit
	}
	if h.limits.PerPrincipal > 0 && h.open[v.Principal] >= h.limits.PerPrincipal {
		return nil, ErrLimit
	}
	st := &Stream{hub: h, viewer: v, wake: make(chan struct{}, 1), done: make(chan struct{})}
	if !h.replay(st, since) {
		st.pending.reset = true
	}
	h.streams[st] = struct{}{}
	h.open[v.Principal]++
	return st, nil
}

// replay queues what a stream at since has missed, or reports false when the
// position does not name this hub or is older than the ring.
func (h *Hub) replay(st *Stream, since string) bool {
	instance, serial, ok := strings.Cut(since, "-")
	if !ok || instance != h.instance {
		return false
	}
	n, err := strconv.ParseUint(serial, 10, 64)
	if err != nil || n > h.serial || n < h.serial-uint64(h.count) {
		return false
	}
	for i := h.count; i > 0; i-- {
		rec := h.ring[(h.next-i+len(h.ring))%len(h.ring)]
		if rec.serial > n && st.viewer.Allows(rec.inv) {
			st.pending.add(rec.inv)
		}
	}
	return true
}

// Streams returns the number of open streams.
func (h *Hub) Streams() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.streams)
}

// Close ends every stream and refuses new ones. The server calls it when it
// shuts down, so open streams do not hold the shutdown up.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for st := range h.streams {
		h.remove(st)
	}
}

func (h *Hub) remove(st *Stream) {
	if st.closed {
		return
	}
	st.closed = true
	close(st.done)
	delete(h.streams, st)
	if h.open[st.viewer.Principal]--; h.open[st.viewer.Principal] <= 0 {
		delete(h.open, st.viewer.Principal)
	}
}

// Stream is one open subscription. Its owner waits on Wake, rechecks the
// credential, calls SetViewer and Take, and writes the batch.
type Stream struct {
	hub  *Hub
	wake chan struct{}
	done chan struct{}

	// Guarded by hub.mu.
	viewer  Viewer
	pending pending
	closed  bool
}

func (st *Stream) signal() {
	select {
	case st.wake <- struct{}{}:
	default:
	}
}

// Wake receives when the stream has invalidations to take or must recheck
// its credential. Subscribe does not signal it: the owner takes the first
// batch, with any replay or reset, as soon as it subscribes.
func (st *Stream) Wake() <-chan struct{} { return st.wake }

// Done is closed when the stream or its hub is closed.
func (st *Stream) Done() <-chan struct{} { return st.done }

// SetViewer records what the credential may see now. A change drops the
// pending invalidations, which were chosen for the old permissions, and
// queues a reset in their place.
func (st *Stream) SetViewer(v Viewer) {
	h := st.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if v == st.viewer || st.closed {
		return
	}
	if v.Principal != st.viewer.Principal {
		if h.open[st.viewer.Principal]--; h.open[st.viewer.Principal] <= 0 {
			delete(h.open, st.viewer.Principal)
		}
		h.open[v.Principal]++
	}
	st.viewer = v
	st.pending = pending{reset: true}
	st.signal()
}

// Take returns and clears the pending invalidations, with the position the
// client resumes from afterwards.
func (st *Stream) Take() Batch {
	h := st.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	b := st.pending.batch()
	b.Position = h.position()
	st.pending = pending{}
	return b
}

// Close ends the stream. It is safe to call more than once.
func (st *Stream) Close() {
	h := st.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	h.remove(st)
}

type pending struct {
	reset      bool
	cursor     int64
	changes    map[string]struct{}
	allChanges bool
	backup     bool
}

func (p *pending) add(inv Invalidation) {
	switch inv.Kind {
	case Sync:
		if inv.Cursor > p.cursor {
			p.cursor = inv.Cursor
		}
	case Change:
		if p.allChanges {
			return
		}
		if p.changes == nil {
			p.changes = make(map[string]struct{})
		}
		p.changes[inv.ID] = struct{}{}
		if len(p.changes) > maxPendingChanges {
			p.allChanges, p.changes = true, nil
		}
	case Backup:
		p.backup = true
	}
}

func (p *pending) batch() Batch {
	if p.reset {
		return Batch{Reset: true}
	}
	b := Batch{Cursor: p.cursor, AllChanges: p.allChanges, Backup: p.backup}
	for id := range p.changes {
		b.Changes = append(b.Changes, id)
	}
	sort.Strings(b.Changes)
	return b
}
