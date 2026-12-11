package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	kbrender "github.com/astr4liteEx/knowledgebase/internal/render"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

const definitionLimit = 2 * 1024 * 1024

func typeSetCommand() *Command {
	return &Command{
		Name:    "type set",
		Summary: "Create or replace a type from a record or YAML",
		Usage:   "type set [<file>] [--if-rev <rev>] [--dry-run]",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteFiles,
		Flags: []Flag{
			{Name: "if-rev", Value: "<rev>", Help: "Only replace the type if it is still at this revision"},
			{Name: "dry-run", Help: "Validate and print the type without writing it"},
		},
		Notes: "Reads one kb-type JSON record or one type in the YAML authoring form, from the file named or stdin, " +
			"and writes it as an audited local configuration change. The type's fields, key bindings, relations, renderers, " +
			"emits and x-* extras are all kept; templates are parsed before the write, so a broken emit is refused. " +
			"A new type needs no revision; replacing one uses the record's rev, or --if-rev. The local database is " +
			"data.dir/knowledgebase.sqlite and the first write seeds the built-in definitions. The command takes the " +
			"data-directory lock: it refuses beside a running server, which is the one-writer rule. --dry-run validates " +
			"every entry of the type and prints the validated definition, without creating the database or claiming a revision.",
		Run: runTypeSet,
	}
}

func runTypeSet(c *Context) int {
	if len(c.Args) > 1 {
		return c.Usage("type set takes at most one file")
	}
	if len(c.Args) == 0 && c.Env.StdinTTY {
		return c.Usage("no definition: name a file or pipe one")
	}
	data, where, code := c.readDefinition()
	if code != ExitOK {
		return code
	}
	typ, code := c.parseTypeDefinition(data, where)
	if code != ExitOK {
		return code
	}
	recordRev := strings.TrimSpace(typ.Rev)
	flagRev := strings.TrimSpace(c.Flags.String("if-rev"))
	if recordRev != "" && flagRev != "" && recordRev != flagRev {
		return c.Usage("the record's rev %s and --if-rev %s disagree", recordRev, flagRev)
	}
	dry := c.Flags.Bool("dry-run")
	open := c.openLocalWrite
	if dry {
		open = c.openLocalRead
	}
	db, code := open()
	if db == nil {
		return code
	}
	defer db.close()
	_, lookupErr := db.st.Type(c.Ctx, typ.Name)
	baseRev, code := localBaseRevFor(c, lookupErr == nil, lookupErr, recordRev, flagRev)
	if code != ExitOK {
		return code
	}
	problems, err := validateLocalType(c.Ctx, db.st, typ, baseRev)
	if err != nil {
		return c.Fail(err)
	}
	if problems.HasErrors() {
		for _, problem := range problems {
			c.Problem(problem)
		}
		return ExitProblems
	}
	if dry {
		typ.Rev = ""
		typ.UpdatedAt = ""
		return recordOrProblem(c, typ)
	}
	saved, err := db.st.PutType(c.Ctx, typ, baseRev, localActor())
	if err != nil {
		return c.localProblems(err)
	}
	return recordOrProblem(c, saved)
}

func keySetCommand() *Command {
	return &Command{
		Name:    "key set",
		Summary: "Create or replace a key definition from a record",
		Usage:   "key set [<file>] [--if-rev <rev>] [--dry-run]",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteFiles,
		Flags: []Flag{
			{Name: "if-rev", Value: "<rev>", Help: "Only replace the key if it is still at this revision"},
			{Name: "dry-run", Help: "Validate and print the key without writing it"},
		},
		Notes: "Reads one kb-key JSON record from the file named or stdin and writes it as an audited local configuration " +
			"change. The key's input path, normalisation, pattern and x-* extras are kept, and every published entry that " +
			"uses the key is revalidated. A new key needs no revision; replacing one uses the record's rev, or --if-rev. " +
			"The local database is data.dir/knowledgebase.sqlite and the first write seeds the built-in definitions. " +
			"The data-directory lock makes this the only writer; stop a server on the same directory first. --dry-run " +
			"validates and prints the revision the write would make, without creating the database.",
		Run: runKeySet,
	}
}

