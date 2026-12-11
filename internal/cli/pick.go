package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/term"
)

func entryPickCommand() *Command {
	// Keep the selection and emit flags in step with entry get. A picker
	// always shows entries, so entry get's --table is not useful here.
	var flags []Flag
	for _, f := range entryGetCommand().Flags {
		if f.Name != "table" {
			flags = append(flags, f)
		}
	}
	flags = append(flags,
		Flag{Name: "multi", Help: "Select several entries; empty line confirms"},
		Flag{Name: "ids", Help: "Print one selected ID per line, not a record"},
	)
	return &Command{
		Name:    "entry pick",
		Summary: "Choose entries interactively, or print the filtered IDs",
		Usage: "entry pick [--type <type>]... [--tag <tag>]... [--all-tags] [--key <name>=<value>]... " +
			"[--query <text>] [--sort type|title|updated] [--limit <n>] [--emit <name>] [--multi] [--ids]",
		Output: "records",
		Roles:  []string{"source"},
		Flags:  flags,
		Notes: "Opens a fuzzy picker on a terminal: type to filter, Tab marks entries in --multi mode, " +
			"and the preview shows the focused entry's facts and Markdown. Without a terminal library the " +
			"line menu is used: a number chooses in single mode and toggles in --multi, /text filters, " +
			"v <n> previews, a marks all, c clears, q cancels. The menu and preview are on stderr, so the " +
			"selection stays clean on stdout. --ids prints one ID per line and works without a terminal: " +
			"the filters are then the selection, so a pipeline need not open a menu. Selection and --emit " +
			"follow entry get; --ids and --emit cannot be combined. Cancellation or no entries exits 1 " +
			"without output. KNOWLEDGEBASE_PICKER=line or =fuzzy forces one picker.",
		Run: runEntryPick,
	}
}

func runEntryPick(c *Context) int {
	if len(c.Args) != 0 {
		return c.Usage("select entries with flags, not arguments")
	}
	emit := c.Flags.String("emit")
	if emit == "" {
		emit = c.defaultEmit()
	}
	ids := c.Flags.Bool("ids")
	if ids && emit != "" && emit != domain.KindEntry {
		return c.Usage("--ids prints IDs, so it cannot be combined with --emit")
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
	// --ids without a terminal is the non-interactive selection: the
	// filters choose, and no menu is read. A terminal can still pick first.
	if ids && (!c.Env.StdinTTY || !c.Env.StderrTTY) {
		return c.writeIDs(entries)
	}
	if !c.Env.StdinTTY || !c.Env.StderrTTY {
		return c.Usage("the picker needs terminal stdin and stderr; use entry pick --ids for the filtered IDs, " +
			"or entry get ... | jq -r .id")
	}
	choices := entries
	if emit != "" && emit != domain.KindEntry {
		choices = c.emittableEntries(s, entries, emit)
		if len(choices) == 0 {
			c.Diag.Notef("no entries can be emitted as %s", emit)
			return ExitProblems
		}
	}
	width := term.Width(c.Env.Stderr, c.Env.getenv)
	if width == 0 {
		width = c.Env.Width
	}
	items := make([]pickItem, len(choices))
	for i, e := range choices {
		items[i] = pickItemFor(e)
		entry := e
		items[i].Preview = func(w, h int) string { return c.entryPreview(s, entry, w, h) }
	}
	picker := c.Env.Picker
	if picker == nil {
		picker = defaultPicker{}
	}
	chosen, err := picker.Choose(c.Ctx, c.Env, items, pickOptions{
		Multi: c.Flags.Bool("multi"), Header: fmt.Sprintf("%d entries", len(items)), Width: width,
	})
	if err != nil {
		if errors.Is(err, errPickAbort) {
			c.Diag.Notef("selection cancelled")
			return ExitProblems
		}
		return c.Fail(err)
	}
	if len(chosen) == 0 {
		c.Diag.Notef("selection cancelled")
		return ExitProblems
	}
	selected := make([]*domain.Entry, 0, len(chosen))
	for _, i := range chosen {
		if i >= 0 && i < len(choices) {
			selected = append(selected, choices[i])
		}
	}
	if len(selected) == 0 {
		c.Diag.Notef("selection cancelled")
		return ExitProblems
	}
	if ids {
		return c.writeIDs(selected)
	}
	if emit != "" && emit != domain.KindEntry {
		if c.emitEntries(s, selected, emit) {
			return ExitProblems
		}
		return ExitOK
	}
	if c.Out.Tables() && len(selected) == 1 {
		c.entryDetail(s, selected[0])
	}
	for _, e := range selected {
		if err := c.Out.Record(e); err != nil {
			return c.Fail(err)
		}
		if c.Out.Broken() {
			break
		}
	}
	return ExitOK
}

// pickItemFor builds one menu row from an entry. Entry text is untrusted
// terminal input, so the label is cleaned before any picker sees it.
func pickItemFor(e *domain.Entry) pickItem {
	label := fmt.Sprintf("%s | %s | %s", Clean(e.Type), Clean(e.Slug), Clean(e.Title))
	state := ""
	if e.Status == domain.StatusPending {
		state = "[pending] "
		label = state + label
	}
	var search strings.Builder
	fmt.Fprintf(&search, "%s %s %s %s %s %s", e.ID, e.Type, e.Slug, e.Title, e.Summary, strings.Join(e.Tags, " "))
	for name, values := range e.Keys {
		fmt.Fprintf(&search, " %s %s", name, strings.Join(values, " "))
	}
	return pickItem{Label: label, Search: search.String()}
}

// emittableEntries keeps the entries whose type defines the requested emit,
// so a multi selection cannot emit some lines and then fail on a later type.
func (c *Context) emittableEntries(s *source, entries []*domain.Entry, emit string) []*domain.Entry {
	var out []*domain.Entry
	for _, e := range entries {
		t, problem, err := s.typeDef(e.Type)
		if err != nil {
			c.Diag.Errorf("read type %s: %v", e.Type, err)
			continue
		}
		if problem != nil {
			c.Problem(*problem)
			continue
		}
		for _, defined := range t.Emits {
			if defined.Name == emit {
				out = append(out, e)
				break
			}
		}
	}
	if skipped := len(entries) - len(out); skipped > 0 {
		c.Diag.Notef("%d %s cannot be selected: no %s emit", skipped, plural(skipped, "entry"), emit)
	}
	return out
}

// writeIDs is the --ids output: one stable ID per line, in selection order,
// with no table or record wrapper.
func (c *Context) writeIDs(entries []*domain.Entry) int {
	for _, e := range entries {
		if _, err := fmt.Fprintln(c.Env.Stdout, e.ID); err != nil {
			if isBrokenPipe(err) {
				return ExitOK
			}
			return c.Fail(err)
		}
	}
	return ExitOK
}
