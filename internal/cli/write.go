package cli

import (
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/cache"
	"github.com/astr4liteEx/knowledgebase/internal/client"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// writer is one write command's world: the server it submits to, the source
// reads and local validation go through (which may be offline for a dry
// run), and the local copy of the client's changes.
type writer struct {
	c      *Context
	cl     *client.Client
	src    *source
	dryRun bool
	// local is the cache pending changes are kept in, opened on first use.
	local *pendingStore
}

// newWriter opens what a write needs. A real write needs the server;
// --offline can only prepare a draft with --dry-run (.design/11).
func (c *Context) newWriter(dryRun bool) (*writer, int) {
	if c.Offline && !dryRun {
		return nil, c.Fail(errors.New("writes need the server; --offline can prepare a draft with --dry-run"))
	}
	w := &writer{c: c, dryRun: dryRun}
	if !c.Offline {
		var err error
		if w.cl, err = c.Client(true); err != nil {
			return nil, c.Fail(err)
		}
	}
	src, code := c.source()
	if src == nil {
		return nil, code
	}
	w.src = src
	if code != ExitOK {
		src.close()
		return nil, code
	}
	return w, ExitOK
}

func (w *writer) close() {
	if w.local != nil {
		w.local.close()
	}
	w.src.close()
}

// newChange builds a pending change with this client's IDs and clock.
func (w *writer) newChange(message string, ops []domain.Op) (*domain.Change, error) {
	now := w.c.Env.Now().UTC()
	id, err := domain.NewChangeIDAt(now, rand.Reader)
	if err != nil {
		return nil, err
	}
	author, err := w.author()
	if err != nil {
		return nil, err
	}
	return &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: id, Author: author, Message: message, Status: domain.ChangePending,
		Ops: ops, CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339),
	}, nil
}

// author names the change's author in a dry run. A real submission lets the
// server fill it in from the token. /me has no token ID, so a draft uses the
// token's name for both, or "local" offline.
func (w *writer) author() (domain.Author, error) {
	if w.cl == nil {
		return domain.Author{ID: "local", Name: "local"}, nil
	}
	me, err := w.cl.Me(w.c.Ctx)
	if err != nil {
		return domain.Author{}, err
	}
	name := me.Name
	if name == "" {
		name = "local"
	}
	return domain.Author{ID: "local", Name: name}, nil
}

// requireScope refuses a command whose token lacks a scope before it does
// anything. The server enforces the same scope; this is the clear message,
// not the authority.
func (w *writer) requireScope(scope string) int {
	me, err := w.cl.Me(w.c.Ctx)
	if err != nil {
		return w.c.Report(err)
	}
	for _, have := range me.Scopes {
		if have == scope {
			return ExitOK
		}
	}
	w.c.Problem(domain.Problem{
		Path: w.src.where(), Rule: api.CodePermission, Level: domain.LevelError,
		Message: fmt.Sprintf("this token (%s, %s) lacks the %q scope", me.Name, me.Role, scope),
	})
	return ExitProblems
}

// validate runs structural validation locally against the published state,
// with the change's entries in place, so a bad path, field, key, link or tag
// is a problem before it is submitted. The server repeats every check; this
// is for the author, and it is what --dry-run prints.
func (w *writer) validate(change *domain.Change) (domain.Problems, error) {
	world := domain.NewMapWorld()
	var problems domain.Problems
	added := make(map[string]bool, len(change.Ops))
	for _, op := range change.Ops {
		if op.After != nil {
			added[op.After.ID] = true
		}
	}
	desired := func(e *domain.Entry) bool { return e != nil && e.Status != domain.StatusDeleted }
	for _, op := range change.Ops {
		for _, e := range []*domain.Entry{op.Before, op.After} {
			if !desired(e) {
				continue
			}
			if e.Type != "" {
				t, p, err := w.src.typeDef(e.Type)
				if err != nil {
					return nil, err
				}
				// Online, a missing type or key is reported by
				// ValidateChange with the structural rule; offline, the
				// cache's not-synced problem and its sync hint are clearer.
				if p == nil {
					world.AddType(t)
				} else if w.src.offline {
					problems = append(problems, *p)
				}
			}
			for name := range e.Keys {
				k, p, err := w.src.keyDef(name)
				if err != nil {
					return nil, err
				}
				if p == nil {
					world.AddKey(k)
				} else if w.src.offline {
					problems = append(problems, *p)
				}
			}
		}
		if op.Before != nil {
			world.AddEntry(op.Before)
		}
	}
	// Link targets outside the change are part of the state the change joins.
	for _, op := range change.Ops {
		for _, e := range []*domain.Entry{op.Before, op.After} {
			if !desired(e) {
				continue
			}
			for _, link := range e.Links {
				if added[link.Target] {
					continue
				}
				if _, ok := world.Entry(link.Target); ok {
					continue
				}
				target, p, err := w.src.entry(link.Target)
				if err != nil {
					return nil, err
				}
				if p == nil {
					world.AddEntry(target)
				} else if w.src.offline {
					problems = append(problems, *p)
				}
			}
		}
	}
	// The store normalises tags and key values on apply; a change that
	// carries anything else would be refused, so normalise here too.
	for i := range change.Ops {
		if change.Ops[i].After != nil {
			change.Ops[i].After = domain.NormalizeEntry(change.Ops[i].After, world)
		}
	}
	return append(problems, domain.ValidateChange(change, world)...), nil
}

