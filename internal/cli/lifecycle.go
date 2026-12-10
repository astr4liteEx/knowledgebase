package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/client"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/jsonl"
)

// A long list of models outruns the source's rate limit, so knowledgebase waits as the
// server says and goes on, rather than leaving the list half done. A longer
// wait than lifecycleMaxWait, or a limit that does not clear, ends the command
// instead. A wait under lifecycleQuietWait is not worth a line.
const (
	lifecycleMaxWait   = 2 * time.Minute
	lifecycleQuietWait = 5 * time.Second
	lifecycleMaxTries  = 4
)

// lifecyclePause waits out a rate limit; tests replace it.
var lifecyclePause = func(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func lifecycleGetCommand() *Command {
	return &Command{
		Name:    "lifecycle get",
		Summary: "Look up hardware and software lifecycle evidence",
		Usage:   "lifecycle get [--vendor <vendor>] [<model>...] | knowledgebase lifecycle get --queries-jsonl",
		Input:   "records",
		Output:  "records",
		Roles:   []string{"source"},
		Flags: []Flag{
			{Name: "vendor", Value: "<vendor>", Help: "Only this vendor's products, such as cisco or \"Palo Alto\""},
			{Name: "queries-jsonl", Help: "Read structured hardware and software queries as JSON Lines"},
		},
		Notes: "Prints a kb-lifecycle record per product: its status, the dates its vendor published, and where they " +
			"come from. Name product IDs or models, quoting one with spaces, or pipe them in, one per line; a line " +
			"that is a JSON string is decoded, so `jq .model` works without -r.\n\n" +
			"The server answers from its cache and asks eol.network only for what it does not have or has had for a " +
			"week. The server's operator turns this on. eol.network receives the models you ask for, so never ask " +
			"for a host name, an address or anything else that identifies a network.\n\n" +
			"A record's match is exact when the product ID is the one you named. Otherwise it is similar: up to 50 " +
			"products the search found, which can have other dates, and a warning. A model with no record is a " +
			"warning too, and is not proof of support: eol.network mostly lists products whose end is announced. " +
			"--strict makes both exit 1. eol.network is a community service; confirm a date in the vendor's notice, " +
			"which the page at the record's source.url links to, before you rely on it.\n\n" +
			"When the limit on requests to eol.network is reached, knowledgebase says so, waits and goes on. There is no " +
			"--offline mode: the cache is the server's.\n\n" +
			"With --queries-jsonl, read kb-lifecycle-query records from stdin and emit one kb-lifecycle-answer per line, " +
			"including duplicates and failures. IDs stay in the client. Software uses the separately enabled " +
			"endoflife.date dataset; see docs/lifecycle.md for the schemas, matching limits and privacy contract.",
		Run: runLifecycleGet,
	}
}

// lifecycleQuery is one model asked for and where it was named.
type lifecycleQuery struct {
	text string
	path string
	line int
}

func runLifecycleGet(c *Context) int {
	if c.Flags.Bool("queries-jsonl") {
		return runLifecycleStructured(c)
	}
	if len(c.Args) == 0 && c.Env.StdinTTY {
		return c.Usage("no model: name one, or pipe them in, one per line")
	}
	if c.Flags.Has("vendor") && strings.TrimSpace(c.Flags.String("vendor")) == "" {
		return c.Usage("--vendor needs a vendor's name")
	}
	if c.Offline {
		return c.Fail(errors.New("lifecycle get reads the server's cache, and has no --offline mode"))
	}
	cl, err := c.Client(true)
	if err != nil {
		return c.Fail(err)
	}
	queries, code := c.lifecycleQueries(cl.BaseURL())
	if code != ExitOK {
		return code
	}
	c.Out.Detail(func(rec map[string]any) string { return LifecycleDetail(c.Out.Style(), rec) })
	failed, shown := false, 0
	for i, q := range queries {
		resp, err := c.lifecycle(cl, q.text)
		var apiErr *client.Error
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusBadRequest {
			// This model is at fault; the others may be fine.
			c.Problem(domain.Problem{Path: q.path, Line: q.line, Rule: apiErr.Code, Level: domain.LevelError,
				Message: fmt.Sprintf("%q: %s", q.text, apiErr.Message)})
			failed = true
			continue
		}
		if err != nil {
			if i > 0 {
				c.Diag.Notef("stopped after %d of %d models", i, len(queries))
			}
			if client.NotFound(err) {
				return c.Fail(fmt.Errorf("%s does not offer lifecycle lookups: its operator can turn them on, or may need to upgrade it", cl.BaseURL()))
			}
			return c.Report(err)
		}
		c.noteLifecycle(q, resp)
		for _, rec := range resp.Records {
			if c.Out.Record(rec) != nil || c.Out.Broken() {
				return ExitOK
			}
			shown++
		}
	}
	if shown > 0 && c.Out.Tables() {
		c.Diag.Notef("dates are from %s; the vendor's own notice is the authority", domain.LifecycleSourceName)
	}
	if failed {
		return ExitProblems
	}
	return ExitOK
}

// lifecycleQueries are the models named, or stdin's lines, each once and in
// order. The source ignores case, so a model in another case is the same one.
func (c *Context) lifecycleQueries(server string) ([]lifecycleQuery, int) {
	var all []lifecycleQuery
	for _, arg := range c.Args {
		all = append(all, lifecycleQuery{text: arg, path: server})
	}
	failed := false
	if len(c.Args) == 0 {
		reader := jsonl.NewReader(c.Env.Stdin)
		determined := false
		var leadingProblems []int
		reportLeading := func() {
			for _, lineNo := range leadingProblems {
				c.matchNonScalar("-", lineNo, "", map[string]any{})
				failed = true
			}
			leadingProblems = nil
		}
		for {
			line, err := reader.NextRaw()
			if errors.Is(err, io.EOF) {
				break
			}
			var malformed *jsonl.LineError
			if errors.As(err, &malformed) {
				c.Problem(domain.Problem{Path: "-", Line: malformed.Line, Rule: domain.RuleLimit, Level: domain.LevelError,
					Message: "the input line exceeds 16 MiB"})
				return nil, ExitProblems
			}
			if err != nil {
				return nil, c.Fail(fmt.Errorf("read stdin: %w", err))
			}
			raw := string(line.Raw)
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			if !determined {
				if strings.HasPrefix(trimmed, "{") {
					record, err := decodeMatchRecord(raw)
					if err == nil && record["kind"] == domain.KindProblem {
						leadingProblems = append(leadingProblems, line.Number)
						continue
					}
					// Never send a record's extra members to the source.
					c.Problem(domain.Problem{Path: "-", Line: 1, Rule: domain.RuleInput, Level: domain.LevelError,
						Message: "the input is JSON records; pick the model out with jq first, such as jq .model"})
					return nil, ExitProblems
				}
				determined = true
				reportLeading()
			}
			text, value, nonScalar := c.matchValueLine(raw)
			if nonScalar {
				c.matchNonScalar("-", line.Number, "", value)
				failed = true
				continue
			}
			all = append(all, lifecycleQuery{text: text, path: "-", line: line.Number})
		}
		reportLeading()
	}
	if failed {
		return nil, ExitProblems
	}
	seen := map[string]bool{}
	var queries []lifecycleQuery
	for _, q := range all {
		q.text = strings.Join(strings.Fields(q.text), " ")
		key := strings.ToLower(q.text)
		if (q.text == "" && len(c.Args) == 0) || seen[key] {
			continue
		}
		seen[key] = true
		queries = append(queries, q)
	}
	return queries, ExitOK
}

// lifecycle asks the server about one model, waiting out a rate limit: the
// server's own, or the source's, which the server keeps to.
func (c *Context) lifecycle(cl *client.Client, text string) (*api.LifecycleResponse, error) {
	params := url.Values{"q": {text}}
	if vendor := c.Flags.String("vendor"); vendor != "" {
		params.Set("vendor", vendor)
	}
	for try := 1; ; try++ {
		var resp api.LifecycleResponse
		err := cl.Get(c.Ctx, "/lifecycle", params, &resp)
		var apiErr *client.Error
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests ||
			try == lifecycleMaxTries || apiErr.RetryAfter > lifecycleMaxWait {
			return &resp, err
		}
		// The server rounds a wait of less than half a second to none.
		wait := max(apiErr.RetryAfter, time.Second)
		if wait >= lifecycleQuietWait {
			c.Diag.Notef("%s; going on in %s", apiErr.Message, wait)
		}
		if err := lifecyclePause(c.Ctx, wait); err != nil {
			return nil, err
		}
	}
}

// noteLifecycle warns about an answer that is easy to read too much into.
func (c *Context) noteLifecycle(q lifecycleQuery, resp *api.LifecycleResponse) {
	if resp.Stale {
		c.Diag.Warnf("%q: %s could not be asked again; this answer is from %.10s", q.text, domain.LifecycleSourceName, resp.FetchedAt)
	}
	n := len(resp.Records)
	switch {
	case n == 0:
		c.Problem(domain.Problem{Path: q.path, Line: q.line, Rule: domain.RuleExists, Level: domain.LevelWarning,
			Message: fmt.Sprintf("%s has no record of %q, which does not mean it is supported", domain.LifecycleSourceName, q.text)})
	case resp.Records[0].Match == domain.LifecycleExact:
	case n < resp.Total:
		c.Diag.Warnf("no exact match for %q: the first %d of %d similar products follow, and their dates may differ; name the model more fully", q.text, n, resp.Total)
	default:
		c.Diag.Warnf("no exact match for %q: %d similar %s, whose dates may differ", q.text, n, verbFor(n, "product follows", "products follow"))
	}
}

// LifecycleDetail is the terminal view of one kb-lifecycle record: the
// product, its status and dates, and the notice they come from.
func LifecycleDetail(st Style, rec map[string]any) string {
	d := NewDetail(st)
	d.Title(render(rec["product_id"]))
	vendor := render(rec["vendor_name"])
	if vendor == "" {
		vendor = render(rec["vendor"])
	}
	similar := ""
	if render(rec["match"]) == string(domain.LifecycleSimilar) {
		similar = Clean("similar to " + render(rec["query"]))
	}
	d.Meta(Clean(vendor), Clean(render(rec["product_type"])), st.Status(render(rec["status"])), similar)
	d.Text(render(rec["name"]))
	d.Blank()
	d.Field("announced", render(rec["announced"]))
	d.Field("end of sale", render(rec["end_of_sale"]))
	d.Field("end of software maintenance", render(rec["end_of_software_maintenance"]))
	d.Field("end of security support", render(rec["end_of_security_support"]))
	d.Field("end of support", render(rec["end_of_support"]))
	d.Field("replacement", render(rec["replacement"]))
	if notes := render(rec["notes"]); notes != "" {
		d.Text("notes: " + notes)
	}
	var notice []string
	for _, part := range []string{render(lookup(rec, "source.document")), render(lookup(rec, "source.title"))} {
		if part != "" {
			notice = append(notice, part)
		}
	}
	d.Field("notice", strings.Join(notice, ", "))
	d.Field("source", render(lookup(rec, "source.url")))
	return d.String()
}
