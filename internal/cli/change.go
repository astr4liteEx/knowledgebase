package cli

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/client"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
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
		Summary: "Read your changes, the review queue, or one change with its diff and checks",
		Usage:   "change get [<id>...] [--review|--all] [--status <status>]... [--limit <n>] [--diff|--checks] [--wait]",
		Output:  "records",
		Roles:   []string{"source"},
		Args:    CompleteChange,
		Flags: []Flag{
			{Name: "review", Help: "The review queue: ready, blocked and failed changes"},
			{Name: "all", Help: "Every author's changes (admin)"},
			{Name: "status", Value: "<status>", Help: "Only changes in this state; repeatable", Repeat: true, Complete: CompleteStatus},
			{Name: "limit", Value: "<n>", Help: "At most this many changes (50 by default, at most 500)"},
			{Name: "diff", Help: "On a terminal, show only one change's diff"},
			{Name: "checks", Help: "On a terminal, show only one change's checks"},
			{Name: "wait", Help: "Poll the named changes until their checks finish"},
		},
		Notes: "With no IDs, lists your own changes newest first; --review is the queue a reviewer works through, and " +
			"--all is every author's changes (admin). With IDs, prints each change; a terminal shows one change with " +
			"its diff and checks, and --diff or --checks show only that part. A change the server does not know but " +
			"the cache does is printed as unknown, with its local draft kept. --wait polls each named change until it " +
			"is no longer pending, checking or approved: ready and applied exit 0, blocked, failed, rejected, " +
			"withdrawn and stale exit 1, and a wait that runs out is exit 3. Change commands need the server.",
		Run: runChangeGet,
	}
}