// check reports the change's local problems, or returns 0 when it has none.
func (w *writer) check(change *domain.Change) (int, error) {
	problems, err := w.validate(change)
	if err != nil {
		return ExitFailed, err
	}
	if !problems.HasErrors() {
		return ExitOK, nil
	}
	where := w.src.where()
	for _, p := range problems {
		if p.Path == "" || p.Path == "-" {
			p.Path = where
		}
		w.c.Problem(p)
	}
	return ExitProblems, nil
}

// submitRetryDelay is the pause before one retry of a submission whose
// answer was lost. A retry is safe because the change ID is the client's and
// the server returns the stored change; tests shorten it.
var submitRetryDelay = 500 * time.Millisecond

// submit sends the change, keeps the server's answer locally and prints it.
// force applies it with a reason; wait polls until the checks finish. It is
// the single write path for every entry command.
func (w *writer) submit(change *domain.Change, force bool, reason string, wait bool) int {
	if w.dryRun {
		if err := w.printDraft(change); err != nil {
			return w.c.Fail(err)
		}
		return ExitOK
	}
	if force {
		if code := w.requireScope("force"); code != ExitOK {
			return code
		}
	}
	created, err := w.create(change)
	if err != nil {
		return w.reportWrite(err)
	}
	w.keep(created)
	if force {
		applied, err := w.force(created.ID, reason)
		if err != nil {
			return w.reportWrite(err)
		}
		created = applied
		w.keep(created)
	}
	if wait {
		return w.wait(created.ID)
	}
	w.print(created)
	return ExitOK
}

