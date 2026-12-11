package cli

import (
	"errors"
	"fmt"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func typeGetCommand() *Command {
	return &Command{
		Name:    "type get",
		Summary: "Print type definitions",
		Usage:   "type get [<name>...] [--format records|yaml]",
		Output:  "records",
		Roles:   []string{"source"},
		Args:    CompleteType,
		Flags: []Flag{
			{Name: "format", Value: "records|yaml", Help: "Print kb-type records or the YAML authoring form"},
		},
		Notes: "Prints a kb-type record per type named, or every type: its fields, keys, relations, renderers, emits, " +
			"x-* extras and check set. Reads the local database at data.dir/knowledgebase.sqlite. --format yaml prints " +
			"the authoring form for editing and then type set.",
		Run: runTypeGet,
	}
}

func runTypeGet(c *Context) int {
	db, code := c.openLocalRead()
	if db == nil {
		return code
	}
	defer db.close()
	var types []*domain.Type
	failed := false
	if len(c.Args) == 0 {
		var err error
		if types, err = db.st.Types(c.Ctx); err != nil {
			return c.Fail(err)
		}
	} else {
		for _, name := range uniqueStrings(c.Args) {
			typ, err := db.st.Type(c.Ctx, name)
			if errors.Is(err, store.ErrNotFound) {
				c.Problem(domain.Problem{Path: db.path, Rule: domain.RuleExists, Level: domain.LevelError, Message: fmt.Sprintf("type %q is not registered", name)})
				failed = true
				continue
			}
			if err != nil {
				return c.Fail(err)
			}
			types = append(types, typ)
		}
	}
	switch format := c.Flags.String("format"); format {
	case "", "records":
		for _, typ := range types {
			if err := c.Out.Record(typ); err != nil {
				return c.Fail(err)
			}
			if c.Out.Broken() {
				break
			}
		}
	case "yaml":
		if code := writeTypeYAML(c, types); code != ExitOK {
			return code
		}
	default:
		return c.Usage("--format is records or yaml, not %q", format)
	}
	if failed {
		return ExitProblems
	}
	return ExitOK
}

func keyGetCommand() *Command {
	return &Command{
		Name:    "key get",
		Summary: "Print key definitions",
		Usage:   "key get [<name>...]",
		Output:  "records",
		Roles:   []string{"source"},
		Args:    CompleteKey,
		Notes: "Prints a kb-key record per key definition named, or every one: the input path that extracts it from " +
			"scanner records, its normalisation, its pattern and its x-* extras. Reads the local database at " +
			"data.dir/knowledgebase.sqlite.",
		Run: runKeyGet,
	}
}

func runKeyGet(c *Context) int {
	db, code := c.openLocalRead()
	if db == nil {
		return code
	}
	defer db.close()
	var keys []*domain.KeyDef
	failed := false
	if len(c.Args) == 0 {
		var err error
		if keys, err = db.st.Keys(c.Ctx); err != nil {
			return c.Fail(err)
		}
	} else {
		for _, name := range uniqueStrings(c.Args) {
			key, err := db.st.Key(c.Ctx, name)
			if errors.Is(err, store.ErrNotFound) {
				c.Problem(domain.Problem{Path: db.path, Rule: domain.RuleExists, Level: domain.LevelError, Message: fmt.Sprintf("key %q is not registered", name)})
				failed = true
				continue
			}
			if err != nil {
				return c.Fail(err)
			}
			keys = append(keys, key)
		}
	}
	for _, key := range keys {
		if err := c.Out.Record(key); err != nil {
			return c.Fail(err)
		}
		if c.Out.Broken() {
			break
		}
	}
	if failed {
		return ExitProblems
	}
	return ExitOK
}
