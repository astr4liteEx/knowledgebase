package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/live"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// Live streams are read-only defaults in v1; see .design/09-api.md.
const (
	liveMaxStreams      = 256
	liveMaxPerPrincipal = 16
)

// liveTiming paces a stream. Tests shorten it.
type liveTiming struct {
	// heartbeat is how often an idle stream sends a comment and rechecks its
	// credential, keeping proxies from closing it.
	heartbeat time.Duration
	// interval is the least time between two deliveries; invalidations that
	// arrive meanwhile are coalesced into the next.
	interval time.Duration
	// write bounds one write, so a reader that stopped reading is dropped.
	write time.Duration
	// retry is the reconnection delay a stream asks of its client.
	retry time.Duration
}

var defaultLiveTiming = liveTiming{
	heartbeat: 20 * time.Second,
	interval:  250 * time.Millisecond,
	write:     10 * time.Second,
	retry:     3 * time.Second,
}

// committed turns what a write changed into live invalidations. The store
// calls it only after COMMIT, so a rolled-back write sends nothing.
func (s *Server) committed(c store.Commit) {
	var invs []live.Invalidation
	if c.Cursor > 0 {
		invs = append(invs, live.Invalidation{Kind: live.Sync, Cursor: c.Cursor})
	}
	for _, ref := range c.Changes {
		invs = append(invs, live.Invalidation{Kind: live.Change, ID: ref.ID, Owner: ref.Author})
	}
	if len(invs) > 0 {
		s.live.Publish(invs...)
	}
	if c.Access {
		s.live.Recheck()
	}
}

// Close ends the open live streams. Serve calls it when it shuts down; a
// caller that serves Handler itself calls it before closing its listener.
func (s *Server) Close() {
	if s.live != nil {
		s.live.Close()
	}
}

// apiViewer is what a bearer token may see on a live stream: the same
// scopes its reads, change reads and backup reads need.
func apiViewer(token *store.Token) live.Viewer {
	return live.Viewer{
		Principal: token.PrincipalID(),
		Read:      token.HasScope(store.ScopeRead),
		Review:    token.HasScope(store.ScopeReview) || token.HasScope(store.ScopeAdmin),
		Admin:     token.HasScope(store.ScopeAdmin),
	}
}

// uiViewer is what a UI session may see, by the admin UI's permission
// matrix.
func uiViewer(token *store.Token) live.Viewer {
	return live.Viewer{
		Principal: token.PrincipalID(),
		Read:      uiAllowed(token, scopeUIView),
		Review:    uiAllowed(token, scopeUIReview),
		Admin:     token.HasScope(store.ScopeAdmin),
	}
}

// sees reports whether a viewer may receive anything at all.
func sees(v live.Viewer) bool { return v.Read || v.Review || v.Admin }

// handleLive serves GET /api/v1/live for a bearer token. The wrapper has
// authenticated it; the stream reauthenticates the same token before every
// delivery.
func (s *Server) handleLive(w http.ResponseWriter, r *http.Request) {
	plain := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	check := func(ctx context.Context) (live.Viewer, error) {
		token, err := s.store.AuthenticateToken(ctx, plain)
		if err != nil {
			return live.Viewer{}, err
		}
		return apiViewer(token), nil
	}
	s.serveLive(w, r, apiViewer(tokenFrom(r.Context())), check)
}

// handleUILive serves GET /admin/live for the admin UI. It authenticates
// with the session cookie, like any page, but answers 401 rather than
// redirecting: an EventSource cannot follow a redirect to the login page.
func (s *Server) handleUILive(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		writeError(w, r, http.StatusUnauthorized, api.CodeAuth, "missing session", nil)
		return
	}
	raw := cookie.Value
	resolve := func(ctx context.Context) (*store.Token, error) {
		session, token, err := s.resolveUISession(ctx, raw)
		if err != nil {
			return nil, err
		}
		if session.Kind == "pending" {
			return nil, store.ErrAuth
		}
		return token, nil
	}
	token, err := resolve(r.Context())
	if err != nil {
		writeError(w, r, http.StatusUnauthorized, api.CodeAuth, "invalid or expired session", nil)
		return
	}
	viewer := uiViewer(token)
	if !sees(viewer) {
		writeError(w, r, http.StatusForbidden, api.CodePermission, "this session cannot read the admin UI", nil)
		return
	}
	if info := requestInfoFrom(r.Context()); info != nil {
		info.tokenID = token.ID
	}
	s.serveLive(w, r, viewer, func(ctx context.Context) (live.Viewer, error) {
		token, err := resolve(ctx)
		if err != nil {
			return live.Viewer{}, err
		}
		return uiViewer(token), nil
	})
}

