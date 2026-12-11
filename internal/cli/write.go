package cli

import (
	"crypto/rand"
	"errors"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// writer is one write command's world: the local database it stages changes
// in, the source reads and local validation go through, and the review
// service that runs checks. There is no server and no second cache.
type writer struct {
	c      *Context
	db     *localDB
	src    *source
	dryRun bool
	// service is nil for a dry run: nothing is staged.
	service *change.Service
}

// newWriter opens the local database. A real write takes the one-writer lock;
// --dry-run reads an existing database and writes nothing.
func (c *Context) newWriter(dryRun bool) (*writer, int) {
	open := c.openLocalWrite
	if dryRun {
		open = c.openLocalRead
	}
	db, code := open()
	if db == nil {
		return nil, code
	}
	w := &writer{c: c, db: db, dryRun: dryRun}
	w.src = &source{
		c: c, db: db,
		types: map[string]*domain.Type{}, typeMiss: map[string]*domain.Problem{},
		keys: map[string]*domain.KeyDef{}, keyMiss: map[string]*domain.Problem{},
	}
	if !dryRun {
		w.service = change.NewService(db.st, nil).WithClock(c.Env.Now)
	}
	return w, ExitOK
}

func (w *writer) close() {
	if w.src != nil {
		w.src.close()
		w.src = nil
	}
}

// newChange builds a pending change with this process's IDs and clock.
func (w *writer) newChange(message string, ops []domain.Op) (*domain.Change, error) {
	now := w.c.Env.Now().UTC()
	id, err := domain.NewChangeIDAt(now, rand.Reader)
	if err != nil {
		return nil, err
	}
	actor := localActor()
	return &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: id, Author: domain.Author{ID: actor.ID, Name: actor.Name}, Message: message, Status: domain.ChangePending,
		Ops: ops, CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339),
	}, nil
}

// check validates a change against the local published state before it is
// staged. The store and the service repeat structural validation.
func (w *writer) check(ch *domain.Change) (int, error) {
	world, err := w.db.st.Snapshot(w.c.Ctx)
	if err != nil {
		return ExitFailed, err
	}
	for i := range ch.Ops {
		if before := ch.Ops[i].Before; before != nil && before.Status != domain.StatusDeleted {
			world.AddEntry(before)
		}
	}
	for i := range ch.Ops {
		if ch.Ops[i].After != nil {
			ch.Ops[i].After = domain.NormalizeEntry(ch.Ops[i].After, world)
		}
	}
	problems := domain.ValidateChange(ch, world)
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

// submit stages the change, optionally applies it with force or runs its
// checks, and prints the result. It is the single write path for every entry
// command.
func (w *writer) submit(ch *domain.Change, force bool, reason string, wait bool) int {
	if w.dryRun {
		if err := w.printDraft(ch); err != nil {
			return w.c.Fail(err)
		}
		return ExitOK
	}
	actor := localActor()
	req := change.CreateRequest{ID: ch.ID, Message: ch.Message}
	for _, op := range ch.Ops {
		input := change.InputOp{Op: op.Op, EntryID: op.EntryID, BaseRev: op.BaseRev}
		if op.Op != domain.OpRemove {
			input.Entry = op.After
		}
		req.Ops = append(req.Ops, input)
	}
	created, err := w.service.Create(w.c.Ctx, req, domain.Author{ID: actor.ID, Name: actor.Name})
	if err != nil {
		return w.reportWrite(err)
	}
	if force {
		applied, err := w.service.Force(w.c.Ctx, created.ID, domain.Author{ID: actor.ID, Name: actor.Name}, reason)
		if err != nil {
			return w.reportWrite(err)
		}
		if wait {
			_ = w.service.ProcessPostForce(w.c.Ctx, created.ID)
			if got, err := w.service.Get(w.c.Ctx, created.ID); err == nil {
				applied = got
			}
		}
		w.print(applied)
		return ExitOK
	}
	if wait {
		if err := w.service.Process(w.c.Ctx, created.ID); err != nil {
			return w.reportWrite(err)
		}
		if got, err := w.service.Get(w.c.Ctx, created.ID); err == nil {
			created = got
		}
	}
	w.print(created)
	if wait {
		switch created.Status {
		case domain.ChangeReady, domain.ChangeApplied:
			return ExitOK
		}
		return ExitProblems
	}
	return ExitOK
}

// reportWrite maps a failed write to a problem: a moved base is a rev
// problem with a hint to read again and retry.
func (w *writer) reportWrite(err error) int {
	var validation *store.ValidationError
	switch {
	case errors.As(err, &validation):
		for _, problem := range validation.Problems {
			w.c.Problem(problem)
		}
		return ExitProblems
	case errors.Is(err, store.ErrStale):
		w.c.Problem(domain.Problem{Path: w.src.where(), Rule: domain.RuleRev, Level: domain.LevelError,
			Message: err.Error() + "; read the entry again and make the change again"})
		return ExitProblems
	}
	return w.c.localProblems(err)
}

// print writes the change as a record; on a terminal one change is shown
// with its diff and checks, and a note says how to follow it.
func (w *writer) print(ch *domain.Change) {
	if w.c.Out.Tables() && ch != nil {
		w.c.Out.Detail(func(rec map[string]any) string { return ChangeDetail(w.c.Out.Style(), rec) })
	}
	_ = w.c.Out.Record(ch)
	if w.c.Out.Tables() && ch != nil {
		w.c.Diag.Notef("%s %s; run knowledgebase change get %s to follow it", changeStatusVerb(ch.Status), ch.ID, ch.ID)
	}
}

// changeStatusVerb is the short verb for a change's state.
func changeStatusVerb(status domain.ChangeStatus) string {
	if status == domain.ChangeApplied {
		return "applied"
	}
	return "submitted"
}

// printDraft prints what the write would send, and nothing is sent: the
// change record, with its diff on a terminal (cli-tools §9).
func (w *writer) printDraft(ch *domain.Change) error {
	if w.c.Out.Tables() {
		w.c.Out.Detail(func(rec map[string]any) string { return ChangeDetail(w.c.Out.Style(), rec) })
	}
	if err := w.c.Out.Record(ch); err != nil {
		return err
	}
	if w.c.Out.Tables() {
		w.c.Diag.Notef("dry run: %s was not staged", ch.ID)
	}
	return nil
}
