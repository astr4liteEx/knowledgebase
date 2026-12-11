package cli

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/cache"
	"github.com/astr4liteEx/knowledgebase/internal/client"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/jsonl"
)

// The write flags shared by the entry commands.
func writeCommandFlags() []Flag {
	return []Flag{
		{Name: "message", Value: "<text>", Help: "The change's message; a summary is written when it is left out"},
		{Name: "dry-run", Help: "Check and print what would be sent, and send nothing"},
		{Name: "force", Help: "Apply without passing policy checks (needs the force scope)"},
		{Name: "reason", Value: "<text>", Help: "Why the change is forced; required with --force"},
		{Name: "wait", Help: "Wait for the checks and print the final change"},
	}
}

// forceArgs checks the force pair before any work. A missing reason is a
// usage error; a reason without --force is too.
func forceArgs(c *Context) (force bool, reason string, code int) {
	force, reason = c.Flags.Bool("force"), strings.TrimSpace(c.Flags.String("reason"))
	switch {
	case force && reason == "":
		return false, "", c.Usage("--force needs --reason <text>")
	case !force && c.Flags.Has("reason"):
		return false, "", c.Usage("--reason belongs with --force")
	case force && c.Flags.Bool("wait"):
		return false, "", c.Usage("--force applies at once, so --wait has nothing to wait for")
	case force && c.Flags.Bool("dry-run"):
		return false, "", c.Usage("--force applies at once, so --dry-run has nothing to preview")
	}
	return force, reason, ExitOK
}

func entryAddCommand() *Command {
	return &Command{
		Name:    "entry add",
		Summary: "Propose new entries from records or flags",
		Usage: "entry add [<file>...] [--type <type>] [--title <title>] [--slug <slug>] [--summary <text>] " +
			"[--tag <tag>]... [--key <name>=<value>]... [--field <name>=<value>]... [--field-file <name>=<file>]... " +
			"[--extra <name>=<json>]... [--message <text>] [--dry-run] [--force --reason <text>] [--wait]",
		Output: "records",
		Roles:  []string{"sink"},
		Args:   CompleteFiles,
		Flags: append([]Flag{
			{Name: "type", Value: "<type>", Help: "The entry's type; required with flags", Complete: CompleteType},
			{Name: "title", Value: "<title>", Help: "The entry's title; required with flags"},
			{Name: "slug", Value: "<slug>", Help: "The entry's slug; derived from the title when left out"},
			{Name: "summary", Value: "<text>", Help: "One or two sentences for lists and search"},
			{Name: "tag", Value: "<tag>", Help: "A tag; repeatable", Repeat: true, Complete: CompleteTag},
			{Name: "key", Value: "<name>=<value>", Help: "A key value; repeatable", Repeat: true},
			{Name: "field", Value: "<name>=<value>", Help: "A content field; repeatable for list fields", Repeat: true},
			{Name: "field-file", Value: "<name>=<file>", Help: "A content field read from a file", Repeat: true, Complete: CompleteFiles},
			{Name: "extra", Value: "<name>=<json>", Help: "An x-* extra, top-level or content.x-*; repeatable", Repeat: true},
		}, writeCommandFlags()...),
		Notes: "With files or piped records, reads kb-entry records and proposes every one in a single atomic change; " +
			"with no records it builds one entry from the flags, which file and piped input must not be mixed with. " +
			"knowledgebase generates the kb_ IDs and the chg_ ID. A new " +
			"entry's slug is derived from its title unless --slug is given, and the server refuses a collision. " +
			"--extra sets an x-* member (top-level x-<name> or content.x-<name>); a value that parses as JSON is kept as " +
			"JSON, and record input may carry extras directly. " +
			"--dry-run validates against the cached type and prints the change and its diff, sending nothing; with " +
			"--offline only --dry-run works. --wait polls until the checks finish: a ready or applied change exits 0, " +
			"a blocked, failed or stale one exits 1. --force needs the force scope and a reason; it skips policy " +
			"checks, never structural validation.",
		Run: runEntryAdd,
	}
}

func runEntryAdd(c *Context) int {
	force, reason, code := forceArgs(c)
	if code != ExitOK {
		return code
	}
	if c.Flags.Bool("dry-run") && c.Flags.Bool("wait") {
		return c.Usage("--dry-run sends nothing, so --wait has nothing to wait for")
	}
	dry := c.Flags.Bool("dry-run")
	w, code := c.newWriter(dry)
	if w == nil {
		return code
	}
	defer w.close()
	entries, code := w.addEntries()
	if code != ExitOK {
		return code
	}
	ops := make([]domain.Op, 0, len(entries))
	for _, e := range entries {
		ops = append(ops, domain.Op{Op: domain.OpAdd, EntryID: e.ID, After: e})
	}
	message := c.Flags.String("message")
	if message == "" {
		message = addMessage(entries)
	}
	change, err := w.newChange(message, ops)
	if err != nil {
		return c.Fail(err)
	}
	if code, err := w.check(change); err != nil {
		return c.Fail(err)
	} else if code != ExitOK {
		return code
	}
	return w.submit(change, force, reason, c.Flags.Bool("wait"))
}

func addMessage(entries []*domain.Entry) string {
	if len(entries) == 1 {
		return "Add " + entries[0].Slug
	}
	return fmt.Sprintf("Add %d entries", len(entries))
}

// addEntries reads the records named, or builds one entry from the flags.
// The flags win: an empty stdin off a terminal is not an input stream.
func (w *writer) addEntries() ([]*domain.Entry, int) {
	flagsGiven := false
	for _, name := range []string{"type", "title", "slug", "summary", "tag", "key", "field", "field-file", "extra"} {
		if w.c.Flags.Has(name) {
			flagsGiven = true
		}
	}
	if len(w.c.Args) > 0 && flagsGiven {
		return nil, w.c.Usage("records carry their own fields; do not mix files with --type and --title")
	}
	if flagsGiven {
		entry, code := w.flagEntry()
		if code != ExitOK {
			return nil, code
		}
		return []*domain.Entry{entry}, ExitOK
	}
	if len(w.c.Args) > 0 || !w.c.Env.StdinTTY {
		entries, code := w.recordEntries()
		if code != ExitOK {
			return nil, code
		}
		return entries, ExitOK
	}
	return nil, w.c.Usage("no entries: name a file, pipe kb-entry records, or give --type and --title")
}