// create posts a change, retrying once when the answer was lost. The change
// ID makes the retry idempotent: the server answers with the stored change.
func (w *writer) create(change *domain.Change) (*domain.Change, error) {
	body := api.ChangeCreateRequest{ID: change.ID, Message: change.Message}
	for _, op := range change.Ops {
		input := api.ChangeOpInput{Op: string(op.Op), EntryID: op.EntryID, BaseRev: op.BaseRev}
		if op.Op != domain.OpRemove {
			input.Entry = op.After
		}
		body.Ops = append(body.Ops, input)
	}
	var out domain.Change
	err := w.cl.Post(w.c.Ctx, "/changes", body, &out)
	if err != nil && isNetError(err) {
		time.Sleep(submitRetryDelay)
		out = domain.Change{}
		err = w.cl.Post(w.c.Ctx, "/changes", body, &out)
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (w *writer) force(id, reason string) (*domain.Change, error) {
	var out domain.Change
	if err := w.cl.Post(w.c.Ctx, client.Path("changes", id, "force"), api.DecisionRequest{Reason: reason}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// reportWrite maps a failed submission to a problem and hints at the way
// out: a moved base is a rev problem with a sync hint.
func (w *writer) reportWrite(err error) int {
	var apiErr *client.Error
	if errors.As(err, &apiErr) && apiErr.Code == api.CodeRev {
		message := apiErr.Message
		if apiErr.RequestID != "" {
			message += " (request " + apiErr.RequestID + ")"
		}
		w.c.Problem(domain.Problem{
			Path: w.src.where(), Rule: domain.RuleRev, Level: domain.LevelError,
			Message: message + "; run knowledgebase sync, then make the change again",
		})
		return ExitProblems
	}
	return w.c.Report(err)
}

func isNetError(err error) bool {
	var netErr *client.NetError
	return errors.As(err, &netErr)
}

// keep records the server's view of the change locally. A cache failure is
// a warning: the change exists on the server either way.
func (w *writer) keep(change *domain.Change) {
	store := w.pendingStore()
	if store == nil {
		return
	}
	if change.Status == domain.ChangeApplied {
		store.update(change)
		return
	}
	store.put(change)
}

func (w *writer) pendingStore() *pendingStore {
	if w.local == nil {
		w.local = w.c.pendingStore(w.src.url)
	}
	return w.local
}

// wait polls until the checks have finished; waitChange holds the rules.
func (w *writer) wait(id string) int {
	return waitChange(w.c, w.cl, w.pendingStore(), id, w.print)
}

// wait bounds and poll interval are variables so tests do not wait minutes.
var (
	changeWaitTimeout  = 11 * time.Minute
	changePollInterval = time.Second
)

// print writes the change as a record; on a terminal one change is shown
// with its diff and checks, and a note says how to follow it.
func (w *writer) print(change *domain.Change) {
	if w.c.Out.Tables() && change != nil {
		w.c.Out.Detail(func(rec map[string]any) string { return ChangeDetail(w.c.Out.Style(), rec) })
	}
	_ = w.c.Out.Record(change)
	if w.c.Out.Tables() && change != nil {
		w.c.Diag.Notef("%s %s; run knowledgebase change get %s to follow it", changeStatusVerb(change.Status), change.ID, change.ID)
	}
}

func changeStatusVerb(status domain.ChangeStatus) string {
	if status == domain.ChangeApplied {
		return "applied"
	}
	return "submitted"
}

// printDraft prints what the write would send, and nothing is sent: the
// change record, with its diff on a terminal (cli-tools §9).
func (w *writer) printDraft(change *domain.Change) error {
	if w.c.Out.Tables() {
		w.c.Out.Detail(func(rec map[string]any) string { return ChangeDetail(w.c.Out.Style(), rec) })
	}
	if err := w.c.Out.Record(change); err != nil {
		return err
	}
	if w.c.Out.Tables() {
		w.c.Diag.Notef("dry run: %s was not sent", change.ID)
	}
	return nil
}

// pendingStore keeps the client's own changes in the cache. Every method is
// best effort: a cache that cannot be opened is one warning, never the
// command's failure, because the server is the source of truth.
type pendingStore struct {
	c       *Context
	path    string
	server  string
	cache   *cache.Cache
	warned  bool
	broken  bool
	checked bool
}

// pendingStore opens the cache for pending changes, or warns once and
// returns a store that does nothing.
func (c *Context) pendingStore(serverURL string) *pendingStore {
	store := &pendingStore{c: c, server: serverURL}
	cfg, err := c.Config()
	if err != nil {
		store.warn(err)
		return store
	}
	store.path = cfg.Get("cache.path")
	return store
}

func (p *pendingStore) warn(err error) {
	p.broken = true
	if p.warned {
		return
	}
	p.warned = true
	p.c.Diag.Warnf("not keeping the local copy of your changes: %v", err)
}

func (p *pendingStore) open() *cache.Cache {
	if p.broken {
		return nil
	}
	if p.checked {
		return p.cache
	}
	p.checked = true
	if p.path == "" {
		p.warn(errors.New("cache.path is empty"))
		return nil
	}
	ch, err := cache.Open(p.path)
	if err == nil {
		if err = ch.CheckServer(p.c.Ctx, p.server); err != nil {
			ch.Close()
		}
	}
	if err != nil {
		p.warn(err)
		return nil
	}
	p.cache = ch
	return ch
}

func (p *pendingStore) close() {
	if p.cache != nil {
		p.cache.Close()
		p.cache = nil
	}
}

func (p *pendingStore) update(change *domain.Change) {
	if change == nil {
		return
	}
	ch := p.open()
	if ch == nil {
		return
	}
	if err := ch.ApplyPendingUpdate(p.c.Ctx, change); err != nil {
		p.warn(err)
	}
}

func (p *pendingStore) put(change *domain.Change) {
	if change == nil {
		return
	}
	ch := p.open()
	if ch == nil {
		return
	}
	if err := ch.PutPendingChange(p.c.Ctx, p.server, change); err != nil {
		p.warn(err)
	}
}

func (p *pendingStore) get(id string) *domain.Change {
	ch := p.open()
	if ch == nil {
		return nil
	}
	change, err := ch.PendingChange(p.c.Ctx, id)
	if err != nil {
		return nil
	}
	return change
}

// refresh asks the server about every open local change and keeps what it
// says: an applied one leaves the cache, a rejected or withdrawn one keeps
// its record and reason, and one the server no longer has is marked unknown
// with its draft kept. knowledgebase sync and knowledgebase change get both call it
// (.design/11-client-cache-and-sync.md).
func (p *pendingStore) refresh(cl *client.Client) error {
	ch := p.open()
	if ch == nil {
		return nil
	}
	local, err := ch.PendingChanges(p.c.Ctx)
	if err != nil {
		return err
	}
	for _, change := range local {
		if !change.Status.Open() {
			continue
		}
		var resp api.ChangeDetailResponse
		err := cl.Get(p.c.Ctx, client.Path("changes", change.ID), nil, &resp)
		if client.NotFound(err) {
			if err := ch.MarkPendingUnknown(p.c.Ctx, change.ID, p.c.Env.Now().UTC().Format(time.RFC3339)); err != nil {
				return err
			}
			p.c.Diag.Warnf("change %s is no longer on the server; its local draft is kept", change.ID)
			continue
		}
		if err != nil {
			var apiErr *client.Error
			if errors.As(err, &apiErr) && (apiErr.Status == 401 || apiErr.Status == 403) {
				return nil // a read-only token has no changes of its own
			}
			return err
		}
		if err := ch.ApplyPendingUpdate(p.c.Ctx, &resp.Change); err != nil {
			return err
		}
	}
	return nil
}
