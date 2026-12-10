package cli

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/cache"
	"github.com/astr4liteEx/knowledgebase/internal/client"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func syncCommand() *Command {
	return &Command{
		Name:    "sync",
		Summary: "Bring the cache up to date with the server",
		Usage:   "sync [--full] [--quiet] [--watch]",
		Output:  "records",
		Roles:   []string{"source"},
		Flags: []Flag{
			{Name: "full", Help: "Empty the synced data and fetch everything again; pending changes stay"},
			{Name: "quiet", Help: "Print nothing when it works"},
			{Name: "watch", Help: "Keep the cache up to date as the server publishes changes, until interrupted"},
		},
		Notes: "Fetches the types, key definitions and published entries that changed since the cache's cursor, and " +
			"their deletions, in batches of 2,000; each batch is one transaction, so an interrupted sync " +
			"resumes where it stopped. Prints a kb-sync record with the counts and the new cursor. --full rebuilds " +
			"the cache; its later batches may include deletions, and it is not a single point-in-time snapshot. " +
			"It is the way back from a damaged cache: one SQLite cannot read is moved aside, not " +
			"deleted. A cache bound to another server is refused until knowledgebase cache clear. Sync needs the server, so " +
			"--offline refuses it.\n\n" +
			"--watch syncs once, as knowledgebase sync does and with its errors, then follows the server's live stream and " +
			"syncs again whenever the stream says published state changed and after every reconnect. The cursor, " +
			"not the stream, decides what is fetched, so a missed invalidation only delays a sync. It prints a " +
			"kb-sync record for the first sync and for each one that moves the cursor, one line at a time when " +
			"piped. A dropped stream or a failed sync is retried with a growing pause, up to a minute, with a note " +
			"on stderr; a lost token, a cache bound to another server or a server behind the cache ends it. " +
			"Interrupting it, or closing the reader of its output, ends it with exit 0; the cache keeps every batch " +
			"that committed. Several watchers may share a cache: its cursor never moves back. It needs a server " +
			"that offers live updates.",
		Run: runSync,
	}
}

// syncBatch is how many rows knowledgebase asks for in one sync batch; tests lower it
// to sync in several.
var syncBatch = 2000

// Watch pacing; tests shorten it.
var (
	// syncSettle gathers the invalidations of a burst into one sync.
	syncSettle = 100 * time.Millisecond
	// liveIdle ends a stream that sent nothing, heartbeats included, for
	// this long; the server sends one at least every 20 seconds.
	liveIdle = 75 * time.Second
	// watchRetry is the first pause after a failure; it doubles up to
	// watchRetryMax.
	watchRetry    = time.Second
	watchRetryMax = time.Minute
)

func runSync(c *Context) int {
	if len(c.Args) > 0 {
		return c.Usage("sync takes no arguments")
	}
	if c.Offline {
		return c.Fail(errors.New("sync needs the server, so it cannot run with --offline"))
	}
	full := c.Flags.Bool("full")
	cfg, err := c.Config()
	if err != nil {
		return c.Fail(err)
	}
	cl, err := c.Client(true)
	if err != nil {
		return c.Fail(err)
	}
	s := &syncer{c: c, cl: cl, serverURL: cl.BaseURL()}
	if s.ch, err = c.openForSync(cfg.Get("cache.path"), full); err != nil {
		return c.Fail(err)
	}
	defer s.ch.Close()
	if err := s.ch.CheckServer(c.Ctx, s.serverURL); err != nil {
		return c.Fail(err)
	}
	if c.Flags.Bool("watch") {
		return s.watch(full)
	}
	record, err := s.once(full)
	if err != nil {
		return c.Report(err)
	}
	if !c.Flags.Bool("quiet") {
		_ = c.Out.Record(record)
	}
	return ExitOK
}

// syncer syncs one cache with one server, once or watching.
type syncer struct {
	c               *Context
	cl              *client.Client
	ch              *cache.Cache
	serverURL       string
	warnedOldServer bool
}

