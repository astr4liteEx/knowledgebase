package cli

import (
	"bytes"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/jsonl"
	kbrender "github.com/astr4liteEx/knowledgebase/internal/render"
)

// renderFilterFlags are render's selection filters. It takes no --sort or
// --limit, so its order is entry get's default: type, then slug.
var renderFilterFlags = []string{"type", "tag", "all-tags", "key", "query"}

func renderCommand() *Command {
	return &Command{
		Name:    "render",
		Summary: "Render selected entries as a document, or as records with --json",
		Usage: "render [<id|slug>...] [--type <type>]... [--tag <tag>]... [--all-tags] [--key <name>=<value>]... " +
			"[--query <text>] [--format <name>] [--out <file>] [--include-pending|--published-only]",
		// The type or flags select a document format or records; there is no
		// single output format to advertise.
		Roles: []string{"source"},
		Args:  CompleteEntry,
		Flags: []Flag{
			{Name: "type", Value: "<type>", Help: "Entries of this type; several OR together", Repeat: true, Complete: CompleteType},
			{Name: "tag", Value: "<tag>", Help: "Entries with this tag; several OR together", Repeat: true, Complete: CompleteTag},
			{Name: "all-tags", Help: "Entries with every --tag, not any"},
			{Name: "key", Value: "<name>=<value>", Help: "Entries with this exact key value; values of one key OR, keys AND", Repeat: true},
			{Name: "query", Value: "<text>", Help: "Full-text search over titles, summaries, content, tags and keys"},
			{Name: "format", Value: "<name>", Help: "A renderer, or json for kb-entry records; the type's default when left out", Complete: CompleteFormat},
			{Name: "out", Value: "<file>", Help: "Write the output here, atomically; stdout otherwise", Complete: CompleteFiles},
			{Name: "include-pending", Help: "Include the client's own pending entries, marked (the default)"},
			{Name: "published-only", Help: "Leave the client's own pending entries out"},
		},
		Notes: "Selects entries by name or with filters, as knowledgebase entry get does, and renders them with one of the type's " +
			"formats. --format defaults to the type's default; json prints kb-entry records and always works across " +
			"types. An entry-scope format concatenates one document per entry with a blank line; a selection-scope " +
			"format gets one document (and a selection scan needs one type). With --json a non-json format emits one " +
			"kb-render record per entry, or one record named by the first entry for a selection document. --out writes " +
			"the output atomically; on any render error nothing is written. Your own pending entries are included and " +
			"warned about; --published-only leaves them out.",
		Run: runRender,
	}
}

func runRender(c *Context) int {
	if c.Flags.Bool("include-pending") && c.Flags.Bool("published-only") {
		return c.Usage("--include-pending and --published-only say opposite things")
	}
	if len(c.Args) > 0 {
		for _, name := range renderFilterFlags {
			if c.Flags.Has(name) {
				return c.Usage("name entries or select them with --%s, not both", name)
			}
		}
	}
	filter, code := c.entryFilter()
	if code != ExitOK {
		return code
	}
	out := c.Flags.String("out")
	s, code := c.source()
	if s == nil {
		return code
	}
	defer s.close()
	if code != ExitOK {
		return code
	}
	s.publishedOnly = c.Flags.Bool("published-only")
	entries, failed, code := c.readSelection(s, filter)
	if code != ExitOK {
		return code
	}
	if failed {
		return ExitProblems // render is all or nothing: no partial document
	}
	if !s.publishedOnly {
		c.warnPending(entries)
	}
	format := strings.TrimSpace(c.Flags.String("format"))
	if len(entries) == 0 {
		if c.JSON {
			return c.outputRenderRecords(out, nil)
		}
		return c.outputDocument(out, "")
	}
	// json is the record view and needs no type definition.
	if format == "json" {
		return c.outputEntries(out, entries)
	}
	types := make(map[string]*domain.Type)
	for _, entry := range entries {
		if _, ok := types[entry.Type]; ok {
			continue
		}
		typ, p, err := s.typeDef(entry.Type)
		if err != nil {
			return c.Report(err)
		}
		if p != nil {
			c.Problem(*p)
			failed = true
			continue
		}
		types[entry.Type] = typ
	}
	if failed {
		return ExitProblems
	}
	if format == "" {
		first := types[entries[0].Type].DefaultFormat
		for _, entry := range entries {
			if got := types[entry.Type].DefaultFormat; got != first {
				return c.Usage("the selection spans types whose default formats differ (%s and %s); give --format",
					first, got)
			}
		}
		format = first
	}
	if format == "json" {
		return c.outputEntries(out, entries)
	}
	// A selection-scope template has one type's entries in view; mixing
	// types would make one type's template see another's entries.
	if len(types) > 1 {
		names := make([]string, 0, len(types))
		for name := range types {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if selection, defined := renderScope(types[name], format); defined && selection {
				return c.Usage("format %q is a selection format in type %q; render one type at a time", format, name)
			}
		}
	}
	// The world resolves types and link targets for every template.
	w, kept, problems, err := s.world(entries, true)
	if err != nil {
		return c.Report(err)
	}
	for _, problem := range problems {
		if problem.Path == "" || problem.Path == "-" {
			problem.Path = s.where()
		}
		c.Problem(*problem)
		failed = true
	}
	if failed {
		return ExitProblems
	}
	if len(types) == 1 {
		typ := types[entries[0].Type]
		selection, _ := renderScope(typ, format)
		return c.renderOneType(out, w, typ, kept, format, selection, s.where())
	}
	engine := c.engine()
	var docs []string
	var recs []domain.Render
	for _, entry := range kept {
		typ := types[entry.Type]
		doc, p := engine.Render(c.Ctx, w, typ, []*domain.Entry{entry}, format)
		if p.HasErrors() {
			c.reportRenderProblems(p, s.where())
			failed = true
			continue
		}
		docs = append(docs, doc)
		recs = append(recs, domain.Render{
			Kind: domain.KindRender, SchemaVersion: domain.SchemaVersion,
			EntryID: entry.ID, Format: format, Content: doc,
		})
	}
	if failed {
		return ExitProblems
	}
	if c.JSON {
		return c.outputRenderRecords(out, recs)
	}
	doc := strings.Join(docs, "\n")
	if len(doc) > kbrender.DefaultMaxOutput {
		c.Problem(domain.Problem{Path: s.where(), Rule: domain.RuleRender, Level: domain.LevelError,
			Message: fmt.Sprintf("render output exceeds %d bytes", kbrender.DefaultMaxOutput)})
		return ExitProblems
	}
	return c.outputDocument(out, doc)
}