// recordEntries reads kb-entry records from the files named, or from stdin
// when none are, and gives each a missing ID and slug.
func (w *writer) recordEntries() ([]*domain.Entry, int) {
	inputs := w.c.Args
	if len(inputs) == 0 {
		inputs = []string{"-"}
	}
	if countOf(inputs, "-") > 1 {
		return nil, w.c.Usage("- (stdin) may be given once")
	}
	var entries []*domain.Entry
	failed := false
	for _, name := range inputs {
		var r io.Reader = w.c.Env.Stdin
		if name != "-" {
			f, err := os.Open(name)
			if err != nil {
				w.c.Problem(domain.Problem{Path: name, Rule: domain.RuleInput, Level: domain.LevelError, Message: err.Error()})
				failed = true
				continue
			}
			defer f.Close()
			r = f
		}
		reader := jsonl.NewReader(r)
		for {
			line, err := reader.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			var malformed *jsonl.LineError
			if errors.As(err, &malformed) {
				failed = true
				w.c.Problem(domain.Problem{Path: name, Line: malformed.Line, Rule: domain.RuleInput, Level: domain.LevelError, Message: malformed.Err.Error()})
				continue
			}
			if err != nil {
				w.c.Diag.Errorf("read %s: %v", name, err)
				return nil, ExitFailed
			}
			if line.Kind != domain.KindEntry {
				failed = true
				w.c.Problem(domain.Problem{Path: name, Line: line.Number, Rule: domain.RuleInput, Level: domain.LevelError,
					Message: fmt.Sprintf("kind %q is not %s", line.Kind, domain.KindEntry)})
				continue
			}
			var entry domain.Entry
			if err := json.Unmarshal(line.Raw, &entry); err != nil {
				failed = true
				w.c.Problem(domain.Problem{Path: name, Line: line.Number, Rule: domain.RuleSchema, Level: domain.LevelError, Message: err.Error()})
				continue
			}
			if code := w.prepareNew(&entry, name, line.Number); code != ExitOK {
				failed = true
				continue
			}
			entries = append(entries, &entry)
		}
	}
	if failed {
		return nil, ExitProblems
	}
	if len(entries) == 0 {
		return nil, w.c.Usage("no entries: name a file, pipe kb-entry records, or give --type and --title")
	}
	return entries, ExitOK
}

// prepareNew fills a new entry's ID and slug and clears what only the server
// sets.
func (w *writer) prepareNew(entry *domain.Entry, path string, line int) int {
	fail := func(rule, message string) int {
		p := domain.Problem{Path: path, Line: line, Rule: rule, Level: domain.LevelError, Message: message}
		if line == 0 {
			p.Line = 0
		}
		w.c.Problem(p)
		return ExitProblems
	}
	if entry.Kind != "" && entry.Kind != domain.KindEntry {
		return fail(domain.RuleSchema, fmt.Sprintf("kind %q is not %s", entry.Kind, domain.KindEntry))
	}
	if entry.SchemaVersion != 0 && entry.SchemaVersion != domain.SchemaVersion {
		return fail(domain.RuleSchema, fmt.Sprintf("schema_version %d; this knowledgebase writes %d", entry.SchemaVersion, domain.SchemaVersion))
	}
	entry.Kind, entry.SchemaVersion = domain.KindEntry, domain.SchemaVersion
	if entry.Status != "" && entry.Status != domain.StatusPublished {
		return fail(domain.RuleSchema, fmt.Sprintf("status %q; a new entry is published when it applies", entry.Status))
	}
	entry.Status = domain.StatusPublished
	if entry.ID == "" {
		id, err := domain.NewEntryIDAt(w.c.Env.Now().UTC(), rand.Reader)
		if err != nil {
			w.c.Diag.Errorf("%v", err)
			return ExitFailed
		}
		entry.ID = id
	} else if !domain.IsEntryID(entry.ID) {
		return fail(domain.RuleSchema, fmt.Sprintf("id %q does not match kb_<ulid>", entry.ID))
	}
	if entry.Slug == "" {
		entry.Slug = domain.Slugify(entry.Title)
	}
	if entry.Slug == "" {
		return fail(domain.RuleSlug, "a slug is required: set --slug, or give the entry a title")
	}
	// The server sets the revision and timestamps when it applies an add; a
	// record read from elsewhere may carry them.
	entry.Rev, entry.CreatedAt, entry.UpdatedAt = "", "", ""
	return ExitOK
}

// flagEntry builds one entry from entry add's flags.
func (w *writer) flagEntry() (*domain.Entry, int) {
	typeName := w.c.Flags.String("type")
	title := w.c.Flags.String("title")
	if typeName == "" || title == "" {
		return nil, w.c.Usage("--type and --title are required when no records are given")
	}
	t, p, err := w.src.typeDef(typeName)
	if err != nil {
		return nil, w.c.Report(err)
	}
	if p != nil {
		w.c.Problem(*p)
		return nil, ExitProblems
	}
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion, Type: t.Name,
		Title: title, Summary: w.c.Flags.String("summary"),
		Content: map[string]any{}, Tags: domain.NormalizeTags(w.c.Flags.Strings("tag")),
		Keys: map[string][]string{}, Links: []domain.Link{},
	}
	if slug := w.c.Flags.String("slug"); slug != "" {
		entry.Slug = slug
	} else {
		entry.Slug = domain.Slugify(title)
	}
	id, err := domain.NewEntryIDAt(w.c.Env.Now().UTC(), rand.Reader)
	if err != nil {
		return nil, w.c.Fail(err)
	}
	entry.ID = id
	entry.Status = domain.StatusPublished
	for _, kv := range w.c.Flags.Strings("key") {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || name == "" {
			return nil, w.c.Usage("--key takes <name>=<value>")
		}
		var kd *domain.KeyDef
		if kd, _, err = w.src.keyDef(name); err != nil {
			return nil, w.c.Report(err)
		}
		if kd != nil {
			value = domain.NormalizeKeyValue(kd, value)
		}
		entry.Keys[name] = append(entry.Keys[name], value)
	}
	fields, code := w.fieldValues()
	if code != ExitOK {
		return nil, code
	}
	for name, values := range fields {
		value, ok := fieldValue(t, name, values)
		if !ok {
			return nil, w.c.Usage("--field %s takes one value; the field is not a list", name)
		}
		entry.Content[name] = value
	}
	for _, ev := range w.c.Flags.Strings("extra") {
		name, raw, ok := strings.Cut(ev, "=")
		if !ok || name == "" {
			return nil, w.c.Usage("--extra takes <name>=<json>")
		}
		switch {
		case strings.HasPrefix(name, "x-"):
			value, err := extraJSON(raw)
			if err != nil {
				return nil, w.c.Usage("--extra %s: %v", name, err)
			}
			if entry.Extra == nil {
				entry.Extra = map[string]json.RawMessage{}
			}
			entry.Extra[name] = value
		case strings.HasPrefix(name, "content.x-"):
			entry.Content[strings.TrimPrefix(name, "content.")] = extraContentValue(raw)
		default:
			return nil, w.c.Usage("--extra takes x-<name> or content.x-<name>, not %s", name)
		}
	}
	return entry, ExitOK
}