func runKeySet(c *Context) int {
	if len(c.Args) > 1 {
		return c.Usage("key set takes at most one file")
	}
	if len(c.Args) == 0 && c.Env.StdinTTY {
		return c.Usage("no definition: name a file or pipe one")
	}
	data, where, code := c.readDefinition()
	if code != ExitOK {
		return code
	}
	key, code := c.parseKeyDefinition(data, where)
	if code != ExitOK {
		return code
	}
	recordRev := strings.TrimSpace(key.Rev)
	flagRev := strings.TrimSpace(c.Flags.String("if-rev"))
	if recordRev != "" && flagRev != "" && recordRev != flagRev {
		return c.Usage("the record's rev %s and --if-rev %s disagree", recordRev, flagRev)
	}
	dry := c.Flags.Bool("dry-run")
	open := c.openLocalWrite
	if dry {
		open = c.openLocalRead
	}
	db, code := open()
	if db == nil {
		return code
	}
	defer db.close()
	_, lookupErr := db.st.Key(c.Ctx, key.Name)
	baseRev, code := localBaseRevFor(c, lookupErr == nil, lookupErr, recordRev, flagRev)
	if code != ExitOK {
		return code
	}
	problems, err := validateLocalKey(c.Ctx, db.st, key, baseRev)
	if err != nil {
		return c.Fail(err)
	}
	if problems.HasErrors() {
		for _, problem := range problems {
			c.Problem(problem)
		}
		return ExitProblems
	}
	if dry {
		return recordOrProblem(c, key)
	}
	saved, err := db.st.PutKey(c.Ctx, key, baseRev, localActor())
	if err != nil {
		return c.localProblems(err)
	}
	return recordOrProblem(c, saved)
}

func typeRemoveCommand() *Command {
	return &Command{
		Name:    "type remove",
		Summary: "Delete an unused local type",
		Usage:   "type remove [--yes] <name>...",
		Roles:   []string{"sink"},
		Args:    CompleteType,
		Flags: []Flag{
			{Name: "yes", Help: "Delete without asking, off a terminal"},
		},
		Notes: "Deletes each named type from the local database. A type with published entries is refused; remove or " +
			"retype those entries first. Asks on a terminal and needs --yes elsewhere. Deletion writes a definition " +
			"tombstone, so a later sync cannot resurrect the type, and takes the data-directory lock.",
		Run: runTypeRemove,
	}
}

func runTypeRemove(c *Context) int {
	if len(c.Args) == 0 {
		return c.Usage("name at least one type")
	}
	if !c.Flags.Bool("yes") {
		if !(c.Env.StdinTTY && c.Env.StderrTTY) {
			return c.Usage("deleting types off a terminal needs --yes")
		}
		ok, asked := c.confirm(fmt.Sprintf("delete %d %s?", len(c.Args), plural(len(c.Args), "type")))
		if !asked {
			return c.Usage("deleting types off a terminal needs --yes")
		}
		if !ok {
			c.Diag.Errorf("nothing deleted")
			return ExitProblems
		}
	}
	db, code := c.openLocalWrite()
	if db == nil {
		return code
	}
	defer db.close()
	failed := false
	for _, name := range uniqueStrings(c.Args) {
		if err := db.st.DeleteType(c.Ctx, name, localActor()); err != nil {
			failed = true
			if c.localProblems(err) == ExitFailed {
				return ExitFailed
			}
		}
	}
	if failed {
		return ExitProblems
	}
	return ExitOK
}

func keyRemoveCommand() *Command {
	return &Command{
		Name:    "key remove",
		Summary: "Delete an unused local key definition",
		Usage:   "key remove [--yes] <name>...",
		Roles:   []string{"sink"},
		Args:    CompleteKey,
		Flags: []Flag{
			{Name: "yes", Help: "Delete without asking, off a terminal"},
		},
		Notes: "Deletes each named key from the local database. A key bound to a type or still used by an entry is refused; " +
			"unbind or clear it first. Asks on a terminal and needs --yes elsewhere. Deletion writes a definition tombstone " +
			"and takes the data-directory lock.",
		Run: runKeyRemove,
	}
}

