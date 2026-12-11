package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/datalock"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	kbrender "github.com/astr4liteEx/knowledgebase/internal/render"
	"github.com/astr4liteEx/knowledgebase/internal/seedstore"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// The solo core has one local SQLite database and one writer. The server is a
// transitional surface in this step: it still owns the same data directory
// while it serves, so a local write takes the data directory lock and refuses
// beside it. See docs/adr/0028-solo-core-shape.md.
const localDatabaseName = "knowledgebase.sqlite"

// localDB is one open local database and, for a write, the lock that makes
// the process its only writer.
type localDB struct {
	st   *store.Store
	lock *datalock.Lock
	dir  string
	path string
}

func (l *localDB) close() {
	if l == nil {
		return
	}
	if l.st != nil {
		l.st.Close()
	}
	if l.lock != nil {
		l.lock.Release()
	}
}

// localDataDir returns the configured data directory and whether the user
// selected it rather than inheriting the default.
func (c *Context) localDataDir() (string, bool, error) {
	cfg, err := c.Config()
	if err != nil {
		return "", false, err
	}
	setting, _ := cfg.Setting("data.dir")
	return cfg.Get("data.dir"), c.Flags.Has("data") || setting.Source != SourceDefault, nil
}

// openLocalWrite takes the one-writer lock and opens or creates the database.
// A database created here is seeded with the built-in definitions first, so
// the first authoring command is usable on a fresh machine.
func (c *Context) openLocalWrite() (*localDB, int) {
	dir, _, err := c.localDataDir()
	if err != nil {
		return nil, c.Fail(err)
	}
	if strings.TrimSpace(dir) == "" {
		return nil, c.Fail(errors.New("data.dir is empty"))
	}
	path := filepath.Join(dir, localDatabaseName)
	fresh := false
	if info, statErr := os.Stat(path); errors.Is(statErr, os.ErrNotExist) {
		fresh = true
	} else if statErr != nil {
		return nil, c.Fail(fmt.Errorf("inspect %s: %w", path, statErr))
	} else if info.Size() == 0 {
		fresh = true
	}
	lock, err := datalock.Acquire(dir)
	if err != nil {
		return nil, c.Fail(err)
	}
	st, err := store.Open(path)
	if err != nil {
		lock.Release()
		return nil, c.Fail(err)
	}
	if fresh {
		if err := seedstore.Ensure(c.Ctx, st, localActor()); err != nil {
			st.Close()
			lock.Release()
			return nil, c.Fail(fmt.Errorf("seed local database: %w", err))
		}
	}
	return &localDB{st: st, lock: lock, dir: dir, path: path}, ExitOK
}

// openLocalRead opens an existing database read-only: no lock, no migration
// and no write, so it is safe beside another reader or a writer.
func (c *Context) openLocalRead() (*localDB, int) {
	dir, _, err := c.localDataDir()
	if err != nil {
		return nil, c.Fail(err)
	}
	path := filepath.Join(dir, localDatabaseName)
	if _, statErr := os.Stat(path); errors.Is(statErr, os.ErrNotExist) {
		return nil, c.Fail(fmt.Errorf("no local database at %s; a local type or key write creates it", path))
	} else if statErr != nil {
		return nil, c.Fail(fmt.Errorf("inspect %s: %w", path, statErr))
	}
	st, err := store.OpenReadOnly(path)
	if err != nil {
		return nil, c.Fail(err)
	}
	return &localDB{st: st, dir: dir, path: path}, ExitOK
}

// localActor is the solo core's append-only actor: the operating-system user,
// with no account or token system behind it.
func localActor() store.Actor {
	name := strings.TrimSpace(os.Getenv("USER"))
	if name == "" {
		name = strings.TrimSpace(os.Getenv("LOGNAME"))
	}
	if name == "" {
		name = "local"
	}
	return store.Actor{ID: "local", Name: name}
}

// confirm asks a yes/no question when stdin and stderr are terminals, as
// cli-tools §10 asks before destroying. asked is false off a terminal,
// where the command needs --yes instead.
func (c *Context) confirm(question string) (ok, asked bool) {
	if !c.Env.StdinTTY || !c.Env.StderrTTY {
		return false, false
	}
	fmt.Fprintf(c.Env.Stderr, "knowledgebase: %s [y/N] ", question)
	answer, err := readAnswer(c.Env.Stdin)
	if err != nil {
		fmt.Fprintln(c.Env.Stderr)
		return false, true
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes", true
}

// readAnswer reads one line, a byte at a time so nothing after it is taken.
func readAnswer(r io.Reader) (string, error) {
	var b strings.Builder
	buf := make([]byte, 1)
	for b.Len() < 1024 {
		n, err := r.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				return b.String(), nil
			}
			b.WriteByte(buf[0])
		}
		if err != nil {
			if b.Len() > 0 && errors.Is(err, io.EOF) {
				return b.String(), nil
			}
			return "", err
		}
	}
	return b.String(), nil
}

// localProblem maps a failed local read or write to one problem record.
func (c *Context) localProblem(what, name string, err error) *domain.Problem {
	rule := domain.RuleInput
	if errors.Is(err, store.ErrNotFound) {
		rule = domain.RuleExists
	}
	return &domain.Problem{Path: "-", Rule: rule, Level: domain.LevelError, Message: err.Error()}
}

