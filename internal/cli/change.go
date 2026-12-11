package cli

import (
	"strconv"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func changeGetCommand() *Command {
	return &Command{
		Name:    "change get",
		Summary: "Read staged and applied changes with their diff and checks",
		Usage:   "change get [<id>...] [--status <status>]... [--limit <n>] [--diff|--checks] [--wait]",
		Output:  "records",
		Roles:   []string{"source"},
		Args:    CompleteChange,
		Flags: []Flag{
			{Name: "status", Value: "<status>", Help: "Only changes in this state; repeatable", Repeat: true, Complete: CompleteStatus},
			{Name: "limit", Value: "<n>", Help: "At most this many changes (50 by default, at most 500)"},
			{Name: "diff", Help: "On a terminal, show only one change's diff"},
			{Name: "checks", Help: "On a terminal, show only one change's checks"},
			{Name: "wait", Help: "Run a staged change's checks before printing it"},
		},
		Notes: "With no IDs, lists changes newest first. With IDs, prints each change; a terminal shows one change " +
			"with its diff and checks, and --diff or --checks show only that part. --wait runs a staged change's " +
			"checks first: staged and applied exit 0; failed, stale, rejected and withdrawn exit 1. Use change diff " +
			"for the diff alone and change apply to publish a staged change.",
		Run: runChangeGet,
	}
}

func runChangeGet(c *Context) int {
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
	for _, ch := range changes {
		if c.Out.Record(ch) != nil || c.Out.Broken() {
			break
		}
	}
	return ExitOK
}

// changeGetByName prints each named change. --wait checks a staged change
// first, so a change staged by an interrupted command can finish its checks.
func (c *Context) changeGetByName(statuses []string, limit int) int {
	wait := c.Flags.Bool("wait")
	failed := false
	for _, id := range c.Args {
		var ch *domain.Change
		var err error
		if wait {
			db, code := c.openLocalWrite()
			if db == nil {
				return code
			}
			service := c.localChangeService(db)
			ch, err = service.Check(c.Ctx, id)
			if err == nil {
				ch, err = service.Get(c.Ctx, id)
			}
			db.close()
		} else {
			db, code := c.openLocalRead()
			if db == nil {
				return code
			}
			ch, err = db.st.Change(c.Ctx, id)
			db.close()
		}
		if err != nil {
			c.Problem(*c.localProblem("change", id, err))
			failed = true
			continue
		}
		c.printChange(ch, "", c.Flags.Bool("diff"), c.Flags.Bool("checks"))
		if wait {
			switch ch.Status.Current() {
			case domain.ChangeStaged, domain.ChangeApplied:
			default:
				failed = true
			}
		}
	}
	if failed {
		return ExitProblems
	}
	return ExitOK
}

// statusFilter reads --status values, or a usage error. Legacy review states
// map to the current state, so an old store filter still works.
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
			out = append(out, string(domain.ChangeStatus(status).Current()))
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

// changeDiffRecord is the record `change diff` prints off a terminal.
type changeDiffRecord struct {
	Kind          string          `json:"kind"`
	SchemaVersion int             `json:"schema_version"`
	ChangeID      string          `json:"change_id"`
	Ops           []change.OpDiff `json:"ops"`
	Text          string          `json:"text"`
}

func changeDiffCommand() *Command {
	return &Command{
		Name:    "change diff",
		Summary: "Show a staged or applied change's diff",
		Usage:   "change diff <id>...",
		Output:  "records",
		Roles:   []string{"source"},
		Args:    CompleteChange,
		Notes: "Prints one kb-change-diff record per change with the structured before/after fields and a unified " +
			"text diff. On a terminal it shows the same fields as knowledgebase's change view. It writes nothing.",
		Run: runChangeDiff,
	}
}

func runChangeDiff(c *Context) int {
	if len(c.Args) == 0 {
		return c.Usage("name at least one change")
	}
	db, code := c.openLocalRead()
	if db == nil {
		return code
	}
	defer db.close()
	st := c.Out.Style()
	worst := ExitOK
	for _, id := range c.Args {
		ch, err := db.st.Change(c.Ctx, id)
		if err != nil {
			c.Problem(*c.localProblem("change", id, err))
			worst = ExitProblems
			continue
		}
		diff := change.BuildDiff(ch)
		if c.Out.Tables() {
			c.Out.Detail(func(rec map[string]any) string { return ChangeDiffDetail(st, rec) })
		}
		if err := c.Out.Record(changeDiffRecord{
			Kind: "kb-change-diff", SchemaVersion: domain.SchemaVersion,
			ChangeID: ch.ID, Ops: diff.Ops, Text: diff.Text,
		}); err != nil {
			return c.Fail(err)
		}
	}
	return worst
}

func changeValidateCommand() *Command {
	return &Command{
		Name:    "change validate",
		Summary: "Revalidate a staged change against the current database",
		Usage:   "change validate <id>...",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteChange,
		Notes: "Rechecks the change's structural rules, base revisions and links without running policy checks or " +
			"writing content. A moved base makes the change stale; any other structural failure makes it failed. " +
			"Nothing is published.",
		Run: runChangeValidate,
	}
}

func runChangeValidate(c *Context) int {
	return runChangeEach(c, func(c *Context, service *change.Service, id string) (*domain.Change, error) {
		return service.Validate(c.Ctx, id)
	})
}

func changeCheckCommand() *Command {
	return &Command{
		Name:    "change check",
		Summary: "Run a staged change's policy checks",
		Usage:   "change check <id>...",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteChange,
		Notes: "Validates the change, then runs the configured checks synchronously and stores the runs on it. " +
			"Nothing is published. A required check failure leaves the change failed and exits 1.",
		Run: runChangeCheck,
	}
}

func runChangeCheck(c *Context) int {
	return runChangeEach(c, func(c *Context, service *change.Service, id string) (*domain.Change, error) {
		return service.Check(c.Ctx, id)
	})
}

func changeApplyCommand() *Command {
	return &Command{
		Name:    "change apply",
		Summary: "Check and apply a staged change in one transaction",
		Usage:   "change apply <id>...",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteChange,
		Notes: "Validates the change and runs the checks again, then applies every op or none and writes revisions, " +
			"changelog and oplog rows in one transaction. A failing check, a stale base revision or an upstream " +
			"error writes nothing. Re-applying an applied change returns it unchanged.",
		Run: runChangeApply,
	}
}

func runChangeApply(c *Context) int {
	return runChangeEach(c, func(c *Context, service *change.Service, id string) (*domain.Change, error) {
		return service.Apply(c.Ctx, id)
	})
}

func changeUndoCommand() *Command {
	return &Command{
		Name:    "change undo",
		Summary: "Undo an applied change from the oplog",
		Usage:   "change undo [--message <text>] <id>...",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteChange,
		Flags: []Flag{
			{Name: "message", Value: "<text>", Help: "The inverse change's message"},
		},
		Notes: "Builds an inverse change from the applied change's oplog rows, validates and checks it, and applies " +
			"it atomically. Undo does not rewrite history: it is a new change and is itself reversible. It refuses " +
			"when an entry no longer matches the state the original change produced.",
		Run: runChangeUndo,
	}
}

func runChangeUndo(c *Context) int {
	message := strings.TrimSpace(c.Flags.String("message"))
	return runChangeEach(c, func(c *Context, service *change.Service, id string) (*domain.Change, error) {
		return service.Undo(c.Ctx, id, message, domain.Author{ID: localActor().ID, Name: localActor().Name})
	})
}

// runChangeEach runs one change action over every named change and prints
// each result, keeping the worst problem exit code.
func runChangeEach(c *Context, action func(*Context, *change.Service, string) (*domain.Change, error)) int {
	if len(c.Args) == 0 {
		return c.Usage("name at least one change")
	}
	db, code := c.openLocalWrite()
	if db == nil {
		return code
	}
	defer db.close()
	service := c.localChangeService(db)
	worst := ExitOK
	for _, id := range c.Args {
		ch, err := action(c, service, id)
		if ch != nil && (err == nil || ch.Status.Current() == domain.ChangeFailed) {
			c.printChange(ch, "", false, false)
		}
		if err != nil {
			code := c.localProblems(err)
			if code > worst {
				worst = code
			}
		}
	}
	return worst
}

// localChangeService builds the local change workflow over one open database.
// There is no background worker: a CLI invocation runs checks when it is
// asked to and exits.
func (c *Context) localChangeService(db *localDB) *change.Service {
	return change.NewService(db.st, nil).WithClock(c.Env.Now)
}