// fieldValues collects --field and --field-file in name order, keeping
// repeated values for list fields.
func (w *writer) fieldValues() (map[string][]string, int) {
	fields := map[string][]string{}
	var names []string
	add := func(name, value string) {
		if _, ok := fields[name]; !ok {
			names = append(names, name)
		}
		fields[name] = append(fields[name], value)
	}
	for _, fv := range w.c.Flags.Strings("field") {
		name, value, ok := strings.Cut(fv, "=")
		if !ok || name == "" {
			return nil, w.c.Usage("--field takes <name>=<value>")
		}
		if value == "-" {
			return nil, w.c.Usage("--field %s=- is not allowed: stdin carries records", name)
		}
		add(name, value)
	}
	for _, fv := range w.c.Flags.Strings("field-file") {
		name, path, ok := strings.Cut(fv, "=")
		if !ok || name == "" || path == "" {
			return nil, w.c.Usage("--field-file takes <name>=<path>")
		}
		if path == "-" {
			return nil, w.c.Usage("--field-file %s=- is not allowed: stdin carries records", name)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			w.c.Problem(domain.Problem{Path: path, Rule: domain.RuleInput, Level: domain.LevelError, Message: err.Error()})
			return nil, ExitProblems
		}
		add(name, string(data))
	}
	return fields, ExitOK
}

// extraJSON keeps an x-* value as JSON when it parses as one and turns plain
// text into a JSON string. Top-level extras are arbitrary JSON; content extras
// use extraContentValue so the entry's content map holds the decoded value.
func extraJSON(raw string) (json.RawMessage, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err == nil {
		var extra any
		if err := dec.Decode(&extra); errors.Is(err, io.EOF) {
			return json.RawMessage(raw), nil
		}
	}
	data, err := json.Marshal(raw)
	return json.RawMessage(data), err
}

func extraContentValue(raw string) any {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err == nil {
		var extra any
		if err := dec.Decode(&extra); errors.Is(err, io.EOF) {
			return value
		}
	}
	return raw
}

// fieldValue turns the values given for one content field into the value its
// kind needs.
func fieldValue(t *domain.Type, name string, values []string) (any, bool) {
	var field *domain.Field
	for i := range t.Fields {
		if t.Fields[i].Name == name {
			field = &t.Fields[i]
			break
		}
	}
	if field == nil {
		// An unknown field is a schema problem; keep the text so the
		// validator says so.
		if len(values) == 1 {
			return values[0], true
		}
		return nil, false
	}
	switch field.Type {
	case domain.FieldList:
		return append([]string(nil), values...), true
	case domain.FieldNumber:
		if len(values) != 1 {
			return nil, false
		}
		return json.Number(values[0]), true
	case domain.FieldBool:
		if len(values) != 1 {
			return nil, false
		}
		b, err := strconv.ParseBool(values[0])
		if err != nil {
			return values[0], true
		}
		return b, true
	}
	if len(values) != 1 {
		return nil, false
	}
	return values[0], true
}

func entrySetCommand() *Command {
	return &Command{
		Name:       "entry set",
		Summary:    "Propose changing one value of an entry",
		Usage:      "entry set [flags] <id|slug> [<path> [<value>...]]",
		Output:     "records",
		Roles:      []string{"sink"},
		Args:       CompleteEntry,
		FlagsFirst: true,
		Flags: append([]Flag{
			{Name: "if-rev", Value: "<rev>", Help: "Refuse if the entry moved since this revision"},
			{Name: "link", Value: "<relation>=<target>", Help: "Add a link; repeatable", Repeat: true},
			{Name: "unlink", Value: "<relation>=<target>", Help: "Remove a link; repeatable", Repeat: true},
			{Name: "links", Value: "<relation>=<target>,...", Help: "Replace a relation's links", Repeat: true},
		}, writeCommandFlags()...),
		Notes: "Everything after the ID is one path and its value; several values make a list for a list field and " +
			"are a usage error for a scalar. With no value the text comes from stdin. Paths are title, summary, tags, " +
			"keys.<name>, content.<field> and links.<relation>; slug, id, type and rev are immutable. --link, --unlink " +
			"and --links change links by target, which may be a slug. The revision read for the edit is the base, or " +
			"--if-rev refuses if the entry moved; a stale base is a rev problem. --dry-run prints the change and its " +
			"diff and sends nothing. The client's own pending edit is what you see and edit, but the published " +
			"revision stays the base.",
		Run: runEntrySet,
	}
}