// once brings the cache up to date and returns the kb-sync record.
func (s *syncer) once(full bool) (domain.Sync, error) {
	c, cl, ch, serverURL := s.c, s.cl, s.ch, s.serverURL
	info, err := cl.Info(c.Ctx)
	if err != nil {
		return domain.Sync{}, err
	}
	state, err := ch.State(c.Ctx)
	if err != nil {
		return domain.Sync{}, err
	}
	if state.DefinitionsNeedFullSync && !full {
		return domain.Sync{}, cache.ErrDefinitionsNeedFullSync
	}
	if !slices.Contains(info.Capabilities, api.CapabilityDefinitionTombstones) && !s.warnedOldServer {
		c.Diag.Warnf("%s does not report type or key deletions in incremental sync; upgrade the server or use knowledgebase sync --full", serverURL)
		s.warnedOldServer = true
	}
	cursor := state.Cursor
	if full {
		cursor = 0
	} else if cursor > info.Cursor {
		return domain.Sync{}, fmt.Errorf("the cache is at cursor %d but %s is at %d: the server was restored or replaced; run knowledgebase sync --full",
			cursor, serverURL, info.Cursor)
	}
	// Refresh the client's own changes before the entry batches: an applied
	// one stops overlaying now, and the batch just below brings the entry it
	// published; a change that applies during this sync stays pending until
	// the next one (.design/11-client-cache-and-sync.md).
	if store := c.pendingStore(serverURL); store != nil {
		defer store.close()
		if err := store.refresh(cl); err != nil {
			c.Diag.Warnf("not updating your pending changes: %v", err)
		}
	}
	var total cache.Counts
	// A progress line on a terminal once a sync takes more than one batch.
	progress := &progressLine{c: c, on: c.Env.StderrTTY}
	defer progress.end()
	for reset := full; ; reset = false {
		q := url.Values{"since": {strconv.FormatInt(cursor, 10)}, "limit": {strconv.Itoa(syncBatch)}}
		var batch api.SyncResponse
		if err := cl.Get(c.Ctx, "/sync", q, &batch); err != nil {
			return domain.Sync{}, err
		}
		if batch.Cursor < cursor || (batch.More && batch.Cursor == cursor) {
			return domain.Sync{}, fmt.Errorf("%s answered sync since %d with cursor %d: it made no progress", serverURL, cursor, batch.Cursor)
		}
		counts, err := ch.ApplyBatch(c.Ctx, serverURL, cursor, &batch, reset)
		if err != nil {
			return domain.Sync{}, err
		}
		total.Types += counts.Types
		total.Keys += counts.Keys
		total.Entries += counts.Entries
		total.Deleted += counts.Deleted
		cursor = batch.Cursor
		if !batch.More {
			break
		}
		progress.show(fmt.Sprintf("knowledgebase: syncing: cursor %d of %d", cursor, max(info.Cursor, cursor)))
	}
	progress.end()
	if err := ch.FinishSync(c.Ctx, c.Env.Now()); err != nil {
		return domain.Sync{}, err
	}
	return domain.Sync{
		Kind: domain.KindSync, SchemaVersion: domain.SchemaVersion, Cursor: cursor, Full: full,
		Types: total.Types, Keys: total.Keys, Entries: total.Entries, Deleted: total.Deleted,
	}, nil
}