func runChangeGet(c *Context) int {
	if c.Flags.Bool("review") && c.Flags.Bool("all") {
		return c.Usage("--review and --all select different lists")
	}
	if (c.Flags.Bool("diff") || c.Flags.Bool("checks")) && c.Flags.Bool("diff") && c.Flags.Bool("checks") {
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
	cl, code := c.changeClient()
	if cl == nil {
		return code
	}
	store := c.pendingStore(cl.BaseURL())
	defer store.close()
	if c.Flags.Bool("review") {
		if code := c.requireAnyScope(cl, "review", "admin"); code != ExitOK {
			return code
		}
		if len(statuses) == 0 {
			statuses = []string{"ready", "blocked", "failed"}
		}
	}
	if c.Flags.Bool("all") {
		if code := c.requireAnyScope(cl, "admin"); code != ExitOK {
			return code
		}
	}
	if len(c.Args) > 0 {
		failed := false
		for _, id := range c.Args {
			if c.Flags.Bool("wait") {
				diff, checks := c.Flags.Bool("diff"), c.Flags.Bool("checks")
				if code := waitChange(c, cl, store, id, func(change *domain.Change) {
					c.printChange(change, "", diff, checks)
				}); code != ExitOK {
					if code == ExitProblems {
						failed = true
						continue
					}
					return code
				}
				continue
			}
			change, text, code := c.fetchChange(cl, store, id)
			if code != ExitOK {
				if code == ExitProblems {
					failed = true
					continue
				}
				return code
			}
			c.printChange(change, text, c.Flags.Bool("diff"), c.Flags.Bool("checks"))
		}
		if failed {
			return ExitProblems
		}
		return ExitOK
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if len(statuses) > 0 {
		q.Set("status", strings.Join(statuses, ","))
	}
	if c.Flags.Bool("review") || c.Flags.Bool("all") {
		q.Set("all", "1")
	}
	var resp api.ChangesResponse
	if err := cl.Get(c.Ctx, "/changes", q, &resp); err != nil {
		return c.Report(err)
	}
	for i := range resp.Changes {
		store.update(&resp.Changes[i])
	}
	if len(resp.Changes) == 1 && c.Out.Tables() {
		st := c.Out.Style()
		c.Out.Detail(func(rec map[string]any) string { return ChangeDetail(st, rec) })
	}
	for i := range resp.Changes {
		if c.Out.Record(&resp.Changes[i]) != nil || c.Out.Broken() {
			break
		}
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
func (c *Context) printChange(change *domain.Change, textDiff string, diffOnly, checksOnly bool) {
	if change == nil {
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
			c.Out.Detail(func(rec map[string]any) string {
				if text := renderTextDiff(textDiff); text != "" {
					return ChangeDetailWithText(st, rec, text)
				}
				return ChangeDetail(st, rec)
			})
		}
	}
	_ = c.Out.Record(change)
}

// renderTextDiff is the server's unified diff, cleaned for a terminal.
func renderTextDiff(text string) string {
	return strings.TrimRight(cleanBlock(text), "\n")
}

// changeClient opens the API client for the change commands, which are
// online only.
func (c *Context) changeClient() (*client.Client, int) {
	if c.Offline {
		return nil, c.Fail(errors.New("change commands need the server, so they cannot run with --offline"))
	}
	cl, err := c.Client(true)
	if err != nil {
		return nil, c.Fail(err)
	}
	return cl, ExitOK
}

// requireAnyScope checks /me for one of the scopes the command needs.
func (c *Context) requireAnyScope(cl *client.Client, scopes ...string) int {
	me, err := cl.Me(c.Ctx)
	if err != nil {
		return c.Report(err)
	}
	for _, want := range scopes {
		for _, have := range me.Scopes {
			if have == want {
				return ExitOK
			}
		}
	}
	c.Problem(domain.Problem{
		Path: cl.BaseURL(), Rule: api.CodePermission, Level: domain.LevelError,
		Message: fmt.Sprintf("this token (%s, %s) needs the %s scope", me.Name, me.Role, strings.Join(scopes, " or ")),
	})
	return ExitProblems
}

// fetchChange reads one change, or prints the local draft of one the server
// no longer has. code is ExitOK, ExitProblems for an unknown change, or
// ExitFailed for the work.
func (c *Context) fetchChange(cl *client.Client, store *pendingStore, id string) (*domain.Change, string, int) {
	var resp api.ChangeDetailResponse
	err := cl.Get(c.Ctx, client.Path("changes", id), nil, &resp)
	if client.NotFound(err) {
		if local := store.get(id); local != nil {
			local.Status = domain.ChangeUnknown
			c.printChange(local, "", false, false)
			c.Diag.Notef("the server no longer has change %s; its local draft and diff are kept", id)
			return nil, "", ExitProblems
		}
		return nil, "", c.Report(err)
	}
	if err != nil {
		return nil, "", c.Report(err)
	}
	store.update(&resp.Change)
	return &resp.Change, resp.TextDiff, ExitOK
}

// waitChange polls one change until its checks finish and prints the last
// answer. It is shared by the write commands and knowledgebase change get.
func waitChange(c *Context, cl *client.Client, store *pendingStore, id string, print func(*domain.Change)) int {
	deadline := time.Now().Add(changeWaitTimeout)
	for {
		var resp api.ChangeDetailResponse
		err := cl.Get(c.Ctx, client.Path("changes", id), nil, &resp)
		if client.NotFound(err) {
			if local := store.get(id); local != nil {
				local.Status = domain.ChangeUnknown
				print(local)
				c.Diag.Notef("the server no longer has change %s; its local draft and diff are kept", id)
				return ExitProblems
			}
		}
		if err != nil {
			return c.Report(err)
		}
		store.update(&resp.Change)
		change := &resp.Change
		switch change.Status {
		case domain.ChangePending, domain.ChangeChecking, domain.ChangeApproved:
			if time.Now().After(deadline) {
				c.Diag.Errorf("change %s is still %s after %s; run knowledgebase change get %s to follow it",
					id, change.Status, changeWaitTimeout, id)
				return ExitFailed
			}
			time.Sleep(changePollInterval)
			continue
		}
		print(change)
		if change.Status == domain.ChangeReady || change.Status == domain.ChangeApplied {
			return ExitOK
		}
		return ExitProblems
	}
}

func changeWithdrawCommand() *Command {
	return &Command{
		Name:    "change withdraw",
		Summary: "Stop an open change you authored",
		Usage:   "change withdraw <id>",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteChange,
		Notes: "Withdraws a pending, checking, ready or blocked change before a decision. Rejected, withdrawn and " +
			"applied changes are final. The author is the only one who may withdraw.",
		Run: runChangeAction("withdraw", false),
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
			"fixed since. The change revalidates against the current type first. Needs the review scope.",
		Run: runChangeAction("recheck", false),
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
			"blocked or failed change needs --force and a reason instead. Needs the review scope.",
		Run: runChangeAction("approve", false),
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
			"submit a new change. Needs the review scope.",
		Run: runChangeAction("reject", true),
	}
}

func changeForceCommand() *Command {
	return &Command{
		Name:    "change force",
		Summary: "Apply a change without passing policy checks",
		Usage:   "change force <id>... --reason <text>",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteChange,
		Flags:   changeDecisionFlags(true),
		Notes: "Applies a pending, checking, ready, blocked or failed change after structural validation, without " +
			"passing policy checks. The reason is required and audited, the checks run afterwards, and their problems " +
			"are attached. Needs the force scope. A forced change can publish secrets; the admin UI says so.",
		Run: runChangeAction("force", true),
	}
}

// runChangeAction is the shared body of withdraw, recheck, approve, reject
// and force.
func runChangeAction(action string, reasonRequired bool) func(*Context) int {
	return func(c *Context) int {
		if len(c.Args) == 0 {
			return c.Usage("name at least one change")
		}
		reason := strings.TrimSpace(c.Flags.String("reason"))
		if reasonRequired && reason == "" {
			return c.Usage("--reason is required")
		}
		if !reasonRequired && c.Flags.Has("reason") {
			return c.Usage("--reason belongs with change reject and change force")
		}
		note := c.Flags.String("note")
		if action != "approve" && c.Flags.Has("note") {
			return c.Usage("--note belongs with change approve")
		}
		cl, code := c.changeClient()
		if cl == nil {
			return code
		}
		store := c.pendingStore(cl.BaseURL())
		defer store.close()
		worst := ExitOK
		for _, id := range c.Args {
			path := client.Path("changes", id, action)
			var out domain.Change
			var err error
			switch action {
			case "approve":
				err = cl.Post(c.Ctx, path, api.DecisionRequest{Note: note}, &out)
			case "reject", "force":
				err = cl.Post(c.Ctx, path, api.DecisionRequest{Reason: reason}, &out)
			default:
				err = cl.Post(c.Ctx, path, struct{}{}, &out)
			}
			if err != nil {
				if got := c.Report(err); got > worst {
					worst = got
				}
				continue
			}
			store.update(&out)
			c.printChange(&out, "", false, false)
		}
		return worst
	}
}