func runEntrySet(c *Context) int {
	force, reason, code := forceArgs(c)
	if code != ExitOK {
		return code
	}
	if c.Flags.Bool("dry-run") && c.Flags.Bool("wait") {
		return c.Usage("--dry-run sends nothing, so --wait has nothing to wait for")
	}
	if len(c.Args) == 0 {
		return c.Usage("name an entry")
	}
	ref := c.Args[0]
	path, values := "", []string(nil)
	if len(c.Args) > 1 {
		path, values = c.Args[1], c.Args[2:]
	}
	if path == "" && !hasLinkFlag(c) {
		return c.Usage("give a path to set, such as content.remediation, or --link")
	}
	if path != "" && !settablePath(path) {
		return c.Usage("path %s is not one entry set takes: title, summary, tags, keys.<name>, content.<field>, links.<relation>, x-<name> or content.x-<name>", path)
	}
	if len(values) == 0 && path != "" {
		var code int
		if values, code = c.stdinValue(path); code != ExitOK {
			return code
		}
	}
	dry := c.Flags.Bool("dry-run")
	w, code := c.newWriter(dry)
	if w == nil {
		return code
	}
	defer w.close()
	published, view, hidden, code := w.entryForEdit(ref)
	if code != ExitOK {
		return code
	}
	if published == nil {
		return w.pendingAddRefusal(view, "edit")
	}
	if hidden {
		w.c.Problem(domain.Problem{Path: w.src.where(), Rule: domain.RuleExists, Level: domain.LevelError,
			Message: fmt.Sprintf("entry %s is removed by pending change %s; withdraw that change first", published.Slug, pendingChangeOf(view))})
		return ExitProblems
	}
	if rev := c.Flags.String("if-rev"); rev != "" && rev != published.Rev {
		w.c.Problem(domain.Problem{Path: w.src.where(), Rule: domain.RuleRev, Level: domain.LevelError,
			Message: fmt.Sprintf("entry %s is at %s, not %s; run knowledgebase sync and make the change again", published.Slug, published.Rev, rev)})
		return ExitProblems
	}
	after := stripOverlay(view)
	if path != "" {
		if code := w.setPath(after, path, values); code != ExitOK {
			return code
		}
	}
	if code := w.applyLinkFlags(after); code != ExitOK {
		return code
	}
	change, err := w.newChange(c.changeMessage("Update "+after.Slug), []domain.Op{{
		Op: domain.OpSet, EntryID: published.ID, BaseRev: published.Rev, Before: published, After: after,
	}})
	if err != nil {
		return c.Fail(err)
	}
	if code, err := w.check(change); err != nil {
		return c.Fail(err)
	} else if code != ExitOK {
		return code
	}
	return w.submit(change, force, reason, c.Flags.Bool("wait"))
}

// changeMessage is --message, or the command's summary.
func (c *Context) changeMessage(defaultText string) string {
	if message := strings.TrimSpace(c.Flags.String("message")); message != "" {
		return message
	}
	return defaultText
}

// hasLinkFlag reports whether any link flag was given.
func hasLinkFlag(c *Context) bool {
	return c.Flags.Has("link") || c.Flags.Has("unlink") || c.Flags.Has("links")
}

// settablePath reports whether entry set takes the path. The immutable
// members are refused with the path grammar, not as a data problem.
func settablePath(path string) bool {
	switch path {
	case "title", "summary", "tags":
		return true
	}
	return strings.HasPrefix(path, "keys.") && len(path) > 5 ||
		strings.HasPrefix(path, "content.") && len(path) > 8 ||
		strings.HasPrefix(path, "links.") && len(path) > 6 ||
		strings.HasPrefix(path, "x-") && len(path) > 2
}

// stdinValue reads a lone path's value from stdin, as report's set does. A
// terminal is never left waiting.
func (c *Context) stdinValue(path string) ([]string, int) {
	if c.Env.StdinTTY {
		return nil, c.Usage("%s needs a value", path)
	}
	data, err := io.ReadAll(c.Env.Stdin)
	if err != nil {
		c.Diag.Errorf("read stdin: %v", err)
		return nil, ExitFailed
	}
	if len(data) == 0 {
		return nil, c.Usage("%s needs a value, and stdin is empty", path)
	}
	return []string{strings.TrimRight(string(data), "\r\n")}, ExitOK
}

// entryForEdit reads an entry to edit: the published snapshot, which is the
// base, and the view with the client's own pending overlay applied. hidden
// says a pending remove is what the view shows.
func (w *writer) entryForEdit(ref string) (published, view *domain.Entry, hidden bool, code int) {
	published, p, err := w.publishedEntry(ref)
	if err != nil {
		return nil, nil, false, w.c.Report(err)
	}
	if p != nil {
		// A pending add lives only in the overlay.
		if add, ok := w.src.pending().Add(ref); ok {
			return nil, add, false, ExitOK
		}
		w.c.Problem(*p)
		return nil, nil, false, ExitProblems
	}
	view, visible := w.src.pending().Apply(published)
	return published, view, !visible, ExitOK
}

// pendingAddRefusal says why a pending add cannot be edited by entry set.
func (w *writer) pendingAddRefusal(view *domain.Entry, verb string) int {
	change := ""
	if view != nil {
		change = pendingChangeOf(view)
	}
	w.c.Problem(domain.Problem{Path: w.src.where(), Rule: domain.RuleExists, Level: domain.LevelError,
		Message: fmt.Sprintf("entry %s exists only in pending change %s; withdraw that change first, then %s it",
			view.Slug, change, verb)})
	return ExitProblems
}

// publishedEntry reads the published snapshot, without the overlay.
func (w *writer) publishedEntry(ref string) (*domain.Entry, *domain.Problem, error) {
	if w.src.offline {
		e, err := w.src.cache.Entry(w.c.Ctx, ref)
		switch {
		case errors.Is(err, cache.ErrNotFound):
			return nil, w.src.missing("entry", ref), nil
		case errors.Is(err, cache.ErrDeleted):
			return nil, w.src.problem(domain.RuleExists, "entry %s is deleted", ref), nil
		case err != nil:
			return nil, nil, err
		}
		return e, nil, nil
	}
	var resp api.EntryResponse
	err := w.src.api.Get(w.c.Ctx, client.Path("entries", ref), nil, &resp)
	if client.NotFound(err) {
		return nil, w.src.missing("entry", ref), nil
	}
	if err != nil {
		return nil, nil, err
	}
	return &resp.Entry, nil, nil
}

