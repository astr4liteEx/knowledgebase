package cli

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func entryExtrasCommand() *Command {
	return &Command{
		Name:    "entry extras",
		Summary: "List or edit an entry's x-* extras",
		Usage:   "entry extras [flags] <id|slug> [--set <name>=<json>]... [--unset <name>]...",
		Output:  "records",
		Roles:   []string{"source", "sink"},
		Args:    CompleteEntry,
		Flags: append([]Flag{
			{Name: "set", Value: "<name>=<json>", Help: "Set x-<name> or content.x-<name>; repeatable", Repeat: true},
			{Name: "unset", Value: "<name>", Help: "Remove x-<name> or content.x-<name>; repeatable", Repeat: true},
		}, writeCommandFlags()...),
		Notes: "Without --set or --unset, prints one kb-extra record per x-* member, with scope entry or content. " +
			"With an edit, stages one change that keeps every other extra and field. A value that parses as JSON " +
			"is kept as JSON and plain text becomes a JSON string. x-kb-used is KB metadata; use entry field add " +
			"and entry field remove for it. --dry-run prints the change and sends nothing.",
		Run: runEntryExtras,
	}
}

func runEntryExtras(c *Context) int {
	sets, unsets := c.Flags.Strings("set"), c.Flags.Strings("unset")
	if len(c.Args) != 1 {
		return c.Usage("name one entry")
	}
	ref := c.Args[0]
	if len(sets) == 0 && len(unsets) == 0 {
		if c.Flags.Bool("dry-run") || c.Flags.Bool("wait") || c.Flags.String("message") != "" {
			return c.Usage("--dry-run, --wait and --message need --set or --unset")
		}
		return listExtras(c, ref)
	}
	for _, pair := range sets {
		name, raw, ok := strings.Cut(pair, "=")
		if !ok || name == "" {
			return c.Usage("--set takes <name>=<json>")
		}
		if name == domain.UsedFieldsMember {
			return c.Usage("%s is KB metadata; use entry field add", name)
		}
		if !extraName(name) {
			return c.Usage("--set takes x-<name> or content.x-<name>, not %s", name)
		}
		if raw == "" && !strings.HasPrefix(name, "content.") {
			// An empty top-level value is the JSON null only when written
			// literally; keep the usual parse rule and refuse ambiguity.
			return c.Usage("--set %s needs a JSON value", name)
		}
	}
	for _, name := range unsets {
		if name == domain.UsedFieldsMember {
			return c.Usage("%s is KB metadata; use entry field remove", name)
		}
		if !extraName(name) {
			return c.Usage("--unset takes x-<name> or content.x-<name>, not %s", name)
		}
	}
	dry := c.Flags.Bool("dry-run")
	w, code := c.newWriter(dry)
	if w == nil {
		return code
	}
	defer w.close()
	published, view, _, code := w.entryForEdit(ref)
	if code != ExitOK {
		return code
	}
	if published == nil {
		return ExitProblems
	}
	after := stripOverlay(view)
	for _, pair := range sets {
		name, raw, _ := strings.Cut(pair, "=")
		if code := setExtraValue(after, name, raw); code != ExitOK {
			return code
		}
	}
	for _, name := range unsets {
		deleteExtraValue(after, name)
	}
	change, err := w.newChange(c.changeMessage("Update "+after.Slug+" extras"), []domain.Op{{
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
	return w.submit(change, c.Flags.Bool("wait"))
}

// extraName accepts the two extra paths entry add uses.
func extraName(name string) bool {
	return strings.HasPrefix(name, "x-") && len(name) > 2 ||
		strings.HasPrefix(name, "content.x-") && len(name) > len("content.x-")
}

func setExtraValue(entry *domain.Entry, name, raw string) int {
	if strings.HasPrefix(name, "content.x-") {
		field := strings.TrimPrefix(name, "content.")
		if entry.Content == nil {
			entry.Content = map[string]any{}
		}
		entry.Content[field] = extraContentValue(raw)
		return ExitOK
	}
	value, err := extraJSON(raw)
	if err != nil {
		return ExitUsage
	}
	if entry.Extra == nil {
		entry.Extra = map[string]json.RawMessage{}
	}
	entry.Extra[name] = value
	return ExitOK
}

func deleteExtraValue(entry *domain.Entry, name string) {
	if strings.HasPrefix(name, "content.x-") {
		delete(entry.Content, strings.TrimPrefix(name, "content."))
		return
	}
	delete(entry.Extra, name)
}

func listExtras(c *Context, ref string) int {
	s, code := c.source()
	if s == nil {
		return code
	}
	defer s.close()
	entry, p, err := s.entry(ref)
	if err != nil {
		return c.Fail(err)
	}
	if p != nil {
		c.Problem(*p)
		return ExitProblems
	}
	top, err := entry.TopLevelExtras()
	if err != nil {
		return c.Fail(err)
	}
	content, err := entry.ContentExtras()
	if err != nil {
		return c.Fail(err)
	}
	names := make([]string, 0, len(top))
	for name := range top {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := c.Out.Record(map[string]any{
			"kind": "kb-extra", "entry_id": entry.ID, "scope": "entry", "name": name, "value": top[name],
		}); err != nil {
			return c.Fail(err)
		}
	}
	names = names[:0]
	for name := range content {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := c.Out.Record(map[string]any{
			"kind": "kb-extra", "entry_id": entry.ID, "scope": "content", "name": name, "value": content[name],
		}); err != nil {
			return c.Fail(err)
		}
	}
	return ExitOK
}

func entryFieldsCommand() *Command {
	return &Command{
		Name:       "entry fields",
		Summary:    "List the fields an entry uses",
		Usage:      "entry fields [--all] <id|slug>",
		Output:     "records",
		Roles:      []string{"source"},
		Args:       CompleteEntry,
		FlagsFirst: true,
		Flags: []Flag{
			{Name: "all", Help: "List unused optional fields too, as the add-field candidates"},
		},
		Notes: "Prints one kb-field record per field in type order. Required fields and used optional fields are " +
			"shown; with --all, optional fields the entry does not use are shown with used false. Add a field to " +
			"one entry with entry field add and clear it with entry field remove; the type keeps every field " +
			"definition either way.",
		Run: runEntryFields,
	}
}

func runEntryFields(c *Context) int {
	if len(c.Args) != 1 {
		return c.Usage("name one entry")
	}
	s, code := c.source()
	if s == nil {
		return code
	}
	defer s.close()
	entry, p, err := s.entry(c.Args[0])
	if err != nil {
		return c.Fail(err)
	}
	if p != nil {
		c.Problem(*p)
		return ExitProblems
	}
	typ, p, err := s.typeDef(entry.Type)
	if err != nil {
		return c.Fail(err)
	}
	if p != nil {
		c.Problem(*p)
		return ExitProblems
	}
	all := c.Flags.Bool("all")
	for i := range typ.Fields {
		field := &typ.Fields[i]
		value, present := entry.Content[field.Name]
		used := field.Required || entry.FieldUsed(field.Name) || present
		if !all && !used {
			continue
		}
		record := map[string]any{
			"kind": "kb-field", "entry_id": entry.ID, "name": field.Name,
			"label": field.LabelText(), "type": field.Type,
			"required": field.Required, "used": used,
		}
		if present {
			record["value"] = value
		}
		if err := c.Out.Record(record); err != nil {
			return c.Fail(err)
		}
	}
	return ExitOK
}

func entryFieldCommand() *Command {
	return &Command{
		Name:       "entry field",
		Summary:    "Add or remove an optional field on one entry",
		Usage:      "entry field <add|remove> [flags] <id|slug> <field> [<value>...]",
		Output:     "records",
		Roles:      []string{"sink"},
		Args:       CompleteEntry,
		FlagsFirst: true,
		Flags:      writeCommandFlags(),
		Notes: "add marks an optional type field as used by this entry and, when values follow, sets them; " +
			"remove clears the value and the used mark. A required field is always used and is edited with " +
			"entry set content.<field>; an undeclared field or an x-* name is refused. The type definition keeps " +
			"every field, unused ones included. --dry-run prints the change and sends nothing.",
		Run: runEntryField,
	}
}

func runEntryField(c *Context) int {
	if len(c.Args) < 3 {
		return c.Usage("entry field takes add or remove, an entry and a field")
	}
	action, ref, name := c.Args[0], c.Args[1], c.Args[2]
	values := c.Args[3:]
	if action != "add" && action != "remove" {
		return c.Usage("entry field takes add or remove, not %q", action)
	}
	if strings.HasPrefix(name, "x-") {
		return c.Usage("%s is an extra; use entry extras", name)
	}
	if action == "remove" && len(values) > 0 {
		return c.Usage("entry field remove takes no value")
	}
	dry := c.Flags.Bool("dry-run")
	w, code := c.newWriter(dry)
	if w == nil {
		return code
	}
	defer w.close()
	published, view, _, code := w.entryForEdit(ref)
	if code != ExitOK {
		return code
	}
	if published == nil {
		return ExitProblems
	}
	typ, p, err := w.src.typeDef(published.Type)
	if err != nil {
		return c.Fail(err)
	}
	if p != nil {
		c.Problem(*p)
		return ExitProblems
	}
	field, ok := declaredField(typ, name)
	if !ok {
		return c.Usage("type %q has no field %q", typ.Name, name)
	}
	if field.Required {
		return c.Usage("field %q is required and always used; use entry set content.%s", name, name)
	}
	after := stripOverlay(view)
	if action == "add" {
		if len(values) > 0 {
			value, ok := fieldValue(typ, name, values)
			if !ok {
				return c.Usage("content.%s takes one value; the field is not a list", name)
			}
			if after.Content == nil {
				after.Content = map[string]any{}
			}
			after.Content[name] = value
		}
		after.MarkFieldUsed(name, true)
	} else {
		delete(after.Content, name)
		after.MarkFieldUsed(name, false)
	}
	change, err := w.newChange(c.changeMessage(fieldMessage(action, after.Slug, name)), []domain.Op{{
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
	return w.submit(change, c.Flags.Bool("wait"))
}

func fieldMessage(action, slug, name string) string {
	if action == "add" {
		return fmt.Sprintf("Add field %s to %s", name, slug)
	}
	return fmt.Sprintf("Remove field %s from %s", name, slug)
}

func declaredField(typ *domain.Type, name string) (*domain.Field, bool) {
	for i := range typ.Fields {
		if typ.Fields[i].Name == name {
			return &typ.Fields[i], true
		}
	}
	return nil, false
}
