package cli

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func statusCommand() *Command {
	return &Command{
		Name:    "status",
		Summary: "Show the local database and its open changes",
		Usage:   "status",
		Output:  "records",
		Roles:   []string{"source"},
		Notes: "Prints one kb-status record: the local database's path, whether it exists, its record counts and " +
			"how many changes are still open. It reads the database without changing it.",
		Run: runStatus,
	}
}

func runStatus(c *Context) int {
	if len(c.Args) > 0 {
		return c.Usage("status takes no arguments")
	}
	dir, _, err := c.localDataDir()
	if err != nil {
		return c.Fail(err)
	}
	path := filepath.Join(dir, localDatabaseName)
	rec := domain.Status{
		Kind: domain.KindStatus, SchemaVersion: domain.SchemaVersion,
		CachePath: path,
	}
	if _, statErr := os.Stat(path); errors.Is(statErr, os.ErrNotExist) {
		rec.Error = "no local database yet"
		_ = c.Out.Record(rec)
		return ExitOK
	} else if statErr != nil {
		return c.Fail(statErr)
	}
	db, code := c.openLocalRead()
	if db == nil {
		return code
	}
	defer db.close()
	rec.Reachable = true
	counts, err := db.st.Counts(c.Ctx)
	if err != nil {
		return c.Fail(err)
	}
	rec.Cursor = counts.Cursor
	open, err := db.st.ListChanges(c.Ctx, store.ChangeFilter{
		Statuses: []string{"pending", "checking", "ready", "blocked", "failed", "approved"}, Limit: 500,
	})
	if err != nil {
		return c.Fail(err)
	}
	rec.PendingChanges = len(open)
	st := c.Out.Style()
	now, getenv := c.Env.Now(), c.Env.getenv
	c.Out.Detail(func(m map[string]any) string { return StatusDetail(st, m, now, getenv) })
	_ = c.Out.Record(rec)
	return ExitOK
}
