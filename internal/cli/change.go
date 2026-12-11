package cli

import (
	"strconv"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// changeFlags are the decision commands' flags.
func changeDecisionFlags(reason bool) []Flag {
	flags := []Flag{{Name: "note", Value: "<text>", Help: "A note kept with the decision"}}
	if reason {
		flags = []Flag{{Name: "reason", Value: "<text>", Help: "Why; required"}}
	}
	return flags
}

func changeGetCommand() *Command {
	return &Command{
		Name:    "change get",
		Summary: "Read changes or one change with its diff and checks",
		Usage:   "change get [<id>...] [--review] [--status <status>]... [--limit <n>] [--diff|--checks] [--wait]",
		Output:  "records",
		Roles:   []string{"source"},
		Args:    CompleteChange,
		Flags: []Flag{
			{Name: "review", Help: "The review queue: ready, blocked and failed changes"},
			{Name: "all", Help: "Every author's changes (there is one local author)"},
			{Name: "status", Value: "<status>", Help: "Only changes in this state; repeatable", Repeat: true, Complete: CompleteStatus},
			{Name: "limit", Value: "<n>", Help: "At most this many changes (50 by default, at most 500)"},
			{Name: "diff", Help: "On a terminal, show only one change's diff"},
			{Name: "checks", Help: "On a terminal, show only one change's checks"},
			{Name: "wait", Help: "Run a pending change's checks before printing it"},
		},
		Notes: "With no IDs, lists changes newest first; --review is the queue of ready, blocked and failed changes. " +
			"With IDs, prints each change; a terminal shows one change with its diff and checks, and --diff or " +
			"--checks show only that part. --wait runs a pending or checking change's checks first, then prints the " +
			"result: ready and applied exit 0, blocked, failed, rejected, withdrawn and stale exit 1.",
		Run: runChangeGet,
	}
}

func runChangeGet(c *Context) int {
	if c.Flags.Bool("review") && c.Flags.Bool("all") {
		return c.Usage("--review and --all select different lists")
	}
	if c.Flags.Bool("diff") && c.Flags.Bool("checks") {
		return c.Usage("--diff and --checks show one or the other")
	}
	if (c.Flags.Bool("diff") || c.Flags.Bool("checks")) && len(c.Args) != 1 {
		return c.Usage("--diff and --checks need one change")
	}
	if c.Flags.Bool("wait") && len(c.Args) == 0 {
		return c.Usage("--wait needs the change to wait for")
	}
	statuses, code := c.statusFilter()
	if code != ExitOK {
		return code
	}
	limit := 50
	if c.Flags.Has("limit") {
		n, err := strconv.Atoi(c.Flags.String("limit"))
		if err != nil || n < 1 || n > 500 {
			return c.Usage("--limit takes a number from 1 to 500")
		}
		limit = n
	}
	if c.Flags.Bool("review") && len(statuses) == 0 {
		statuses = []string{"ready", "blocked", "failed"}
	}
	if len(c.Args) > 0 {
		return c.changeGetByName(statuses, limit)
	}
	db, code := c.openLocalRead()
	if db == nil {
		return code
	}
	defer db.close()
	changes, err := db.st.ListChanges(c.Ctx, store.ChangeFilter{Statuses: statuses, Limit: limit})
	if err != nil {
		return c.Fail(err)
	}
	if len(changes) == 1 && c.Out.Tables() {
		st := c.Out.Style()
		c.Out.Detail(func(rec map[string]any) string { return ChangeDetail(st, rec) })
	}
	for _, change := range changes {
		if c.Out.Record(change) != nil || c.Out.Broken() {
			break
		}
	}
	return ExitOK
}

// changeGetByName prints each named change. --wait processes a pending
// change first, so a change staged by an interrupted command can finish.
func (c *Context) changeGetByName(statuses []string, limit int) int {
	wait := c.Flags.Bool("wait")
	failed := false
	for _, id := range c.Args {
		var change *domain.Change
		var err error
		if wait {
			db, code := c.openLocalWrite()
			if db == nil {
				return code
			}
			service := c.localChangeService(db)
			if err := service.Process(c.Ctx, id); err != nil {
				db.close()
				return c.localProblems(err)
			}
			change, err = db.st.Change(c.Ctx, id)
			db.close()
		} else {
			db, code := c.openLocalRead()
			if db == nil {
				return code
			}
			change, err = db.st.Change(c.Ctx, id)
			db.close()
		}
		if err != nil {
			c.Problem(*c.localProblem("change", id, err))
			failed = true
			continue
		}
		c.printChange(change, "", c.Flags.Bool("diff"), c.Flags.Bool("checks"))
		switch change.Status {
		case domain.ChangeReady, domain.ChangeApplied:
		default:
			if wait {
				failed = true
			}
		}
	}
	if failed {
		return ExitProblems
	}
	return ExitOK
}

// statusFilter reads --status values, or a usage error.
func (c *Context) statusFilter() ([]string, int) {
	var out []string
	for _, raw := range c.Flags.Strings("status") {
		for _, status := range strings.Split(raw, ",") {
			status = strings.TrimSpace(status)
			if status == "" {
				continue
			}
			if !domain.ChangeStatus(status).Valid() {
				return nil, c.Usage("--status %s is not a change state", status)
			}
			out = append(out, status)
		}
	}
	return out, ExitOK
}

// printChange prints one change, with the terminal view when asked.
func (c *Context) printChange(ch *domain.Change, textDiff string, diffOnly, checksOnly bool) {
	if ch == nil {
		return
	}
	if c.Out.Tables() {
		st := c.Out.Style()
		switch {
		case diffOnly:
			c.Out.Detail(func(rec map[string]any) string { return ChangeDiffDetail(st, rec) })
		case checksOnly:
			c.Out.Detail(func(rec map[string]any) string { return ChangeChecksDetail(st, rec) })
		default:
			if textDiff == "" {
				textDiff = change.BuildDiff(ch).Text
			}
			c.Out.Detail(func(rec map[string]any) string {
				if text := renderTextDiff(textDiff); text != "" {
					return ChangeDetailWithText(st, rec, text)
				}
				return ChangeDetail(st, rec)
			})
		}
	}
	_ = c.Out.Record(ch)
}

// renderTextDiff is the change's unified diff, cleaned for a terminal.
func renderTextDiff(text string) string {
	return strings.TrimRight(cleanBlock(text), "\n")
}

func changeWithdrawCommand() *Command {
	return &Command{
		Name:    "change withdraw",
		Summary: "Stop an open change you authored",
		Usage:   "change withdraw <id>...",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteChange,
		Notes: "Withdraws a pending, checking, ready or blocked change before a decision. Rejected, withdrawn and " +
			"applied changes are final.",
		Run: runChangeAction("withdraw"),
	}
}

func changeRecheckCommand() *Command {
	return &Command{
		Name:    "change recheck",
		Summary: "Run a change's checks again",
		Usage:   "change recheck <id>...",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteChange,
		Notes: "Re-runs the checks for a change whose checks passed, blocked or failed, or whose configuration was " +
			"fixed since. The change revalidates against the current type first.",
		Run: runChangeAction("recheck"),
	}
}

func changeApproveCommand() *Command {
	return &Command{
		Name:    "change approve",
		Summary: "Approve a ready change and apply it",
		Usage:   "change approve <id>... [--note <text>]",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteChange,
		Flags:   changeDecisionFlags(false),
		Notes: "Approves a ready change and applies it in one transaction; a note is kept with the decision. A " +
			"blocked or failed change is not applied: recheck it or fix the content first.",
		Run: runChangeAction("approve"),
	}
}

func changeRejectCommand() *Command {
	return &Command{
		Name:    "change reject",
		Summary: "Reject a change with a reason",
		Usage:   "change reject <id>... --reason <text>",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteChange,
		Flags:   changeDecisionFlags(true),
		Notes: "Rejects a ready, blocked or failed change and records the reason; nothing is written. The author may " +
			"submit a new change.",
		Run: runChangeAction("reject"),
	}
}

// runChangeAction is the shared body of withdraw, recheck, approve and
// reject.
func runChangeAction(action string) func(*Context) int {
	return func(c *Context) int {
		if len(c.Args) == 0 {
			return c.Usage("name at least one change")
		}
		reason := strings.TrimSpace(c.Flags.String("reason"))
		if action == "reject" && reason == "" {
			return c.Usage("--reason is required")
		}
		if action != "reject" && c.Flags.Has("reason") {
			return c.Usage("--reason belongs with change reject")
		}
		note := c.Flags.String("note")
		if action != "approve" && c.Flags.Has("note") {
			return c.Usage("--note belongs with change approve")
		}
		db, code := c.openLocalWrite()
		if db == nil {
			return code
		}
		defer db.close()
		service := c.localChangeService(db)
		actor := localActor()
		worst := ExitOK
		for _, id := range c.Args {
			var out *domain.Change
			var err error
			reviewer := domain.Author{ID: actor.ID, Name: actor.Name}
			switch action {
			case "withdraw":
				err = service.Withdraw(c.Ctx, id, reviewer)
				if err == nil {
					out, err = service.Get(c.Ctx, id)
				}
			case "recheck":
				err = service.Recheck(c.Ctx, id)
				if err == nil {
					err = service.Process(c.Ctx, id)
				}
				if err == nil {
					out, err = service.Get(c.Ctx, id)
				}
			case "approve":
				out, err = service.Approve(c.Ctx, id, reviewer, note)
			case "reject":
				err = service.Reject(c.Ctx, id, reviewer, reason)
				if err == nil {
					out, err = service.Get(c.Ctx, id)
				}
			}
			if err != nil {
				code := c.localProblems(err)
				if code > worst {
					worst = code
				}
				continue
			}
			c.printChange(out, "", false, false)
		}
		return worst
	}
}

// localChangeService builds the local review service over one open database.
// It never starts background workers: a CLI invocation runs checks when it
// stages or rechecks a change and exits.
func (c *Context) localChangeService(db *localDB) *change.Service {
	return change.NewService(db.st, nil).WithClock(c.Env.Now)
}