// renderScope reports whether format is a selection-scope renderer for the
// type. defined is false for the built-in markdown and text, which an entry
// template may replace.
func renderScope(typ *domain.Type, format string) (selection, defined bool) {
	renderer, ok := typ.Renderers[format]
	if !ok {
		return false, false
	}
	return renderer.ScopeOrEntry() == domain.ScopeSelection, true
}

// renderOneType renders a selection whose entries share one type. An
// entry-scope format concatenates per-entry documents; a selection-scope
// format produces one. --json makes kb-render records instead of a document.
func (c *Context) renderOneType(out string, w domain.World, typ *domain.Type, entries []*domain.Entry, format string, selection bool, where string) int {
	engine := c.engine()
	if c.JSON {
		if selection {
			doc, p := engine.Render(c.Ctx, w, typ, entries, format)
			if p.HasErrors() {
				c.reportRenderProblems(p, where)
				return ExitProblems
			}
			return c.outputRenderRecords(out, []domain.Render{{
				Kind: domain.KindRender, SchemaVersion: domain.SchemaVersion,
				EntryID: entries[0].ID, Format: format, Content: doc,
			}})
		}
		var recs []domain.Render
		failed := false
		for _, entry := range entries {
			doc, p := engine.Render(c.Ctx, w, typ, []*domain.Entry{entry}, format)
			if p.HasErrors() {
				c.reportRenderProblems(p, where)
				failed = true
				continue
			}
			recs = append(recs, domain.Render{
				Kind: domain.KindRender, SchemaVersion: domain.SchemaVersion,
				EntryID: entry.ID, Format: format, Content: doc,
			})
		}
		if failed {
			return ExitProblems
		}
		return c.outputRenderRecords(out, recs)
	}
	doc, p := engine.Render(c.Ctx, w, typ, entries, format)
	if p.HasErrors() {
		c.reportRenderProblems(p, where)
		return ExitProblems
	}
	return c.outputDocument(out, doc)
}

// reportRenderProblems shows render problems with the path knowledgebase looked at.
func (c *Context) reportRenderProblems(problems domain.Problems, where string) {
	for _, problem := range problems {
		if problem.Path == "" || problem.Path == "-" {
			problem.Path = where
		}
		c.Problem(problem)
	}
}

// outputEntries writes kb-entry records: stdout, or an atomic file.
func (c *Context) outputEntries(out string, entries []*domain.Entry) int {
	if out == "" || out == "-" {
		for _, entry := range entries {
			if c.Out.Record(entry) != nil || c.Out.Broken() {
				break
			}
		}
		return ExitOK
	}
	var buf bytes.Buffer
	w := jsonl.NewWriter(&buf)
	for _, entry := range entries {
		if err := w.Encode(entry); err != nil {
			return c.Fail(err)
		}
	}
	if err := writeAtomic(out, buf.Bytes()); err != nil {
		return c.Fail(err)
	}
	return ExitOK
}

// outputRenderRecords writes kb-render records: stdout, or an atomic file.
func (c *Context) outputRenderRecords(out string, records []domain.Render) int {
	if out == "" || out == "-" {
		for i := range records {
			if c.Out.Record(records[i]) != nil || c.Out.Broken() {
				break
			}
		}
		return ExitOK
	}
	var buf bytes.Buffer
	w := jsonl.NewWriter(&buf)
	for i := range records {
		if err := w.Encode(records[i]); err != nil {
			return c.Fail(err)
		}
	}
	if err := writeAtomic(out, buf.Bytes()); err != nil {
		return c.Fail(err)
	}
	return ExitOK
}

// outputDocument writes a rendered document to stdout or an atomic file. A
// broken pipe is the reader going away, which is a quiet end.
func (c *Context) outputDocument(out, doc string) int {
	if out == "" || out == "-" {
		if _, err := io.WriteString(c.Env.Stdout, doc); err != nil && !isBrokenPipe(err) {
			return c.Fail(err)
		}
		return ExitOK
	}
	if err := writeAtomic(out, []byte(doc)); err != nil {
		return c.Fail(err)
	}
	return ExitOK
}