func runKeyRemove(c *Context) int {
	if len(c.Args) == 0 {
		return c.Usage("name at least one key definition")
	}
	if !c.Flags.Bool("yes") {
		if !(c.Env.StdinTTY && c.Env.StderrTTY) {
			return c.Usage("deleting key definitions off a terminal needs --yes")
		}
		ok, asked := c.confirm(fmt.Sprintf("delete %d key %s?", len(c.Args), plural(len(c.Args), "definition")))
		if !asked {
			return c.Usage("deleting key definitions off a terminal needs --yes")
		}
		if !ok {
			c.Diag.Errorf("nothing deleted")
			return ExitProblems
		}
	}
	db, code := c.openLocalWrite()
	if db == nil {
		return code
	}
	defer db.close()
	failed := false
	for _, name := range uniqueStrings(c.Args) {
		if err := db.st.DeleteKey(c.Ctx, name, localActor()); err != nil {
			failed = true
			if c.localProblems(err) == ExitFailed {
				return ExitFailed
			}
		}
	}
	if failed {
		return ExitProblems
	}
	return ExitOK
}

// localBaseRevFor decides the base revision for a definition write. --if-rev
// is an explicit guard and always applies. A record's rev guards replacement
// when the definition exists locally; when it does not, the record is a
// portable create and its foreign revision is ignored. This lets an export
// from another database seed a fresh local one without stripping rev.
func localBaseRevFor(c *Context, exists bool, existsErr error, recordRev, flagRev string) (string, int) {
	if flagRev != "" {
		return flagRev, ExitOK
	}
	switch {
	case exists:
		return recordRev, ExitOK
	case existsErr != nil && !errors.Is(existsErr, store.ErrNotFound):
		return "", c.Fail(existsErr)
	default:
		return "", ExitOK
	}
}

// readDefinition reads one definition from the named file or stdin. where is
// the problem path: the file name or "-".
func (c *Context) readDefinition() (data []byte, where string, code int) {
	where = "-"
	var r io.Reader = c.Env.Stdin
	if len(c.Args) == 1 {
		name := c.Args[0]
		if name != "-" {
			f, err := os.Open(name)
			if err != nil {
				c.Problem(domain.Problem{Path: name, Rule: domain.RuleInput, Level: domain.LevelError, Message: err.Error()})
				return nil, name, ExitProblems
			}
			defer f.Close()
			where = name
			r = f
		}
	}
	data, err := io.ReadAll(io.LimitReader(r, definitionLimit+1))
	if err != nil {
		c.Diag.Errorf("read %s: %v", where, err)
		return nil, where, ExitFailed
	}
	if len(data) > definitionLimit {
		c.Problem(domain.Problem{Path: where, Rule: domain.RuleLimit, Level: domain.LevelError,
			Message: fmt.Sprintf("definition is larger than %d bytes", definitionLimit)})
		return nil, where, ExitProblems
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, where, c.Usage("the definition is empty")
	}
	return data, where, ExitOK
}

func (c *Context) parseTypeDefinition(data []byte, where string) (*domain.Type, int) {
	trimmed := bytes.TrimSpace(data)
	var typ *domain.Type
	if trimmed[0] == '{' {
		var record domain.Type
		if err := decodeOneJSON(trimmed, &record); err != nil {
			c.Problem(domain.Problem{Path: where, Rule: domain.RuleSchema, Level: domain.LevelError, Message: err.Error()})
			return nil, ExitProblems
		}
		typ = &record
	} else {
		parsed, err := kbrender.ParseTypeYAML(data)
		if err != nil {
			c.Problem(domain.Problem{Path: where, Rule: domain.RuleSchema, Level: domain.LevelError, Message: err.Error()})
			return nil, ExitProblems
		}
		typ = parsed
	}
	if typ.Kind == "" {
		typ.Kind = domain.KindType
	}
	if typ.SchemaVersion == 0 {
		typ.SchemaVersion = domain.SchemaVersion
	}
	return typ, ExitOK
}