// localProblems reports a failed local write and returns its exit code.
func (c *Context) localProblems(err error) int {
	var validation *store.ValidationError
	switch {
	case errors.As(err, &validation):
		for _, problem := range validation.Problems {
			c.Problem(problem)
		}
		return ExitProblems
	case errors.Is(err, store.ErrStale):
		c.Problem(domain.Problem{Path: "-", Rule: domain.RuleRev, Level: domain.LevelError, Message: err.Error()})
		return ExitProblems
	case errors.Is(err, store.ErrExists):
		c.Problem(domain.Problem{Path: "-", Rule: domain.RuleExists, Level: domain.LevelError, Message: err.Error()})
		return ExitProblems
	case errors.Is(err, store.ErrNotFound):
		c.Problem(domain.Problem{Path: "-", Rule: domain.RuleExists, Level: domain.LevelError, Message: err.Error()})
		return ExitProblems
	case errors.Is(err, store.ErrInUse):
		c.Problem(domain.Problem{Path: "-", Rule: domain.RuleLink, Level: domain.LevelError, Message: err.Error()})
		return ExitProblems
	case errors.Is(err, store.ErrInvalid):
		c.Problem(domain.Problem{Path: "-", Rule: domain.RuleInput, Level: domain.LevelError, Message: err.Error()})
		return ExitProblems
	default:
		return c.Fail(err)
	}
}

// validateLocalType checks a type write without changing the database. It is
// the same rule set the store applies: base revision, every published entry of
// the type, the key/relation registry, and the template syntax the admin
// preview would execute.
func validateLocalType(ctx context.Context, st *store.Store, typ *domain.Type, baseRev string) (domain.Problems, error) {
	var problems domain.Problems
	current, err := st.Type(ctx, typ.Name)
	switch {
	case err == nil:
		switch {
		case strings.TrimSpace(baseRev) == "":
			problems.AddAt(domain.RuleRev, typ.Name, "", "type %q already exists at %s; pass --if-rev %s to replace it", typ.Name, current.Rev, current.Rev)
			return problems, nil
		case baseRev != current.Rev:
			problems.AddAt(domain.RuleRev, typ.Name, "", "type %q is at %s, not %s; read it again and retry", typ.Name, current.Rev, baseRev)
			return problems, nil
		}
	case errors.Is(err, store.ErrNotFound):
		if strings.TrimSpace(baseRev) != "" {
			problems.AddAt(domain.RuleRev, typ.Name, "", "type %q does not exist at %s", typ.Name, baseRev)
			return problems, nil
		}
	default:
		return nil, err
	}
	world, err := st.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	world.AddType(typ)
	problems.AddProblem(domain.ValidateType(typ, world)...)
	for _, id := range sortedEntryIDs(world) {
		entry := world.Entries[id]
		if entry.Type != typ.Name || entry.Status != domain.StatusPublished {
			continue
		}
		for _, problem := range domain.ValidateEntry(entry, world) {
			problems.AddProblem(problem.WithPath(entry.ID))
		}
	}
	problems.AddProblem(kbrender.New().ValidateTemplates(typ)...)
	if !problems.HasErrors() {
		rev, err := domain.ComputeTypeRev(typ)
		if err != nil {
			return nil, err
		}
		typ.Rev = rev
	}
	return problems, nil
}

func validateLocalKey(ctx context.Context, st *store.Store, key *domain.KeyDef, baseRev string) (domain.Problems, error) {
	var problems domain.Problems
	current, err := st.Key(ctx, key.Name)
	switch {
	case err == nil:
		switch {
		case strings.TrimSpace(baseRev) == "":
			problems.AddAt(domain.RuleRev, key.Name, "", "key %q already exists at %s; pass --if-rev %s to replace it", key.Name, current.Rev, current.Rev)
			return problems, nil
		case baseRev != current.Rev:
			problems.AddAt(domain.RuleRev, key.Name, "", "key %q is at %s, not %s; read it again and retry", key.Name, current.Rev, baseRev)
			return problems, nil
		}
	case errors.Is(err, store.ErrNotFound):
		if strings.TrimSpace(baseRev) != "" {
			problems.AddAt(domain.RuleRev, key.Name, "", "key %q does not exist at %s", key.Name, baseRev)
			return problems, nil
		}
	default:
		return nil, err
	}
	world, err := st.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	world.AddKey(key)
	problems.AddProblem(domain.ValidateKeyDef(key)...)
	for _, id := range sortedEntryIDs(world) {
		entry := world.Entries[id]
		if entry.Status != domain.StatusPublished {
			continue
		}
		if _, ok := entry.Keys[key.Name]; !ok {
			continue
		}
		for _, problem := range domain.ValidateEntry(entry, world) {
			problems.AddProblem(problem.WithPath(entry.ID))
		}
	}
	if !problems.HasErrors() {
		rev, err := domain.ComputeKeyRev(key)
		if err != nil {
			return nil, err
		}
		key.Rev = rev
	}
	return problems, nil
}

func sortedEntryIDs(world *domain.MapWorld) []string {
	ids := make([]string, 0, len(world.Entries))
	for id := range world.Entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