// setPath applies one entry set path to after.
func (w *writer) setPath(after *domain.Entry, path string, values []string) int {
	switch path {
	case "title", "summary":
		if len(values) != 1 {
			return w.c.Usage("%s takes one value", path)
		}
		if path == "title" {
			after.Title = values[0]
		} else {
			after.Summary = values[0]
		}
	case "tags":
		after.Tags = domain.NormalizeTags(values)
	default:
		switch {
		case strings.HasPrefix(path, "keys."):
			name := strings.TrimPrefix(path, "keys.")
			if name == "" {
				return w.c.Usage("keys.<name> needs a key name")
			}
			normalized := make([]string, 0, len(values))
			kd, _, err := w.src.keyDef(name)
			if err != nil {
				return w.c.Report(err)
			}
			for _, value := range values {
				// An unregistered key is left as given; validation reports
				// it with the key rule.
				if kd != nil {
					value = domain.NormalizeKeyValue(kd, value)
				}
				normalized = append(normalized, value)
			}
			after.Keys[name] = normalized
		case strings.HasPrefix(path, "content."):
			name := strings.TrimPrefix(path, "content.")
			if name == "" {
				return w.c.Usage("content.<field> needs a field name")
			}
			if strings.HasPrefix(name, "x-") {
				if len(values) != 1 {
					return w.c.Usage("content.%s takes one JSON value", name)
				}
				if after.Content == nil {
					after.Content = map[string]any{}
				}
				after.Content[name] = extraContentValue(values[0])
				return ExitOK
			}
			t, p, err := w.src.typeDef(after.Type)
			if err != nil {
				return w.c.Report(err)
			}
			if p != nil {
				w.c.Problem(*p)
				return ExitProblems
			}
			value, ok := fieldValue(t, name, values)
			if !ok {
				return w.c.Usage("content.%s takes one value; the field is not a list", name)
			}
			if after.Content == nil {
				after.Content = map[string]any{}
			}
			after.Content[name] = value
		case strings.HasPrefix(path, "links."):
			relation := strings.TrimPrefix(path, "links.")
			if relation == "" {
				return w.c.Usage("links.<relation> needs a relation")
			}
			targets, code := w.resolveTargets(values)
			if code != ExitOK {
				return code
			}
			after.Links = replaceLinks(after.Links, relation, targets)
		case strings.HasPrefix(path, "x-"):
			if len(values) != 1 {
				return w.c.Usage("%s takes one JSON value", path)
			}
			value, err := extraJSON(values[0])
			if err != nil {
				return w.c.Usage("%s: %v", path, err)
			}
			if after.Extra == nil {
				after.Extra = map[string]json.RawMessage{}
			}
			after.Extra[path] = value
		}
	}
	return ExitOK
}

// replaceLinks replaces every link under relation with targets.
func replaceLinks(links []domain.Link, relation string, targets []string) []domain.Link {
	out := make([]domain.Link, 0, len(links)+len(targets))
	for _, link := range links {
		if link.Relation != relation {
			out = append(out, link)
		}
	}
	for _, target := range targets {
		out = append(out, domain.Link{Relation: relation, Target: target})
	}
	return out
}

// resolveTargets turns IDs and slugs into entry IDs, reporting a target that
// does not exist.
func (w *writer) resolveTargets(refs []string) ([]string, int) {
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		e, p, err := w.src.entry(ref)
		if err != nil {
			return nil, w.c.Report(err)
		}
		if p != nil {
			w.c.Problem(domain.Problem{Path: w.src.where(), Rule: domain.RuleLink, Level: domain.LevelError,
				Message: fmt.Sprintf("link target %s does not exist", ref)})
			return nil, ExitProblems
		}
		out = append(out, e.ID)
	}
	return out, ExitOK
}

// applyLinkFlags applies --link, --unlink and --links.
func (w *writer) applyLinkFlags(after *domain.Entry) int {
	for _, lv := range w.c.Flags.Strings("link") {
		relation, target, ok := strings.Cut(lv, "=")
		if !ok || relation == "" || target == "" {
			return w.c.Usage("--link takes <relation>=<target>")
		}
		ids, code := w.resolveTargets([]string{target})
		if code != ExitOK {
			return code
		}
		after.Links = append(after.Links, domain.Link{Relation: relation, Target: ids[0]})
	}
	for _, lv := range w.c.Flags.Strings("unlink") {
		relation, target, ok := strings.Cut(lv, "=")
		if !ok || relation == "" || target == "" {
			return w.c.Usage("--unlink takes <relation>=<target>")
		}
		ids, code := w.resolveTargets([]string{target})
		if code != ExitOK {
			return code
		}
		after.Links = removeLink(after.Links, relation, ids[0])
	}
	for _, lv := range w.c.Flags.Strings("links") {
		relation, list, ok := strings.Cut(lv, "=")
		if !ok || relation == "" {
			return w.c.Usage("--links takes <relation>=<target>,...")
		}
		var refs []string
		for _, ref := range strings.Split(list, ",") {
			if ref = strings.TrimSpace(ref); ref != "" {
				refs = append(refs, ref)
			}
		}
		ids, code := w.resolveTargets(refs)
		if code != ExitOK {
			return code
		}
		after.Links = replaceLinks(after.Links, relation, ids)
	}
	return ExitOK
}

func removeLink(links []domain.Link, relation, target string) []domain.Link {
	out := make([]domain.Link, 0, len(links))
	for _, link := range links {
		if link.Relation == relation && link.Target == target {
			continue
		}
		out = append(out, link)
	}
	return out
}