// serveLive writes a stream of live invalidations as Server-Sent Events
// until the client goes, the hub closes or the credential no longer allows
// it. It starts with what the client missed since its Last-Event-ID (or
// ?since=), or a reset, then a ready event.
func (s *Server) serveLive(w http.ResponseWriter, r *http.Request, viewer live.Viewer, check func(context.Context) (live.Viewer, error)) {
	since := r.Header.Get("Last-Event-ID")
	if since == "" {
		since = r.URL.Query().Get("since")
	}
	stream, err := s.live.Subscribe(viewer, since)
	switch {
	case errors.Is(err, live.ErrLimit):
		w.Header().Set("Retry-After", "30")
		writeError(w, r, http.StatusTooManyRequests, api.CodeRate, "too many open live streams", nil)
		return
	case err != nil:
		writeError(w, r, http.StatusServiceUnavailable, api.CodeUnavailable, "the server is shutting down", nil)
		return
	}
	defer stream.Close()

	ctx := r.Context()
	timing := s.liveTiming
	rc := http.NewResponseController(w)
	// A stream outlives the server's read and write timeouts. Without a read
	// deadline the connection's background read only ends the request when
	// the client goes; each write sets its own deadline instead.
	_ = rc.SetReadDeadline(time.Time{})
	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	var buf bytes.Buffer
	send := func() bool {
		_ = rc.SetWriteDeadline(time.Now().Add(timing.write))
		_, err := w.Write(buf.Bytes())
		buf.Reset()
		return err == nil && rc.Flush() == nil
	}
	buf.WriteString("retry: " + strconv.FormatInt(timing.retry.Milliseconds(), 10) + "\n\n")
	first := stream.Take()
	appendBatch(&buf, first)
	appendEvent(&buf, "ready", first.Position, "{}")
	if !send() {
		return
	}
	// recheck reauthenticates before anything is delivered; a credential
	// that lost access ends the stream with an auth event.
	recheck := func() bool {
		current, err := check(ctx)
		if err == nil && sees(current) {
			stream.SetViewer(current)
			return true
		}
		if err == nil || errors.Is(err, store.ErrAuth) {
			appendEvent(&buf, "auth", "", "{}")
			_ = send()
		}
		return false
	}

	heartbeat := time.NewTicker(timing.heartbeat)
	defer heartbeat.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stream.Done():
			return
		case <-heartbeat.C:
			if !recheck() {
				return
			}
			buf.WriteString(": ping\n\n")
			if !send() {
				return
			}
			continue
		case <-stream.Wake():
		}
		if wait := timing.interval - time.Since(last); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-stream.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		if !recheck() {
			return
		}
		batch := stream.Take()
		if batch.Empty() {
			continue
		}
		appendBatch(&buf, batch)
		if !send() {
			return
		}
		last = time.Now()
	}
}

// appendBatch writes a batch as events, each with the batch's position as
// its id, so a reconnect resumes after the whole batch.
func appendBatch(buf *bytes.Buffer, b live.Batch) {
	if b.Reset {
		appendEvent(buf, "reset", b.Position, "{}")
		return
	}
	if b.Cursor > 0 {
		appendEvent(buf, "sync", b.Position, `{"cursor":`+strconv.FormatInt(b.Cursor, 10)+`}`)
	}
	if b.AllChanges {
		appendEvent(buf, "change", b.Position, "{}")
	}
	for _, id := range b.Changes {
		data, _ := json.Marshal(map[string]string{"id": id})
		appendEvent(buf, "change", b.Position, string(data))
	}
	if b.Backup {
		appendEvent(buf, "backup", b.Position, "{}")
	}
}

func appendEvent(buf *bytes.Buffer, name, id, data string) {
	buf.WriteString("event: " + name + "\n")
	if id != "" {
		buf.WriteString("id: " + id + "\n")
	}
	buf.WriteString("data: " + data + "\n\n")
}

// handleUIEntryRev answers an entry's current revision and status, so an open
// entry page or editor can tell whether its entry changed without reading
// the whole page.
func (s *Server) handleUIEntryRev(w http.ResponseWriter, r *http.Request) {
	entry, err := s.store.Entry(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, r, http.StatusNotFound, api.CodeExists, "entry not found", nil)
		return
	}
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": entry.ID, "rev": entry.Rev, "status": string(entry.Status)})
}

// livePositionKey carries the live position a page took before it read
// anything, for the shell to hand to the page's stream.
type livePositionKey struct{}

func livePositionFrom(ctx context.Context) string {
	position, _ := ctx.Value(livePositionKey{}).(string)
	return position
}
