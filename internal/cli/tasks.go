package cli

import (
	"encoding/json"
	"io"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	kbrender "github.com/astr4liteEx/knowledgebase/internal/render"
)

// tasksCommand is the local product's front door: the common tasks and the
// command that starts each one, grouped by what a person wants to do rather
// than by the data model. It reads nothing and writes nothing.
func tasksCommand() *Command {
	return &Command{
		Name:    "tasks",
		Summary: "Show the main local tasks and the command that starts each",
		Usage:   "tasks",
		Output:  "text",
		Roles:   []string{"source"},
		Notes: "Prints a short task index: find and select entries, add an entry, author a type, " +
			"key or extras, review and apply a change, and inspect the local database. No database " +
			"or terminal is needed. Run a command's --help for its flags.",
		Run: runTasks,
	}
}

func runTasks(c *Context) int {
	if len(c.Args) > 0 {
		return c.Usage("tasks takes no arguments")
	}
	if _, err := io.WriteString(c.Env.Stdout, tasksText); err != nil {
		if isBrokenPipe(err) {
			return ExitOK
		}
		return c.Fail(err)
	}
	return ExitOK
}

const tasksText = `knowledgebase tasks

Find and select
  entry pick [--type <type>] [--tag <tag>] [--multi] [--ids]
  entry get [<id|slug>...] [--type <type>] [--query <text>] [--emit <name>]
  search <words> [--type <type>] [--tag <tag>] [--limit <n>]
  entry history <id|slug>
  log

Add or edit an entry
  entry add --type <type> --title <title> --field <name>=<value> [--wait]
  entry set <id|slug> <name>=<value>...
  entry unset <id|slug> <name>...
  entry remove <id|slug>

Author a type, key or extras
  type new <name> [--title <title>]            # starter YAML for type set
  type get <name> --format yaml > type.yaml    # edit an existing type
  type set type.yaml [--if-rev <rev>]
  key new <name> [--title <title>]             # starter kb-key record for key set
  key get <name> > key.json                    # edit an existing key
  key set key.json [--if-rev <rev>]
  entry extras <id|slug> [--set x-<name>=<json>] [--unset x-<name>]
  entry fields <id|slug> [--all]

Review and settle a change
  change get
  change validate <id>; change check <id>; change diff <id>
  change apply <id>
  change undo <id>

Back up, restore and move data
  backup [--dir <dir>]                        # consistent snapshot, verified and hashed
  restore [--yes] <file>                      # replace the database from a snapshot
  verify [<file>]                             # integrity check, live database or snapshot
  export [<file>]                             # types, keys and published entries (stdout without a file)
  import [--dry-run] <file>                   # validate and import an export

Inspect the local database
  status
  config get
  version

There is no server, account, token or network step. A local write takes the
data-directory lock; reads are lockless. Run a command with --help for its
flags and --describe for its record contract.
`

// typeNewCommand and keyNewCommand are authoring entry points: they print a
// starter definition, so a person does not have to guess the shape before
// type set or key set can take it.
func typeNewCommand() *Command {
	return &Command{
		Name:    "type new",
		Summary: "Print a starter type definition in the YAML authoring form",
		Usage:   "type new [--title <title>] <name>",
		Output:  "text",
		Roles:   []string{"source"},
		Flags: []Flag{
			{Name: "title", Value: "<title>", Help: "The type's display title; derived from the name when left out"},
		},
		Notes: "Prints one starter type: its name and title, one required Markdown field called body, and the " +
			"inherited checks. Edit it and pass it to type set; no database is read or written. The name must " +
			"be a lower-case slug.",
		Run: runTypeNew,
	}
}

func runTypeNew(c *Context) int {
	if len(c.Args) != 1 {
		return c.Usage("name one type")
	}
	name := c.Args[0]
	if !domain.IsSlug(name) {
		return c.Usage("type name %q must be a lower-case slug", name)
	}
	title := strings.TrimSpace(c.Flags.String("title"))
	if title == "" {
		title = titleFromSlug(name)
	}
	inherit := true
	typ := &domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
		Name: name, Title: title,
		Fields: []domain.Field{{Name: "body", Label: "Body", Type: domain.FieldMarkdown, Required: true}},
		Checks: domain.CheckBinding{Inherit: &inherit},
	}
	data, err := kbrender.EncodeTypeYAML(typ)
	if err != nil {
		return c.Fail(err)
	}
	if _, err := c.Env.Stdout.Write(data); err != nil {
		if isBrokenPipe(err) {
			return ExitOK
		}
		return c.Fail(err)
	}
	return ExitOK
}

func keyNewCommand() *Command {
	return &Command{
		Name:    "key new",
		Summary: "Print a starter key definition record",
		Usage:   "key new [--title <title>] <name>",
		Output:  "text",
		Roles:   []string{"source"},
		Flags: []Flag{
			{Name: "title", Value: "<title>", Help: "The key's display title; derived from the name when left out"},
		},
		Notes: "Prints one kb-key record: its name and title, the default trim normalisation and no input path " +
			"or pattern. Edit it, set input to the scanner field it reads and pass it to key set; no database " +
			"is read or written. The name is a dotted lower-case namespace.",
		Run: runKeyNew,
	}
}

func runKeyNew(c *Context) int {
	if len(c.Args) != 1 {
		return c.Usage("name one key")
	}
	name := c.Args[0]
	title := strings.TrimSpace(c.Flags.String("title"))
	if title == "" {
		title = titleFromSlug(name)
	}
	key := &domain.KeyDef{
		Kind: domain.KindKey, SchemaVersion: domain.SchemaVersion,
		Name: name, Title: title, Normalize: domain.NormalizeTrim,
	}
	if problems := domain.ValidateKeyDef(key); problems.HasErrors() {
		return c.Usage("%s", problems[0].Message)
	}
	data, err := json.MarshalIndent(key, "", "  ")
	if err != nil {
		return c.Fail(err)
	}
	data = append(data, '\n')
	if _, err := c.Env.Stdout.Write(data); err != nil {
		if isBrokenPipe(err) {
			return ExitOK
		}
		return c.Fail(err)
	}
	return ExitOK
}

func titleFromSlug(name string) string {
	text := strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '-' || r == '.' || r == '_' {
			return ' '
		}
		return r
	}, name))
	if text == "" {
		return name
	}
	return strings.ToUpper(text[:1]) + text[1:]
}