func entryUnsetCommand() *Command {
	return &Command{
		Name:       "entry unset",
		Summary:    "Propose clearing fields, tags, keys or links on an entry",
		Usage:      "entry unset [flags] <id|slug> <path>...",
		Output:     "records",
		Roles:      []string{"sink"},
		Args:       CompleteEntry,
		FlagsFirst: true,
		Flags: append([]Flag{
			{Name: "if-rev", Value: "<rev>", Help: "Refuse if the entry moved since this revision"},
			{Name: "unlink", Value: "<relation>=<target>", Help: "Remove one link; repeatable", Repeat: true},
		}, writeCommandFlags()...),
		Notes: "Clears optional fields, every tag, one key or a relation's links. content.<field> clears one field and " +
			"a required field is refused; content.x-<name> and x-<name> clear extras; tags clears every tag; " +
			"keys.<name> clears one key; links.<relation> clears every link under it, and --unlink removes one target. " +
			"title is refused when it leaves an entry without one. The revision read is the base, or --if-rev checks it; " +
			"--dry-run prints the change and sends nothing.",
		Run: runEntryUnset,
	}
}

func runEntryUnset(c *Context) int {
	force, reason, code := forceArgs(c)
	if code != ExitOK {
		return code
	}
	if c.Flags.Bool("dry-run") && c.Flags.Bool("wait") {
		return c.Usage("--dry-run sends nothing, so --wait has nothing to wait for")
	}
	if len(c.Args) < 2 {
		return c.Usage("name an entry and at least one path")
	}
	ref := c.Args[0]
	paths := c.Args[1:]
	for _, path := range paths {
		if !unsettablePath(path) {
			return c.Usage("path %s is not one entry unset takes: title, summary, tags, keys.<name>, content.<field> or links.<relation>", path)
		}
	}
	dry := c.Flags.Bool("dry-run")
	w, code := c.newWriter(dry)
	if w == nil {
		return code
	}
	defer w.close()
	published, view, hidden, code := w.entryForEdit(ref)
	if code != ExitOK {
		return code
	}
	if published == nil {
		return w.pendingAddRefusal(view, "edit")
	}
	if hidden {
		w.c.Problem(domain.Problem{Path: w.src.where(), Rule: domain.RuleExists, Level: domain.LevelError,
			Message: fmt.Sprintf("entry %s is removed by pending change %s; withdraw that change first", published.Slug, pendingChangeOf(view))})
		return ExitProblems
	}
	if rev := c.Flags.String("if-rev"); rev != "" && rev != published.Rev {
		w.c.Problem(domain.Problem{Path: w.src.where(), Rule: domain.RuleRev, Level: domain.LevelError,
			Message: fmt.Sprintf("entry %s is at %s, not %s; run knowledgebase sync and make the change again", published.Slug, published.Rev, rev)})
		return ExitProblems
	}
	after := stripOverlay(view)
	for _, path := range paths {
		switch path {
		case "title":
			return c.Usage("title cannot be unset; an entry needs one")
		case "summary":
			after.Summary = ""
		case "tags":
			after.Tags = nil
		default:
			if strings.HasPrefix(path, "x-") {
				delete(after.Extra, path)
				continue
			}
			if code := w.checkUnsetPath(after.Type, path); code != ExitOK {
				return code
			}
			switch {
			case strings.HasPrefix(path, "keys."):
				delete(after.Keys, strings.TrimPrefix(path, "keys."))
			case strings.HasPrefix(path, "content."):
				delete(after.Content, strings.TrimPrefix(path, "content."))
			case strings.HasPrefix(path, "links."):
				after.Links = replaceLinks(after.Links, strings.TrimPrefix(path, "links."), nil)
			}
		}
	}
	for _, lv := range c.Flags.Strings("unlink") {
		relation, target, ok := strings.Cut(lv, "=")
		if !ok || relation == "" || target == "" {
			return c.Usage("--unlink takes <relation>=<target>")
		}
		ids, code := w.resolveTargets([]string{target})
		if code != ExitOK {
			return code
		}
		after.Links = removeLink(after.Links, relation, ids[0])
	}
	change, err := w.newChange(c.changeMessage("Update "+after.Slug), []domain.Op{{
		Op: domain.OpSet, EntryID: published.ID, BaseRev: published.Rev, Before: published, After: after,
	}})
	if err != nil {
		return c.Fail(err)
	}
	if code, err := w.check(change); err != nil {
		return c.Fail(err)
	} else if code != ExitOK {
		return code
	}
	return w.submit(change, force, reason, c.Flags.Bool("wait"))
}

// checkUnsetPath refuses a content field, key or relation the type does not
// have. Deleting something that was never there would otherwise be a silent
// no-op.
func (w *writer) checkUnsetPath(typeName, path string) int {
	if strings.HasPrefix(path, "x-") {
		return ExitOK
	}
	t, p, err := w.src.typeDef(typeName)
	if err != nil {
		return w.c.Report(err)
	}
	if p != nil {
		w.c.Problem(*p)
		return ExitProblems
	}
	fail := func(rule, message string) int {
		w.c.Problem(domain.Problem{Path: w.src.where(), Rule: rule, Level: domain.LevelError, Message: message})
		return ExitProblems
	}
	switch {
	case strings.HasPrefix(path, "content."):
		name := strings.TrimPrefix(path, "content.")
		if strings.HasPrefix(name, "x-") {
			return ExitOK
		}
		for i := range t.Fields {
			if t.Fields[i].Name == name {
				return ExitOK
			}
		}
		return fail(domain.RuleSchema, fmt.Sprintf("type %q has no field %q", t.Name, name))
	case strings.HasPrefix(path, "keys."):
		name := strings.TrimPrefix(path, "keys.")
		allowed := false
		for _, binding := range t.Keys {
			if binding.Name == name {
				allowed = true
			}
		}
		if !allowed {
			return fail(domain.RuleKey, fmt.Sprintf("type %q does not allow key %q", t.Name, name))
		}
		if _, p, err := w.src.keyDef(name); err != nil {
			return w.c.Report(err)
		} else if p != nil {
			return fail(domain.RuleKey, fmt.Sprintf("key definition %q is not registered", name))
		}
		return ExitOK
	case strings.HasPrefix(path, "links."):
		relation := strings.TrimPrefix(path, "links.")
		for _, declared := range t.Relations {
			if declared.Name == relation {
				return ExitOK
			}
		}
		return fail(domain.RuleLink, fmt.Sprintf("type %q does not declare relation %q", t.Name, relation))
	}
	return ExitOK
}

