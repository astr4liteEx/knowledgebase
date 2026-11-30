package cli

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/astr4liteEx/kb/internal/api"
	"github.com/astr4liteEx/kb/internal/cache"
	"github.com/astr4liteEx/kb/internal/domain"
)

func syncCommand() *Command {
	return &Command{
		Name:    "sync",
		Summary: "Bring the cache up to date with the server",
		Usage:   "sync [--full] [--quiet]",
		Output:  "records",
		Roles:   []string{"source"},
		Flags: []Flag{
			{Name: "full", Help: "Empty the synced data and fetch everything again; pending changes stay"},
			{Name: "quiet", Help: "Print nothing when it works"},
		},
		Notes: "Fetches the types, key definitions and published entries that changed since the cache's cursor, and " +
			"the entries deleted since, in batches of 2,000; each batch is one transaction, so an interrupted sync " +
			"resumes where it stopped. Prints a kb-sync record with the counts and the new cursor. --full rebuilds " +
			"the cache, and is the way back from a damaged one: a cache SQLite cannot read is moved aside, not " +
			"deleted. A cache bound to another server is refused until kb cache clear. Sync needs the server, so " +
			"--offline refuses it.",
		Run: runSync,
	}
}

// syncBatch is how many rows kb asks for in one sync batch; tests lower it
// to sync in several.
var syncBatch = 2000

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
	serverURL := cl.BaseURL()
	ch, err := c.openForSync(cfg.Get("cache.path"), full)
	if err != nil {
		return c.Fail(err)
	}
	defer ch.Close()
	if err := ch.CheckServer(c.Ctx, serverURL); err != nil {
		return c.Fail(err)
	}
	info, err := cl.Info(c.Ctx)
	if err != nil {
		return c.Report(err)
	}
	state, err := ch.State(c.Ctx)
	if err != nil {
		return c.Fail(err)
	}
	cursor := state.Cursor
	if full {
		cursor = 0
	} else if cursor > info.Cursor {
		return c.Fail(fmt.Errorf("the cache is at cursor %d but %s is at %d: the server was restored or replaced; run kb sync --full",
			cursor, serverURL, info.Cursor))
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
			progress.end()
			return c.Report(err)
		}
		if batch.Cursor < cursor || (batch.More && batch.Cursor == cursor) {
			progress.end()
			return c.Fail(fmt.Errorf("%s answered sync since %d with cursor %d: it made no progress", serverURL, cursor, batch.Cursor))
		}
		counts, err := ch.ApplyBatch(c.Ctx, serverURL, &batch, reset)
		if err != nil {
			progress.end()
			return c.Fail(err)
		}
		total.Types += counts.Types
		total.Keys += counts.Keys
		total.Entries += counts.Entries
		total.Deleted += counts.Deleted
		cursor = batch.Cursor
		if !batch.More {
			break
		}
		progress.show(fmt.Sprintf("kb: syncing: cursor %d of %d", cursor, max(info.Cursor, cursor)))
	}
	progress.end()
	if err := ch.FinishSync(c.Ctx, c.Env.Now()); err != nil {
		return c.Fail(err)
	}
	if !c.Flags.Bool("quiet") {
		_ = c.Out.Record(domain.Sync{
			Kind: domain.KindSync, SchemaVersion: domain.SchemaVersion, Cursor: cursor, Full: full,
			Types: total.Types, Keys: total.Keys, Entries: total.Entries, Deleted: total.Deleted,
		})
	}
	return ExitOK
}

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
	c.Diag.Warnf("the cache was damaged (%v); it is now %s, and kb builds a new one", err, aside)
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
			"problem; kb sync --full rebuilds it. Works offline.",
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
			Message: msg + "; run kb sync --full to rebuild it"})
		return ExitProblems
	}
	ch, err := cache.OpenReadOnly(path, defaultCacheWait)
	switch {
	case errors.Is(err, cache.ErrNoCache):
		c.Diag.Notef("no cache at %s yet; kb sync or an online read makes it", path)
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

// defaultCacheWait is how long a cache command waits for another kb's lock.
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
			"quietly: when the cache holds any, kb asks on a terminal and needs --yes elsewhere, and says how many it " +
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
	fmt.Fprintf(c.Env.Stderr, "kb: %s [y/N] ", question)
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
