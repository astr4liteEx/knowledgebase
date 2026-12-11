package cli

import (
	"errors"
	"fmt"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/cache"
	"github.com/astr4liteEx/knowledgebase/internal/client"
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
			"x-* extras and check set. A selected local data directory (--data or data.dir in the settings file) reads " +
			"data.dir/knowledgebase.sqlite instead of the server. --format yaml prints the authoring form for editing and " +
			"then type set. Otherwise online reads are written through to the cache; --offline reads the cache, where " +
			"knowledgebase render and knowledgebase match find them too.",
		Run: runTypeGet,
	}
}

func runTypeGet(c *Context) int {
	if local, err := c.localReadSelected(); err != nil {
		return c.Fail(err)
	} else if local {
		return runTypeGetLocal(c)
	}
	s, code := c.source()
	if s == nil {
		return code
	}
	defer s.close()
	if code != ExitOK {
		return code
	}
	var types []*domain.Type
	failed := false
	if len(c.Args) == 0 {
		if s.offline {
			var err error
			if types, err = s.cache.Types(c.Ctx); err != nil {
				return c.Fail(err)
			}
			if len(types) == 0 {
				c.Problem(*s.problem(RuleNotSynced, "the cache holds no types; run knowledgebase sync"))
				failed = true
			}
		} else {
			var resp api.TypesResponse
			if err := s.api.Get(c.Ctx, "/types", nil, &resp); err != nil {
				return c.Report(err)
			}
			for i := range resp.Types {
				types = append(types, &resp.Types[i])
			}
			s.keepTypes(types)
		}
	} else {
		for _, name := range uniqueStrings(c.Args) {
			t, p, err := s.typeDef(name)
			if err != nil {
				return c.Report(err)
			}
			if p != nil {
				c.Problem(*p)
				failed = true
				continue
			}
			types = append(types, t)
		}
	}
	format := c.Flags.String("format")
	switch format {
	case "", "records":
		for _, t := range types {
			if c.Out.Record(t) != nil || c.Out.Broken() {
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

func runTypeGetLocal(c *Context) int {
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
			"scanner records, its normalisation, its pattern and its x-* extras. A selected local data directory (--data or " +
			"data.dir in the settings file) reads data.dir/knowledgebase.sqlite; so does a machine with no server configured " +
			"and an existing local database. Otherwise online reads are written through to the cache; --offline reads the cache.",
		Run: runKeyGet,
	}
}

func runKeyGet(c *Context) int {
	if local, err := c.localReadSelected(); err != nil {
		return c.Fail(err)
	} else if local {
		return runKeyGetLocal(c)
	}
	s, code := c.source()
	if s == nil {
		return code
	}
	defer s.close()
	if code != ExitOK {
		return code
	}
	var keys []*domain.KeyDef
	failed := false
	switch {
	case len(c.Args) == 0 && s.offline:
		var err error
		if keys, err = s.cache.Keys(c.Ctx); err != nil {
			return c.Fail(err)
		}
		if len(keys) == 0 {
			c.Problem(*s.problem(RuleNotSynced, "the cache holds no key definitions; run knowledgebase sync"))
			failed = true
		}
	case len(c.Args) == 0:
		var resp api.KeysResponse
		if err := s.api.Get(c.Ctx, "/keys", nil, &resp); err != nil {
			return c.Report(err)
		}
		for i := range resp.Keys {
			keys = append(keys, &resp.Keys[i])
		}
	default:
		for _, name := range uniqueStrings(c.Args) {
			var k *domain.KeyDef
			var err error
			if s.offline {
				if k, err = s.cache.Key(c.Ctx, name); errors.Is(err, cache.ErrNotFound) {
					c.Problem(*s.missing("key definition", name))
					failed = true
					continue
				}
			} else {
				var got domain.KeyDef
				if err = s.api.Get(c.Ctx, client.Path("keys", name), nil, &got); client.NotFound(err) {
					c.Problem(*s.missing("key definition", name))
					failed = true
					continue
				}
				k = &got
			}
			if err != nil {
				return c.Report(err)
			}
			keys = append(keys, k)
		}
	}
	if !s.offline {
		s.keepKeys(keys)
	}
	for _, k := range keys {
		if c.Out.Record(k) != nil || c.Out.Broken() {
			break
		}
	}
	if failed {
		return ExitProblems
	}
	return ExitOK
}

func runKeyGetLocal(c *Context) int {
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
