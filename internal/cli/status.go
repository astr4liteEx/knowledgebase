package cli

import (
	"errors"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/cache"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func statusCommand() *Command {
	return &Command{
		Name:    "status",
		Summary: "Show the server's health, the cache and the pending changes",
		Usage:   "status",
		Output:  "records",
		Roles:   []string{"source"},
		Notes: "Prints one kb-status record: the server URL, whether it answered and its version, API and record " +
			"schema; the cache's path, sync cursor and last sync; and how many of your changes are pending. It reads " +
			"the cache without changing it. With --offline the server is not asked and is shown unreachable. A " +
			"server that does not answer is shown too, and makes the exit code 3.",
		Run: runStatus,
	}
}

func runStatus(c *Context) int {
	if len(c.Args) > 0 {
		return c.Usage("status takes no arguments")
	}
	cfg, err := c.Config()
	if err != nil {
		return c.Fail(err)
	}
	rec := domain.Status{
		Kind: domain.KindStatus, SchemaVersion: domain.SchemaVersion,
		ServerURL: cfg.Get("server.url"), CachePath: cfg.Get("cache.path"),
	}
	code := ExitOK
	if ch, err := cache.OpenReadOnly(rec.CachePath, time.Second); err == nil {
		c.cacheStatus(ch, &rec)
		ch.Close()
	} else if !errors.Is(err, cache.ErrNoCache) {
		c.Diag.Warnf("%v", offlineCacheError(err))
	}
	switch {
	case c.Offline:
		rec.Error = "not asked: --offline"
	case rec.ServerURL == "":
		rec.Error = ErrNoServer.Error()
		c.Diag.Errorf("%v", ErrNoServer)
		code = ExitFailed
	default:
		cl, err := c.Client(false)
		if err == nil {
			info, ierr := cl.Info(c.Ctx)
			if err = ierr; err == nil {
				rec.Reachable = true
				rec.ServerVersion, rec.API, rec.ServerSchema = info.Version, info.API, info.SchemaVersion
				if !hasCapability(info.Capabilities, cache.SearchFTS5) {
					c.Diag.Warnf("%s has no FTS5: --query matches substrings with LIKE", rec.ServerURL)
				}
			}
		}
		if err != nil {
			rec.Error = err.Error()
			c.Diag.Errorf("%v", err)
			code = ExitFailed
		}
	}
	st := c.Out.Style()
	now, getenv := c.Env.Now(), c.Env.getenv
	c.Out.Detail(func(m map[string]any) string { return StatusDetail(st, m, now, getenv) })
	_ = c.Out.Record(rec)
	return code
}

// cacheStatus fills in the cache's part of a status record.
func (c *Context) cacheStatus(ch *cache.Cache, rec *domain.Status) {
	state, err := ch.State(c.Ctx)
	if err != nil {
		c.Diag.Warnf("%v", err)
		return
	}
	rec.Cursor = state.Cursor
	if !state.LastSync.IsZero() {
		rec.LastSync = state.LastSync.UTC().Format(time.RFC3339)
	}
	if rec.PendingChanges, err = ch.PendingCount(c.Ctx); err != nil {
		c.Diag.Warnf("%v", err)
	}
	if err := ch.CheckServer(c.Ctx, rec.ServerURL); err != nil {
		c.Diag.Warnf("%v", err)
	}
	if !ch.FTS() {
		c.Diag.Warnf("the cache has no FTS5: --offline --query matches substrings with LIKE")
	}
}

func hasCapability(list []string, name string) bool {
	for _, item := range list {
		if item == name {
			return true
		}
	}
	return false
}