// watch is knowledgebase sync --watch: one sync, then one more whenever the server's
// live stream says published state changed and after every reconnect,
// until interrupted.
func (s *syncer) watch(full bool) int {
	c := s.c
	ctx, stop := signal.NotifyContext(c.Ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	c.Ctx = ctx
	info, err := s.cl.Info(ctx)
	if err != nil {
		return s.ended(err)
	}
	if !slices.Contains(info.Capabilities, "live") {
		return c.Fail(fmt.Errorf("%s (knowledgebase-server %s) does not offer live updates; upgrade it, or run knowledgebase sync on a timer",
			s.serverURL, info.Version))
	}
	// The first sync fails as knowledgebase sync does: a wrong token, a cache bound to
	// another server or a server behind the cache end the watch at once.
	record, err := s.once(full)
	if err != nil {
		return s.ended(err)
	}
	w := &watcher{s: s, cursor: record.Cursor, pause: watchRetry}
	if !w.emit(record) {
		return ExitOK
	}
	for {
		stream, err := s.cl.Live(ctx, "", liveIdle)
		if err == nil {
			code, done := w.follow(stream)
			stream.Close()
			if done {
				return code
			}
			err = w.lost
		}
		if ctx.Err() != nil {
			return ExitOK
		}
		if !transient(err) {
			return s.ended(err)
		}
		if !w.retry(err) {
			return ExitOK
		}
	}
}

// ended reports what ended a watch; an interrupt is a normal end.
func (s *syncer) ended(err error) int {
	if s.c.Ctx.Err() != nil {
		return ExitOK
	}
	return s.c.Report(err)
}

// watcher is the state of one knowledgebase sync --watch.
type watcher struct {
	s      *syncer
	cursor int64
	pause  time.Duration
	// down is set while the stream is lost, so the note is written once
	// per outage and recovery is said when it ends. syncFailing does the
	// same for a sync that keeps failing while the stream is fine.
	down        bool
	syncFailing bool
	lost        error
}

// emit prints a kb-sync record, unless --quiet, and reports false once the
// reader of the output has gone.
func (w *watcher) emit(record domain.Sync) bool {
	c := w.s.c
	if !c.Flags.Bool("quiet") {
		_ = c.Out.Record(record)
		_ = c.Out.Flush()
	}
	return !c.Out.Broken()
}

// retry waits out a growing, jittered pause after the stream was lost,
// saying so once, and reports false when interrupted meanwhile.
func (w *watcher) retry(err error) bool {
	if !w.down {
		w.s.c.Diag.Notef("live updates interrupted: %v; retrying", err)
		w.down = true
	}
	return w.wait(err)
}

// wait pauses before trying again, honouring a server's Retry-After.
func (w *watcher) wait(err error) bool {
	c := w.s.c
	pause := w.pause
	var apiErr *client.Error
	if errors.As(err, &apiErr) && apiErr.RetryAfter > pause {
		pause = apiErr.RetryAfter
	}
	pause = pause/2 + time.Duration(rand.Int64N(int64(pause/2)+1))
	w.pause = min(w.pause*2, watchRetryMax)
	timer := time.NewTimer(pause)
	defer timer.Stop()
	select {
	case <-c.Ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// follow reads one stream. It syncs, once a burst has settled, after the
// stream starts and whenever it says published state changed. It returns
// done with an exit code when the watch is over, or not done, with lost
// set, when the stream should be opened again.
func (w *watcher) follow(stream *client.LiveStream) (code int, done bool) {
	c := w.s.c
	// Events and then the stream's end come in order on one channel, so a
	// final auth event is read before the end that follows it.
	type item struct {
		ev  client.LiveEvent
		err error
	}
	items := make(chan item)
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		for {
			ev, err := stream.Next()
			select {
			case items <- item{ev, err}:
			case <-quit:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	var settle <-chan time.Time
	for {
		select {
		case <-c.Ctx.Done():
			return ExitOK, true
		case it := <-items:
			if it.err != nil {
				if c.Ctx.Err() != nil {
					return ExitOK, true
				}
				w.lost = it.err
				if errors.Is(it.err, io.EOF) {
					w.lost = errStreamClosed
				}
				return 0, false
			}
			ev := it.ev
			switch ev.Name {
			case "ready":
				if w.down {
					c.Diag.Notef("live updates resumed")
					w.down = false
				}
				w.pause = watchRetry
				fallthrough
			case "reset", "sync":
				if settle == nil {
					settle = time.After(syncSettle)
				}
			case "auth":
				c.Problem(domain.Problem{Path: w.s.serverURL, Rule: api.CodeAuth, Level: domain.LevelError,
					Message: "the server ended the live stream: the token no longer has access; log in again with knowledgebase server login, or check KNOWLEDGEBASE_TOKEN"})
				return ExitProblems, true
			}
		case <-settle:
			settle = nil
			record, err := w.s.once(false)
			if err != nil {
				if c.Ctx.Err() != nil {
					return ExitOK, true
				}
				if !transient(err) {
					return w.s.ended(err), true
				}
				// The stream is fine; try the sync again after a pause.
				if !w.syncFailing {
					c.Diag.Notef("sync did not finish: %v; retrying", err)
					w.syncFailing = true
				}
				if !w.wait(err) {
					return ExitOK, true
				}
				settle = time.After(0)
				continue
			}
			if w.syncFailing {
				c.Diag.Notef("sync finished again")
				w.syncFailing = false
			}
			if w.down {
				c.Diag.Notef("live updates resumed")
				w.down = false
			}
			w.pause = watchRetry
			if record.Cursor == w.cursor {
				continue
			}
			w.cursor = record.Cursor
			if !w.emit(record) {
				return ExitOK, true
			}
		}
	}
}

// transient reports whether a watch should retry after err: the server or
// the network failed, the server is busy or restarting, the stream went
// quiet or another knowledgebase holds the cache. Anything else, such as a lost token
// or a cache bound to another server, ends the watch.
func transient(err error) bool {
	var netErr *client.NetError
	if errors.As(err, &netErr) {
		return true
	}
	var apiErr *client.Error
	if errors.As(err, &apiErr) {
		return apiErr.ExitCode() == ExitFailed
	}
	return errors.Is(err, cache.ErrBusy) || errors.Is(err, client.ErrLiveSilent) ||
		errors.Is(err, io.EOF) || errors.Is(err, errStreamClosed)
}

var errStreamClosed = errors.New("the server closed the live stream")

// progressLine is one line on a terminal's stderr, redrawn in place and
// wiped when the work ends, so the output that follows starts clean.
type progressLine struct {
	c     *Context
	on    bool
	width int
}

func (p *progressLine) show(text string) {
	if !p.on {
		return
	}
	text = Clean(text)
	fmt.Fprint(p.c.Env.Stderr, "\r"+pad(text, p.width))
	p.width = max(p.width, displayWidth(text))
}

func (p *progressLine) end() {
	if p.width > 0 {
		fmt.Fprint(p.c.Env.Stderr, "\r"+strings.Repeat(" ", p.width)+"\r")
		p.width = 0
	}
}

// openForSync opens the cache a sync writes. A full sync is the way back
// from a damaged cache: one SQLite cannot read, or whose quick check fails,
// is moved aside, with a warning naming where, and a new one is built.
func (c *Context) openForSync(path string, full bool) (*cache.Cache, error) {
	ch, err := cache.Open(path)
	if err == nil && full {
		var verdict string
		if verdict, err = ch.QuickCheck(c.Ctx); err == nil && verdict != "ok" {
			err = fmt.Errorf("%w: %s", cache.ErrCorrupt, headLine(verdict))
		}
		if err != nil {
			ch.Close()
		}
	}
	if err == nil {
		return ch, nil
	}
	if !errors.Is(err, cache.ErrCorrupt) {
		return nil, err
	}
	if !full {
		return nil, offlineCacheError(err)
	}
	aside, merr := cache.MoveAside(path, c.Env.Now())
	if merr != nil {
		return nil, merr
	}
	c.Diag.Warnf("the cache was damaged (%v); it is now %s, and knowledgebase builds a new one", err, aside)
	return cache.Open(path)
}

func headLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func cacheVerifyCommand() *Command {
	return &Command{
		Name:    "cache verify",
		Summary: "Check the cache's integrity and count what it holds",
		Usage:   "cache verify",
		Output:  "records",
		Roles:   []string{"source"},
		Notes: "Runs SQLite's integrity check on the cache without changing it, and prints a kb-cache record: its " +
			"path, the server it is bound to, the sync cursor and last sync, how it searches, and how many types, " +
			"key definitions, entries, tombstones, revisions and pending changes it holds. A damaged cache is a " +
			"problem; knowledgebase sync --full rebuilds it. Works offline.",
		Run: runCacheVerify,
	}
}

func runCacheVerify(c *Context) int {
	if len(c.Args) > 0 {
		return c.Usage("cache verify takes no arguments")
	}
	cfg, err := c.Config()
	if err != nil {
		return c.Fail(err)
	}
	path := cfg.Get("cache.path")
	damaged := func(msg string) int {
		c.Problem(domain.Problem{Path: path, Rule: RuleCache, Level: domain.LevelError,
			Message: msg + "; run knowledgebase sync --full to rebuild it"})
		return ExitProblems
	}
	ch, err := cache.OpenReadOnly(path, defaultCacheWait)
	switch {
	case errors.Is(err, cache.ErrNoCache):
		c.Diag.Notef("no cache at %s yet; knowledgebase sync or an online read makes it", path)
		return ExitOK
	case errors.Is(err, cache.ErrCorrupt):
		return damaged(err.Error())
	case err != nil:
		return c.Fail(err)
	}
	defer ch.Close()
	verdict, err := ch.Verify(c.Ctx)
	if errors.Is(err, cache.ErrCorrupt) {
		return damaged(err.Error())
	}
	if err != nil {
		return c.Fail(err)
	}
	info, err := ch.Info(c.Ctx)
	if errors.Is(err, cache.ErrCorrupt) {
		return damaged(err.Error())
	}
	if err != nil {
		return c.Fail(err)
	}
	info.Integrity = verdict
	if err := ch.CheckServer(c.Ctx, cfg.Get("server.url")); err != nil {
		c.Diag.Warnf("%v", err)
	}
	_ = c.Out.Record(info)
	if verdict != "ok" {
		return damaged("integrity check: " + headLine(verdict))
	}
	return ExitOK
}

// defaultCacheWait is how long a cache command waits for another knowledgebase's lock.
const defaultCacheWait = 5 * time.Second

func cacheClearCommand() *Command {
	return &Command{
		Name:    "cache clear",
		Summary: "Empty the cache",
		Usage:   "cache clear [--yes]",
		Output:  "records",
		Flags: []Flag{
			{Name: "yes", Help: "Delete the local changes too, without asking"},
		},
		Notes: "Removes the cached types, key definitions, entries and history, the sync cursor and the server the " +
			"cache is bound to, and prints the kb-cache record of the empty cache. Pending changes are never lost " +
			"quietly: when the cache holds any, knowledgebase asks on a terminal and needs --yes elsewhere, and says how many it " +
			"deleted. Clear a cache before using it with another server. Works offline.",
		Run: runCacheClear,
	}
}

func runCacheClear(c *Context) int {
	if len(c.Args) > 0 {
		return c.Usage("cache clear takes no arguments")
	}
	cfg, err := c.Config()
	if err != nil {
		return c.Fail(err)
	}
	ch, err := cache.OpenExisting(cfg.Get("cache.path"))
	if errors.Is(err, cache.ErrNoCache) {
		c.Diag.Notef("no cache at %s: nothing to clear", cfg.Get("cache.path"))
		return ExitOK
	}
	if err != nil {
		return c.Fail(offlineCacheError(err))
	}
	defer ch.Close()
	pending, err := ch.LocalChangeCount(c.Ctx)
	if err != nil {
		return c.Fail(err)
	}
	if pending > 0 && !c.Flags.Bool("yes") {
		question := fmt.Sprintf("the cache holds %d local %s (open or finished); delete %s with it?", pending, plural(pending, "change"), pronoun(pending))
		ok, asked := c.confirm(question)
		if !asked {
			return c.Usage("the cache holds %d local %s: pass --yes to delete %s too", pending, plural(pending, "change"), pronoun(pending))
		}
		if !ok {
			c.Diag.Errorf("cache not cleared")
			return ExitProblems
		}
	}
	cleared, err := ch.Clear(c.Ctx, pending > 0)
	if err != nil {
		return c.Fail(err)
	}
	info, err := ch.Info(c.Ctx)
	if err != nil {
		return c.Fail(err)
	}
	msg := fmt.Sprintf("cleared %d %s, %d %s, %d %s and %d %s",
		cleared.Entries, plural(cleared.Entries, "entry"), cleared.Types, plural(cleared.Types, "type"),
		cleared.Keys, plural(cleared.Keys, "key definition"), cleared.Revisions, plural(cleared.Revisions, "revision"))
	if cleared.PendingChanges > 0 {
		msg += fmt.Sprintf("; deleted %d local %s", cleared.PendingChanges, plural(cleared.PendingChanges, "change"))
	}
	c.Diag.Notef("%s", msg)
	_ = c.Out.Record(info)
	return ExitOK
}

func pronoun(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// confirm asks a yes/no question when stdin and stderr are terminals, as
// cli-tools §10 asks before destroying. asked is false off a terminal,
// where the command needs --yes instead.
func (c *Context) confirm(question string) (ok, asked bool) {
	if !c.Env.StdinTTY || !c.Env.StderrTTY {
		return false, false
	}
	fmt.Fprintf(c.Env.Stderr, "knowledgebase: %s [y/N] ", question)
	answer, err := readAnswer(c.Env.Stdin)
	if err != nil {
		fmt.Fprintln(c.Env.Stderr)
		return false, true
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes", true
}

// readAnswer reads one line, a byte at a time so nothing after it is taken.
func readAnswer(r io.Reader) (string, error) {
	var b strings.Builder
	buf := make([]byte, 1)
	for b.Len() < 1024 {
		n, err := r.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				return b.String(), nil
			}
			b.WriteByte(buf[0])
		}
		if err != nil {
			if b.Len() > 0 && errors.Is(err, io.EOF) {
				return b.String(), nil
			}
			return "", err
		}
	}
	return b.String(), nil
}