func (c *Context) parseKeyDefinition(data []byte, where string) (*domain.KeyDef, int) {
	trimmed := bytes.TrimSpace(data)
	if trimmed[0] != '{' {
		c.Problem(domain.Problem{Path: where, Rule: domain.RuleSchema, Level: domain.LevelError,
			Message: "a key definition is one kb-key JSON record"})
		return nil, ExitProblems
	}
	var key domain.KeyDef
	if err := decodeOneJSON(trimmed, &key); err != nil {
		c.Problem(domain.Problem{Path: where, Rule: domain.RuleSchema, Level: domain.LevelError, Message: err.Error()})
		return nil, ExitProblems
	}
	if key.Kind == "" {
		key.Kind = domain.KindKey
	}
	if key.SchemaVersion == 0 {
		key.SchemaVersion = domain.SchemaVersion
	}
	return &key, ExitOK
}

func decodeOneJSON(data []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("more than one JSON value; give one record")
		}
		return err
	}
	return nil
}

func recordOrProblem(c *Context, v any) int {
	if err := c.Out.Record(v); err != nil {
		return c.Fail(err)
	}
	return ExitOK
}

// typeYAML writes a type in the authoring form. The separator keeps several
// types in one stream readable and parseable as YAML documents.
func writeTypeYAML(c *Context, types []*domain.Type) int {
	for i, typ := range types {
		if i > 0 {
			if _, err := fmt.Fprintln(c.Env.Stdout, "---"); err != nil {
				if isBrokenPipe(err) {
					return ExitOK
				}
				return c.Fail(err)
			}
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
	}
	return ExitOK
}

func typeUndoCommand() *Command {
	return &Command{
		Name:    "type undo",
		Summary: "Restore a type definition from the oplog",
		Usage:   "type undo <name>...",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteType,
		Notes: "Reads the latest type.set or type.delete oplog row for the type, restores the definition state it " +
			"replaced and validates it against every published entry again. Undoing a creation removes the type; " +
			"undoing a delete restores it. The restore is a new oplog event, so it is itself reversible.",
		Run: runTypeUndo,
	}
}

func runTypeUndo(c *Context) int {
	if len(c.Args) == 0 {
		return c.Usage("name at least one type")
	}
	db, code := c.openLocalWrite()
	if db == nil {
		return code
	}
	defer db.close()
	worst := ExitOK
	for _, name := range uniqueStrings(c.Args) {
		typ, err := db.st.RestoreType(c.Ctx, name, localActor())
		if err != nil {
			worst = worseCode(worst, c.localProblems(err))
			continue
		}
		if typ != nil {
			if err := c.Out.Record(typ); err != nil {
				return c.Fail(err)
			}
		} else if c.Out.Tables() {
			c.Diag.Notef("type %s was created by the last change and is now removed", name)
		}
	}
	return worst
}

func keyUndoCommand() *Command {
	return &Command{
		Name:    "key undo",
		Summary: "Restore a key definition from the oplog",
		Usage:   "key undo <name>...",
		Output:  "records",
		Roles:   []string{"sink"},
		Args:    CompleteKey,
		Notes: "Reads the latest key.set or key.delete oplog row for the key, restores the definition state it " +
			"replaced and validates it against every published entry again. Undoing a creation removes the key when " +
			"nothing uses it; undoing a delete restores it. The restore is a new oplog event, so it is itself reversible.",
		Run: runKeyUndo,
	}
}

func runKeyUndo(c *Context) int {
	if len(c.Args) == 0 {
		return c.Usage("name at least one key")
	}
	db, code := c.openLocalWrite()
	if db == nil {
		return code
	}
	defer db.close()
	worst := ExitOK
	for _, name := range uniqueStrings(c.Args) {
		key, err := db.st.RestoreKey(c.Ctx, name, localActor())
		if err != nil {
			worst = worseCode(worst, c.localProblems(err))
			continue
		}
		if key != nil {
			if err := c.Out.Record(key); err != nil {
				return c.Fail(err)
			}
		} else if c.Out.Tables() {
			c.Diag.Notef("key %s was created by the last change and is now removed", name)
		}
	}
	return worst
}

func worseCode(a, b int) int {
	if b > a {
		return b
	}
	return a
}