func unsettablePath(path string) bool {
	switch path {
	case "title", "summary", "tags":
		return true
	}
	return strings.HasPrefix(path, "keys.") && len(path) > 5 ||
		strings.HasPrefix(path, "content.") && len(path) > 8 ||
		strings.HasPrefix(path, "links.") && len(path) > 6 ||
		strings.HasPrefix(path, "x-") && len(path) > 2
}

func entryRemoveCommand() *Command {
	return &Command{
		Name:    "entry remove",
		Summary: "Propose removing entries",
		Usage:   "entry remove [--yes] [--cleanup] [--dry-run] [--message <text>] [--force --reason <text>] [--wait] <id|slug>...",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteEntry,
		Flags: append([]Flag{
			{Name: "yes", Help: "Remove without asking, off a terminal"},
			{Name: "cleanup", Help: "Remove the incoming links in the same change"},
		}, writeCommandFlags()...),
		Notes: "Asks on a terminal and needs --yes elsewhere (without --yes, exit 2). Removing an entry other entries " +
			"link to is refused, naming the referrers, unless --cleanup is given: it reads the incoming links, with " +
			"each referrer's revision, and adds the link removals to the same change, so the whole operation is " +
			"atomic. --force skips policy checks, not the link rule; --dry-run prints the change and its cleanup and " +
			"sends nothing.",
		Run: runEntryRemove,
	}
}

func runEntryRemove(c *Context) int {
	force, reason, code := forceArgs(c)
	if code != ExitOK {
		return code
	}
	if c.Flags.Bool("dry-run") && c.Flags.Bool("wait") {
		return c.Usage("--dry-run sends nothing, so --wait has nothing to wait for")
	}
	if len(c.Args) == 0 {
		return c.Usage("name at least one entry")
	}
	dry := c.Flags.Bool("dry-run")
	yes := c.Flags.Bool("yes")
	if !dry && !yes && !(c.Env.StdinTTY && c.Env.StderrTTY) {
		return c.Usage("removing entries off a terminal needs --yes")
	}
	w, code := c.newWriter(dry)
	if w == nil {
		return code
	}
	defer w.close()
	var entries []*domain.Entry
	seen := map[string]bool{}
	for _, ref := range c.Args {
		entry, p, err := w.publishedEntry(ref)
		if err != nil {
			return c.Report(err)
		}
		if p != nil {
			if add, ok := w.src.pending().Add(ref); ok {
				return w.pendingAddRefusal(add, "remove")
			}
			w.c.Problem(*p)
			return ExitProblems
		}
		if seen[entry.ID] {
			continue
		}
		seen[entry.ID] = true
		entries = append(entries, entry)
	}
	removed := make(map[string]bool, len(entries))
	for _, entry := range entries {
		removed[entry.ID] = true
	}
	// Incoming links, grouped by the referrer that has to change.
	referrers := map[string]map[string]bool{}
	var refusal []string
	for _, entry := range entries {
		refs, err := w.incoming(entry.ID)
		if err != nil {
			return c.Report(err)
		}
		for _, ref := range refs {
			if removed[ref.FromID] {
				continue
			}
			if referrers[ref.FromID] == nil {
				referrers[ref.FromID] = map[string]bool{}
			}
			referrers[ref.FromID][entry.ID] = true
			from := ref.FromID
			if referrer, p, err := w.publishedEntry(ref.FromID); err == nil && p == nil {
				from = referrer.Slug
			}
			refusal = append(refusal, entry.Slug+" ← "+from+"/"+ref.Relation)
		}
	}
	if len(referrers) > 0 && !c.Flags.Bool("cleanup") {
		sort.Strings(refusal)
		w.c.Problem(domain.Problem{Path: w.src.where(), Rule: domain.RuleLink, Level: domain.LevelError,
			Message: fmt.Sprintf("%d %s %s still referenced: %s; pass --cleanup to remove the links in the same change",
				len(referrers), plural(len(referrers), "entry"), verbFor(len(referrers), "is", "are"), strings.Join(refusal, ", "))})
		return ExitProblems
	}
	if !dry && !yes {
		ok, asked := c.confirm(fmt.Sprintf("remove %d %s?", len(entries), plural(len(entries), "entry")))
		if !asked {
			return c.Usage("removing %d %s off a terminal needs --yes", len(entries), plural(len(entries), "entry"))
		}
		if !ok {
			c.Diag.Errorf("nothing removed")
			return ExitProblems
		}
	}
	ops := make([]domain.Op, 0, len(entries)+len(referrers))
	if c.Flags.Bool("cleanup") {
		froms := make([]string, 0, len(referrers))
		for from := range referrers {
			froms = append(froms, from)
		}
		sort.Strings(froms)
		for _, from := range froms {
			before, p, err := w.publishedEntry(from)
			if err != nil {
				return c.Report(err)
			}
			if p != nil {
				w.c.Problem(*p)
				return ExitProblems
			}
			after := entryCopy(before)
			kept := after.Links[:0]
			for _, link := range after.Links {
				if !referrers[from][link.Target] {
					kept = append(kept, link)
				}
			}
			after.Links = kept
			ops = append(ops, domain.Op{Op: domain.OpSet, EntryID: before.ID, BaseRev: before.Rev, Before: before, After: after})
		}
	}
	for _, entry := range entries {
		ops = append(ops, domain.Op{Op: domain.OpRemove, EntryID: entry.ID, BaseRev: entry.Rev, Before: entry})
	}
	message := c.Flags.String("message")
	if message == "" {
		if len(entries) == 1 {
			message = "Remove " + entries[0].Slug
		} else {
			message = fmt.Sprintf("Remove %d entries", len(entries))
		}
	}
	change, err := w.newChange(message, ops)
	if err != nil {
		return c.Fail(err)
	}
	if code, err := w.check(change); err != nil {
		return c.Fail(err)
	} else if code != ExitOK {
		return code
	}
	return w.submit(change, force, reason, c.Flags.Bool("wait"))
}

// incoming reads the links pointing at an entry: from the server with the
// entry, or offline from the cache's link table.
func (w *writer) incoming(id string) ([]domain.LinkRef, error) {
	if w.src.offline {
		return w.src.cache.World(w.c.Ctx).IncomingLinks(id), nil
	}
	var resp api.EntryResponse
	q := url.Values{"incoming": {"1"}}
	if err := w.src.api.Get(w.c.Ctx, client.Path("entries", id), q, &resp); err != nil {
		return nil, err
	}
	return resp.Incoming, nil
}

