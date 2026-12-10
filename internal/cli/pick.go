package cli

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/term"
)

func entryPickCommand() *Command {
	// Keep the selection and emit flags in step with entry get. A picker
	// always shows one entry, so entry get's --table is not useful here.
	var flags []Flag
	for _, f := range entryGetCommand().Flags {
		if f.Name != "table" {
			flags = append(flags, f)
		}
	}
	return &Command{
		Name:    "entry pick",
		Summary: "Choose an entry interactively from the server or cache",
		Usage: "entry pick [--type <type>]... [--tag <tag>]... [--all-tags] [--key <name>=<value>]... " +
			"[--query <text>] [--status pending] [--include-pending|--published-only] [--sort type|title|updated] " +
			"[--limit <n>] [--emit <name>]",
		Output: "records",
		Roles:  []string{"source"},
		Flags:  flags,
		Notes: "Choose one entry from a numbered, filterable menu. Type / followed by search words to filter, " +
			"n or p to change page, a number to choose, or q to cancel. The menu reads terminal stdin and " +
			"writes to terminal stderr, so the chosen record can be piped or redirected on stdout. " +
			"It needs both stdin and stderr to be terminals. Online reads use the server; --offline reads " +
			"the cache. Selection, pending entries and --emit follow entry get. Cancellation or no entries " +
			"exits 1 without a record. No external picker is needed.",
		Run: runEntryPick,
	}
}

func runEntryPick(c *Context) int {
	if len(c.Args) != 0 {
		return c.Usage("select entries with flags, not arguments")
	}
	if !c.Env.StdinTTY || !c.Env.StderrTTY {
		return c.Usage("the picker needs terminal stdin and stderr")
	}
	status := c.Flags.String("status")
	if status != "" && status != string(domain.StatusPending) {
		return c.Usage("--status is pending: the client knows only its own pending entries")
	}
	if c.Flags.Bool("include-pending") && c.Flags.Bool("published-only") {
		return c.Usage("--include-pending and --published-only say opposite things")
	}
	if status != "" && c.Flags.Bool("published-only") {
		return c.Usage("--status pending and --published-only say opposite things")
	}
	f, code := c.entryFilter()
	if code != ExitOK {
		return code
	}
	s, code := c.source()
	if s == nil {
		return code
	}
	defer s.close()
	if code != ExitOK {
		return code
	}
	s.publishedOnly = c.Flags.Bool("published-only")
	s.pendingOnly = status == string(domain.StatusPending)
	entries, failed, code := c.readSelection(s, f)
	if code != ExitOK {
		return code
	}
	if failed {
		return ExitProblems
	}
	if len(entries) == 0 {
		c.Diag.Notef("no entries to choose")
		return ExitProblems
	}
	width := term.Width(c.Env.Stderr, c.Env.getenv)
	if width == 0 {
		width = c.Env.Width
	}
	entry, err := pickEntry(c.Env.Stdin, c.Env.Stderr, entries, width)
	if err != nil {
		return c.Fail(err)
	}
	if entry == nil {
		c.Diag.Notef("selection cancelled")
		return ExitProblems
	}
	if !s.publishedOnly && !s.pendingOnly {
		c.warnPending([]*domain.Entry{entry})
	}
	emit := c.Flags.String("emit")
	if emit == "" {
		emit = s.cfg.Get("defaults.emit")
	}
	if emit != "" && emit != domain.KindEntry {
		if c.emitEntries(s, []*domain.Entry{entry}, emit) {
			return ExitProblems
		}
	} else {
		if c.Out.Tables() {
			c.entryDetail(s, entry)
		}
		if err := c.Out.Record(entry); err != nil {
			return c.Fail(err)
		}
	}
	return ExitOK
}

const pickPageSize = 10

// pickEntry keeps the interactive text on stderr and returns the original
// entry, not a parsed display line. Entry text is untrusted terminal input.
func pickEntry(in io.Reader, out io.Writer, entries []*domain.Entry, width int) (*domain.Entry, error) {
	reader := bufio.NewScanner(in)
	reader.Buffer(make([]byte, 1024), 4096)
	matches := entries
	page := 0
	for {
		start := page * pickPageSize
		end := min(start+pickPageSize, len(matches))
		if len(matches) == 0 {
			fmt.Fprintln(out, "\nNo entries match. Enter / to clear the filter.")
		} else {
			fmt.Fprintf(out, "\nEntries %d–%d of %d:\n", start+1, end, len(matches))
			for i := start; i < end; i++ {
				e := matches[i]
				state := ""
				if e.Status == domain.StatusPending {
					state = " [pending]"
				}
				// Keep the pending marker ahead of text that may be cut to fit.
				line := fmt.Sprintf("%d.%s %s | %s | %s", i+1, state, Clean(e.Type), Clean(e.Slug), Clean(e.Title))
				if width > 0 {
					line = cut(line, width)
				}
				fmt.Fprintln(out, line)
			}
		}
		fmt.Fprint(out, "Number to choose, /text to filter, n/p for pages, q to cancel: ")
		if !reader.Scan() {
			if err := reader.Err(); err != nil {
				return nil, fmt.Errorf("read picker input: %w", err)
			}
			return nil, nil
		}
		answer := strings.TrimSpace(reader.Text())
		switch {
		case answer == "q":
			return nil, nil
		case answer == "n":
			if end < len(matches) {
				page++
			}
		case answer == "p":
			if page > 0 {
				page--
			}
		case strings.HasPrefix(answer, "/"):
			matches = filterPickerEntries(entries, strings.TrimSpace(answer[1:]))
			page = 0
		default:
			n, err := strconv.Atoi(answer)
			if err == nil && n > start && n <= end {
				return matches[n-1], nil
			}
			fmt.Fprintln(out, "Choose a number on this page, or use /text, n, p or q.")
		}
	}
}

// filterPickerEntries matches all words against the visible identity and
// summary, tags and key values. The server's --query searches content too.
func filterPickerEntries(entries []*domain.Entry, query string) []*domain.Entry {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return entries
	}
	var matches []*domain.Entry
	for _, e := range entries {
		var text strings.Builder
		fmt.Fprintf(&text, "%s %s %s %s %s %s", e.ID, e.Type, e.Slug, e.Title, e.Summary, strings.Join(e.Tags, " "))
		for name, values := range e.Keys {
			fmt.Fprintf(&text, " %s %s", name, strings.Join(values, " "))
		}
		haystack := strings.ToLower(text.String())
		matched := true
		for _, word := range words {
			if !strings.Contains(haystack, word) {
				matched = false
				break
			}
		}
		if matched {
			matches = append(matches, e)
		}
	}
	return matches
}
