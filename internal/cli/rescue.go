package cli

import (
	"github.com/astr4liteEx/knowledgebase/internal/rescue"
)

func changeRescueCommand() *Command {
	return &Command{
		Name:     "change rescue",
		Summary:  "Export pending drafts from an old client cache without changing it",
		Usage:    "change rescue --from <cache.sqlite>",
		Output:   "records",
		Roles:    []string{"source"},
		NoTables: true,
		Flags: []Flag{
			{Name: "from", Value: "<cache.sqlite>", Help: "The old client cache to read, read-only", Complete: CompleteFiles},
		},
		Notes: "Reads the pending_changes table of an old knowledgebase client cache and prints every draft as a " +
			"kb-change record. The cache is opened read-only: it is not migrated, imported or deleted, and the local " +
			"database is not opened. Rows that are not usable kb-change records become problems and the healthy drafts " +
			"still come out. Redirect the output to keep it before the old cache is ignored. See docs/solo-migration.md.",
		Run: runChangeRescue,
	}
}

func runChangeRescue(c *Context) int {
	if len(c.Args) > 0 {
		return c.Usage("change rescue takes no arguments")
	}
	from := c.Flags.String("from")
	if from == "" {
		return c.Usage("--from names the old cache database")
	}
	drafts, problems, err := rescue.PendingChanges(c.Ctx, from)
	if err != nil {
		return c.Fail(err)
	}
	for _, p := range problems {
		c.Problem(p)
	}
	for _, draft := range drafts {
		if err := c.Out.Raw(draft.Raw); err != nil {
			c.Diag.Errorf("write: %v", err)
			return ExitFailed
		}
		if c.Out.Broken() {
			break
		}
	}
	if len(problems) > 0 {
		return ExitProblems
	}
	return ExitOK
}
