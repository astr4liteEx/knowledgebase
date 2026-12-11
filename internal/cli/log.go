package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func logCommand() *Command {
	return &Command{
		Name:    "log",
		Summary: "Print the changelog of applied changes, newest first",
		Usage:   "log [--since <seq|time>] [--until <time>] [--entry <id|slug>] [--type <type>] [--limit <n>]",
		Output:  "records",
		Roles:   []string{"source"},
		Flags: []Flag{
			{Name: "since", Value: "<seq|time>", Help: "From this sequence number, or this time: 2026-11-28, an RFC 3339 time, or 24h or 7d ago"},
			{Name: "until", Value: "<time>", Help: "Up to this time, in the same forms"},
			{Name: "entry", Value: "<id|slug>", Help: "Changes to this entry", Complete: CompleteEntry},
			{Name: "type", Value: "<type>", Help: "Changes to entries of this type", Complete: CompleteType},
			{Name: "limit", Value: "<n>", Help: "At most this many rows (100 by default, at most 1000)"},
		},
		Notes: "Prints a kb-log record per entry an applied change touched: its sequence, time, author, action, " +
			"entry and the change's message. The bounds are inclusive. The changelog is local.",
		Run: runLog,
	}
}

func runLog(c *Context) int {
	if len(c.Args) > 0 {
		return c.Usage("log takes no arguments")
	}
	filter := store.ChangelogFilter{}
	now := c.Env.Now()
	if since := c.Flags.String("since"); since != "" {
		if seq, err := strconv.ParseInt(since, 10, 64); err == nil {
			if seq < 0 {
				return c.Usage("--since takes a sequence number from 0, or a time")
			}
			filter.SinceSeq = seq
		} else {
			t, err := parseWhen(since, now)
			if err != nil {
				return c.Usage("--since: %v", err)
			}
			filter.SinceTime = t
		}
	}
	if until := c.Flags.String("until"); until != "" {
		t, err := parseWhen(until, now)
		if err != nil {
			return c.Usage("--until: %v", err)
		}
		filter.UntilTime = t
	}
	filter.Entry = c.Flags.String("entry")
	filter.Type = c.Flags.String("type")
	if c.Flags.Has("limit") {
		n, err := strconv.Atoi(c.Flags.String("limit"))
		if err != nil || n < 1 || n > 1000 {
			return c.Usage("--limit takes a number from 1 to 1000")
		}
		filter.Limit = n
	}
	db, code := c.openLocalRead()
	if db == nil {
		return code
	}
	defer db.close()
	rows, err := db.st.Changelog(c.Ctx, filter)
	if err != nil {
		return c.Fail(err)
	}
	for _, row := range rows {
		if c.Out.Record(row) != nil || c.Out.Broken() {
			break
		}
	}
	return ExitOK
}

// parseWhen reads a time as knowledgebase log takes one: an RFC 3339 time, a date
// (midnight UTC), or a duration ago, such as 30m, 24h, 7d or 2w. The answer
// is UTC RFC 3339, as the changelog keeps its times.
func parseWhen(s string, now time.Time) (string, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC().Format(time.RFC3339), nil
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return t.UTC().Format(time.RFC3339), nil
	}
	d, err := parseAgo(s)
	if err != nil || d <= 0 {
		return "", fmt.Errorf("%q is not a time such as 2026-11-28, 2026-11-28T12:00:00Z, 24h or 7d", s)
	}
	return now.Add(-d).UTC().Format(time.RFC3339), nil
}

// parseAgo reads a duration, with d for days and w for weeks as well as Go's
// units.
func parseAgo(s string) (time.Duration, error) {
	for suffix, unit := range map[string]time.Duration{"d": 24 * time.Hour, "w": 7 * 24 * time.Hour} {
		if n, ok := strings.CutSuffix(s, suffix); ok {
			v, err := strconv.ParseFloat(n, 64)
			if err != nil {
				return 0, err
			}
			return time.Duration(v * float64(unit)), nil
		}
	}
	return time.ParseDuration(s)
}
