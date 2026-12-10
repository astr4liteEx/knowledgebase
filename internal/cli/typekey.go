package cli

import (
	"errors"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/cache"
	"github.com/astr4liteEx/knowledgebase/internal/client"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func typeGetCommand() *Command {
	return &Command{
		Name:    "type get",
		Summary: "Print type definitions",
		Usage:   "type get [<name>...]",
		Output:  "records",
		Roles:   []string{"source"},
		Args:    CompleteType,
		Notes: "Prints a kb-type record per type named, or every type: its fields, keys, relations, renderers, emits " +
			"and check set. Types are admin configuration; knowledgebase only reads them. Online reads are written through to " +
			"the cache; --offline reads the cache, where knowledgebase render and knowledgebase match find them too.",
		Run: runTypeGet,
	}
}

func runTypeGet(c *Context) int {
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
	for _, t := range types {
		if c.Out.Record(t) != nil || c.Out.Broken() {
			break
		}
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
			"scanner records, its normalisation and its pattern. Key definitions are admin configuration; knowledgebase only " +
			"reads them. Online reads are written through to the cache; --offline reads the cache.",
		Run: runKeyGet,
	}
}

func runKeyGet(c *Context) int {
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