func entryRevertCommand() *Command {
	return &Command{
		Name:    "entry revert",
		Summary: "Propose restoring an entry to an earlier revision (admin)",
		Usage:   "entry revert [flags] <id|slug> <rev>",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteEntry,
		Flags: append([]Flag{
			{Name: "message", Value: "<text>", Help: "The revert change's message; required"},
		}, writeFlagsWithoutMessage()...),
		Notes: "Admin only. Creates a change whose op restores the entry to the given revision; the change is " +
			"checked and reviewed like any other, and --force follows the same force policy and needs --reason. " +
			"A message is required. Reverting does not rewrite history.",
		Run: runEntryRevert,
	}
}

func runEntryRevert(c *Context) int {
	force, reason, code := forceArgs(c)
	if code != ExitOK {
		return code
	}
	if c.Flags.Bool("dry-run") && c.Flags.Bool("wait") {
		return c.Usage("--dry-run sends nothing, so --wait has nothing to wait for")
	}
	if len(c.Args) != 2 {
		return c.Usage("name an entry and the revision to restore")
	}
	message := strings.TrimSpace(c.Flags.String("message"))
	if message == "" {
		return c.Usage("--message is required for a revert")
	}
	ref, rev := c.Args[0], c.Args[1]
	dry := c.Flags.Bool("dry-run")
	w, code := c.newWriter(dry)
	if w == nil {
		return code
	}
	defer w.close()
	if !w.src.offline {
		if code := w.requireScope("admin"); code != ExitOK {
			return code
		}
	}
	target, code := w.revision(ref, rev)
	if code != ExitOK {
		return code
	}
	// A revision exists, so a missing published entry means the entry was
	// removed; the revert re-adds the revision (.design/07).
	published, _, err := w.publishedEntry(ref)
	if err != nil {
		return c.Report(err)
	}
	var op domain.Op
	if published == nil {
		// The entry was removed: a revert re-adds the revision.
		after := entryCopy(target)
		after.Rev, after.CreatedAt, after.UpdatedAt = "", "", ""
		after.Status = domain.StatusPublished
		op = domain.Op{Op: domain.OpAdd, EntryID: after.ID, After: after}
	} else {
		if published.Rev == target.Rev {
			w.c.Problem(domain.Problem{Path: w.src.where(), Rule: domain.RuleInput, Level: domain.LevelError,
				Message: fmt.Sprintf("entry %s is already at %s", published.Slug, target.Rev)})
			return ExitProblems
		}
		after := entryCopy(target)
		after.ID, after.Type, after.Slug = published.ID, published.Type, published.Slug
		after.CreatedAt, after.UpdatedAt, after.Rev = published.CreatedAt, published.UpdatedAt, ""
		after.Status = domain.StatusPublished
		op = domain.Op{Op: domain.OpSet, EntryID: published.ID, BaseRev: published.Rev, Before: published, After: after}
	}
	change, err := w.newChange(message, []domain.Op{op})
	if err != nil {
		return c.Fail(err)
	}
	if code, err := w.check(change); err != nil {
		return c.Fail(err)
	} else if code != ExitOK {
		return code
	}
	return w.submit(change, force, reason, c.Flags.Bool("wait"))
}

// revision reads one entry revision from the server. The endpoint is the
// client's way to hold the snapshot a revert restores
// (.design/09-api.md).
func (w *writer) revision(ref, rev string) (*domain.Entry, int) {
	if w.src.offline {
		w.c.Problem(domain.Problem{Path: w.src.where(), Rule: RuleNotSynced, Level: domain.LevelError,
			Message: "knowledgebase entry revert needs the server's revision snapshots; run it online"})
		return nil, ExitProblems
	}
	var entry domain.Entry
	err := w.src.api.Get(w.c.Ctx, client.Path("entries", ref, "history", rev), nil, &entry)
	if client.NotFound(err) {
		w.c.Problem(domain.Problem{Path: w.src.where(), Rule: domain.RuleExists, Level: domain.LevelError,
			Message: fmt.Sprintf("no revision %s of %s", rev, ref)})
		return nil, ExitProblems
	}
	if err != nil {
		return nil, w.c.Report(err)
	}
	return &entry, ExitOK
}

// writeFlagsWithoutMessage is writeCommandFlags for entry revert, which requires
// --message and lists it first.
func writeFlagsWithoutMessage() []Flag {
	var out []Flag
	for _, f := range writeCommandFlags() {
		if f.Name != "message" {
			out = append(out, f)
		}
	}
	return out
}

// entryCopy copies an entry deeply enough to edit.
func entryCopy(e *domain.Entry) *domain.Entry {
	if e == nil {
		return nil
	}
	out := *e
	out.Tags = append([]string(nil), e.Tags...)
	out.Links = append([]domain.Link(nil), e.Links...)
	out.Keys = make(map[string][]string, len(e.Keys))
	for name, values := range e.Keys {
		out.Keys[name] = append([]string(nil), values...)
	}
	if e.Content != nil {
		out.Content = make(map[string]any, len(e.Content))
		for name, value := range e.Content {
			out.Content[name] = value
		}
	}
	if e.Extra != nil {
		out.Extra = make(map[string]json.RawMessage, len(e.Extra))
		for name, value := range e.Extra {
			out.Extra[name] = value
		}
	}
	return &out
}

// stripOverlay turns a pending view back into an entry a change may carry:
// published, with no pending_change member.
func stripOverlay(e *domain.Entry) *domain.Entry {
	out := entryCopy(e)
	if out == nil {
		return nil
	}
	out.Status = domain.StatusPublished
	// The server computes the revision and the time when it applies; a
	// submitted after snapshot carries neither.
	out.Rev, out.UpdatedAt = "", ""
	if out.Extra != nil {
		delete(out.Extra, "pending_change")
		if len(out.Extra) == 0 {
			out.Extra = nil
		}
	}
	return out
}
