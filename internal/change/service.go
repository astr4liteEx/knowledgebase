// Package change owns the local single-user change workflow: create a staged
// proposal, validate it, run checks, apply it in one transaction and undo an
// applied change from the oplog. Peer approval, reviewers, withdrawal and
// force are not part of the core. Structural validation is always domain
// validation and never runs on a published entry directly.
package change

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// InputOp is one proposed operation from a client. Entry is the desired entry
// for add/set; remove uses only the ID and base revision.
type InputOp struct {
	Op      domain.OpKind
	EntryID string
	BaseRev string
	Entry   *domain.Entry
}

// CreateRequest is a staged proposal before the service fills in before
// snapshots. There is no reviewer and no apply-when-ready in the solo core.
type CreateRequest struct {
	ID         string
	Message    string
	Ops        []InputOp
	Assistance *domain.Assistance
}

// Service is the local change workflow and check runner.
type Service struct {
	store  *store.Store
	checks *check.Runner
	now    func() time.Time
	budget time.Duration
}

// NewService builds a service. A nil check runner uses a default runner.
func NewService(st *store.Store, runner *check.Runner) *Service {
	if runner == nil {
		runner = check.NewRunner(st, nil)
	}
	return &Service{store: st, checks: runner, now: time.Now}
}

// WithBudget fixes the per-change check budget. Without it the budget is the
// runner's current checks.change_budget setting.
func (s *Service) WithBudget(d time.Duration) *Service {
	if d > 0 {
		s.budget = d
	}
	return s
}

// Runner returns the check runner the service uses.
func (s *Service) Runner() *check.Runner { return s.checks }

func (s *Service) changeBudget(ctx context.Context) time.Duration {
	if s.budget > 0 {
		return s.budget
	}
	return s.checks.CurrentSettings(ctx).ChangeBudget
}

// WithClock sets the service clock.
func (s *Service) WithClock(now func() time.Time) *Service {
	if now != nil {
		s.now = now
	}
	return s
}

func (s *Service) clock() time.Time {
	if s.now == nil {
		return time.Now()
	}
	return s.now().UTC()
}

// Create builds before snapshots, validates structure, stores the staged
// change and returns it. It does not run checks or write published content.
// Retrying the same change ID by the same author returns the stored change.
func (s *Service) Create(ctx context.Context, req CreateRequest, author domain.Author) (*domain.Change, error) {
	if existing, err := s.store.Change(ctx, req.ID); err == nil {
		if existing.Author.ID != "" && author.ID != "" && existing.Author.ID != author.ID {
			return nil, fmt.Errorf("%w: change %s belongs to another author", store.ErrExists, req.ID)
		}
		if req.Assistance != nil && existing.Assistance == nil {
			return nil, fmt.Errorf("%w: assistance cannot be added to an existing change; submit a new change", store.ErrExists)
		}
		return existing, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	change := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: req.ID, Author: author, Message: req.Message,
		Status: domain.ChangeStaged, CreatedAt: s.clock().Format(time.RFC3339),
		UpdatedAt:  s.clock().Format(time.RFC3339),
		Assistance: req.Assistance,
	}
	added := make(map[string]*domain.Entry)
	for i, input := range req.Ops {
		if !input.Op.Valid() {
			return nil, fmt.Errorf("%w: op %d has unknown kind %q", store.ErrInvalid, i+1, input.Op)
		}
		if !domain.IsEntryID(input.EntryID) {
			return nil, fmt.Errorf("%w: op %d entry_id is invalid", store.ErrInvalid, i+1)
		}
		switch input.Op {
		case domain.OpAdd:
			if input.Entry == nil || input.Entry.ID != input.EntryID {
				return nil, fmt.Errorf("%w: op %d add needs an entry with the same id", store.ErrInvalid, i+1)
			}
			if input.BaseRev != "" {
				return nil, fmt.Errorf("%w: op %d add has a base revision", store.ErrInvalid, i+1)
			}
			after := clone(input.Entry)
			change.Ops = append(change.Ops, domain.Op{Op: domain.OpAdd, EntryID: input.EntryID, After: after})
			added[input.EntryID] = after
		case domain.OpSet:
			if input.Entry == nil || input.Entry.ID != input.EntryID {
				return nil, fmt.Errorf("%w: op %d set needs an entry with the same id", store.ErrInvalid, i+1)
			}
			before := added[input.EntryID]
			base := input.BaseRev
			if before == nil {
				current, err := s.store.Entry(ctx, input.EntryID)
				if err != nil {
					return nil, err
				}
				before = current
				if base == "" {
					return nil, fmt.Errorf("%w: op %d set needs base_rev", store.ErrInvalid, i+1)
				}
			}
			after := clone(input.Entry)
			change.Ops = append(change.Ops, domain.Op{
				Op: domain.OpSet, EntryID: input.EntryID, BaseRev: base, Before: before, After: after,
			})
			added[input.EntryID] = after
		case domain.OpRemove:
			if input.Entry != nil {
				return nil, fmt.Errorf("%w: op %d remove does not take an entry", store.ErrInvalid, i+1)
			}
			before := added[input.EntryID]
			if before == nil {
				current, err := s.store.Entry(ctx, input.EntryID)
				if err != nil {
					return nil, err
				}
				before = current
			}
			if input.BaseRev == "" {
				return nil, fmt.Errorf("%w: op %d remove needs base_rev", store.ErrInvalid, i+1)
			}
			change.Ops = append(change.Ops, domain.Op{
				Op: domain.OpRemove, EntryID: input.EntryID, BaseRev: input.BaseRev, Before: before,
			})
			delete(added, input.EntryID)
		}
	}
	change.Ops = domain.NormalizeOps(change.Ops)
	snapshot, err := s.store.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	if p := domain.ValidateChange(change, snapshot); p.HasErrors() {
		return nil, &store.ValidationError{Problems: p}
	}
	if err := s.store.SaveChange(ctx, change); err != nil {
		return nil, err
	}
	return change, nil
}

func clone(entry *domain.Entry) *domain.Entry {
	if entry == nil {
		return nil
	}
	out := *entry
	out.Tags = append([]string(nil), entry.Tags...)
	out.Links = append([]domain.Link(nil), entry.Links...)
	out.Keys = make(map[string][]string, len(entry.Keys))
	for key, values := range entry.Keys {
		out.Keys[key] = append([]string(nil), values...)
	}
	return &out
}

// Get returns one change.
func (s *Service) Get(ctx context.Context, id string) (*domain.Change, error) {
	return s.store.Change(ctx, id)
}

// List returns changes matching filter.
func (s *Service) List(ctx context.Context, filter store.ChangeFilter) ([]*domain.Change, error) {
	return s.store.ListChanges(ctx, filter)
}

// Validate revalidates a staged change against the live state without running
// policy checks. A moved base revision makes it stale; any other structural
// failure makes it failed with a structure run. A valid change stays staged.
func (s *Service) Validate(ctx context.Context, id string) (*domain.Change, error) {
	change, err := s.store.Change(ctx, id)
	if err != nil {
		return nil, err
	}
	switch change.Status.Current() {
	case domain.ChangeStaged, domain.ChangeFailed:
	case domain.ChangeApplied:
		return change, nil
	default:
		return change, fmt.Errorf("%w: change %s is %s", store.ErrInvalid, id, change.Status.Current())
	}
	change.Status = domain.ChangeStaged
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	snapshot, err := s.store.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	valid := s.validateBeforeChecks(change, snapshot)
	if err := s.store.SaveChange(ctx, change); err != nil {
		return nil, err
	}
	if !valid {
		if change.Status == domain.ChangeStale {
			return change, fmt.Errorf("%w: change %s is stale; read the entry again and make the change again", store.ErrStale, id)
		}
		return change, fmt.Errorf("%w: change %s failed structural validation", store.ErrInvalid, id)
	}
	return change, nil
}

// Check validates and runs the configured checks synchronously, storing the
// runs on the staged change. It writes no published content. A structural
// failure or a required check failure leaves the change failed.
func (s *Service) Check(ctx context.Context, id string) (*domain.Change, error) {
	change, err := s.store.Change(ctx, id)
	if err != nil {
		return nil, err
	}
	switch change.Status.Current() {
	case domain.ChangeStaged, domain.ChangeFailed:
	case domain.ChangeApplied:
		return change, nil
	default:
		return change, fmt.Errorf("%w: change %s is %s", store.ErrInvalid, id, change.Status.Current())
	}
	change.Status = domain.ChangeStaged
	change.Checks = nil
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	snapshot, err := s.store.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	if !s.validateBeforeChecks(change, snapshot) {
		if err := s.store.SaveChange(ctx, change); err != nil {
			return nil, err
		}
		if change.Status == domain.ChangeStale {
			return change, fmt.Errorf("%w: change %s is stale; read the entry again and make the change again", store.ErrStale, id)
		}
		return change, fmt.Errorf("%w: change %s failed structural validation", store.ErrInvalid, id)
	}
	runCtx, cancel := context.WithTimeout(ctx, s.changeBudget(ctx))
	outcome := s.checks.Run(runCtx, change, snapshot)
	cancel()
	if runCtx.Err() == context.DeadlineExceeded {
		outcome.Status = domain.ChangeFailed
		outcome.Runs = append(outcome.Runs, domain.CheckRun{
			Name: "budget", Stage: 0, Status: domain.CheckFailed,
			Error: "change check budget exceeded",
		})
	}
	change.Checks = outcome.Runs
	change.Status = outcome.Status
	if change.Status == domain.ChangeApplied {
		change.Status = domain.ChangeStaged
	}
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	if err := s.store.SaveChange(ctx, change); err != nil {
		return nil, err
	}
	if change.Status == domain.ChangeFailed {
		return change, fmt.Errorf("%w: change %s failed its checks; fix the change and recheck", store.ErrInvalid, id)
	}
	return change, nil
}

// Apply validates and runs the checks again, then applies every op in one
// transaction. A failed check, a stale base revision or any store error
// leaves published content untouched. Re-applying an applied change returns
// the stored record unchanged.
func (s *Service) Apply(ctx context.Context, id string) (*domain.Change, error) {
	change, err := s.store.Change(ctx, id)
	if err != nil {
		return nil, err
	}
	switch change.Status.Current() {
	case domain.ChangeApplied:
		return change, nil
	case domain.ChangeStaged, domain.ChangeFailed:
	default:
		return change, fmt.Errorf("%w: change %s is %s", store.ErrInvalid, id, change.Status.Current())
	}
	snapshot, err := s.store.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	change.Status = domain.ChangeStaged
	if !s.validateBeforeChecks(change, snapshot) {
		if err := s.store.SaveChange(ctx, change); err != nil {
			return nil, err
		}
		if change.Status == domain.ChangeStale {
			return change, fmt.Errorf("%w: change %s is stale; read the entry again and make the change again", store.ErrStale, id)
		}
		return change, fmt.Errorf("%w: change %s failed structural validation", store.ErrInvalid, id)
	}
	runCtx, cancel := context.WithTimeout(ctx, s.changeBudget(ctx))
	outcome := s.checks.Run(runCtx, change, snapshot)
	cancel()
	if runCtx.Err() == context.DeadlineExceeded {
		outcome.Status = domain.ChangeFailed
		outcome.Runs = append(outcome.Runs, domain.CheckRun{
			Name: "budget", Stage: 0, Status: domain.CheckFailed,
			Error: "change check budget exceeded",
		})
	}
	change.Checks = outcome.Runs
	if outcome.Status == domain.ChangeFailed {
		change.Status = domain.ChangeFailed
		change.UpdatedAt = s.clock().Format(time.RFC3339)
		if err := s.store.SaveChange(ctx, change); err != nil {
			return nil, err
		}
		return change, fmt.Errorf("%w: change %s failed its checks; nothing was applied", store.ErrInvalid, id)
	}
	result, err := s.store.Apply(ctx, change, store.ApplyOptions{Now: s.clock()})
	if err != nil {
		if errors.Is(err, store.ErrStale) {
			_ = s.markStale(ctx, id)
		}
		return nil, err
	}
	return result.Change, nil
}

func (s *Service) validateBeforeChecks(change *domain.Change, snapshot *domain.MapWorld) bool {
	problems := domain.ValidateChange(change, snapshot)
	if !problems.HasErrors() {
		return true
	}
	revs := problems.ByRule(domain.RuleRev)
	if len(revs) > 0 && len(revs) == len(problems.Errors()) {
		change.Status = domain.ChangeStale
		change.Checks = nil
	} else {
		change.Status = domain.ChangeFailed
		change.Checks = []domain.CheckRun{{
			Name: "structure", Stage: 0, Status: domain.CheckFailed,
			Problems: problems, Error: "structural validation failed",
		}}
	}
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	return false
}

func (s *Service) markStale(ctx context.Context, id string) error {
	change, err := s.store.Change(ctx, id)
	if err != nil {
		return err
	}
	change.Status = domain.ChangeStale
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	return s.store.SaveChange(ctx, change)
}

// RevertRevision names one entry revision to restore.
type RevertRevision struct {
	EntryID string
	Rev     string
}

// Revert builds a new staged change restoring one entry revision.
func (s *Service) Revert(ctx context.Context, entryID, rev, message string, author domain.Author) (*domain.Change, error) {
	return s.RevertRevisions(ctx, []RevertRevision{{EntryID: entryID, Rev: rev}}, message, author)
}

// RevertRevisions builds a staged change restoring one or more entry
// revisions. The caller can include link-removal ops for a cleanup revert by
// composing a change instead of calling this helper.
func (s *Service) RevertRevisions(ctx context.Context, revisions []RevertRevision, message string, author domain.Author) (*domain.Change, error) {
	if len(revisions) == 0 {
		return nil, fmt.Errorf("%w: revert needs at least one revision", store.ErrInvalid)
	}
	ops := make([]InputOp, 0, len(revisions))
	for _, target := range revisions {
		if !domain.IsEntryID(target.EntryID) {
			return nil, fmt.Errorf("%w: revert entry_id %q is invalid", store.ErrInvalid, target.EntryID)
		}
		revision, err := s.store.EntryVersion(ctx, target.EntryID, target.Rev)
		if err != nil {
			return nil, err
		}
		if revision.Status != domain.StatusPublished {
			return nil, fmt.Errorf("%w: revision %s of %s is a tombstone", store.ErrInvalid, target.Rev, target.EntryID)
		}
		current, err := s.store.EntryAny(ctx, target.EntryID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		input := InputOp{EntryID: target.EntryID, Entry: clone(revision)}
		if current == nil || current.Status == domain.StatusDeleted {
			input.Op = domain.OpAdd
		} else {
			input.Op = domain.OpSet
			input.BaseRev = current.Rev
			input.Entry.CreatedAt = current.CreatedAt
		}
		ops = append(ops, input)
	}
	if message == "" {
		if len(revisions) == 1 {
			message = fmt.Sprintf("Revert %s to %s", revisions[0].EntryID, revisions[0].Rev)
		} else {
			message = fmt.Sprintf("Revert %d entries", len(revisions))
		}
	}
	id, err := domain.NewChangeIDAt(s.clock(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return s.Create(ctx, CreateRequest{ID: id, Message: message, Ops: ops}, author)
}

// Undo builds an inverse change from the oplog rows of an applied change and
// applies it. It refuses when the current entry no longer matches the state
// the original change produced, so a changed current revision is never
// silently overwritten. The inverse change is itself recorded in the oplog,
// so it can be undone again.
func (s *Service) Undo(ctx context.Context, changeID, message string, author domain.Author) (*domain.Change, error) {
	events, err := s.store.OplogForChange(ctx, changeID)
	if err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, fmt.Errorf("%w: no applied entry operations for change %s", store.ErrNotFound, changeID)
	}
	ops := make([]InputOp, 0, len(events))
	for i := len(events) - 1; i >= 0; i-- {
		event := events[i]
		if event.Action != "entry.add" && event.Action != "entry.set" && event.Action != "entry.remove" {
			return nil, fmt.Errorf("%w: change %s has no entry operation to undo", store.ErrInvalid, changeID)
		}
		var before, after *domain.Entry
		if len(event.Before) > 0 {
			var e domain.Entry
			if err := json.Unmarshal(event.Before, &e); err != nil {
				return nil, err
			}
			before = &e
		}
		if len(event.After) > 0 {
			var e domain.Entry
			if err := json.Unmarshal(event.After, &e); err != nil {
				return nil, err
			}
			after = &e
		}
		current, err := s.store.EntryAny(ctx, event.Target)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if after == nil {
			if current == nil || current.Status != domain.StatusDeleted {
				return nil, fmt.Errorf("%w: entry %s changed since the change was removed; apply a new change instead", store.ErrStale, event.Target)
			}
		} else if current == nil || current.Status == domain.StatusDeleted || current.Rev != after.Rev {
			return nil, fmt.Errorf("%w: entry %s no longer matches the applied change; apply a new change instead", store.ErrStale, event.Target)
		}
		switch {
		case after == nil:
			restored := clone(before)
			restored.Rev, restored.UpdatedAt = "", ""
			restored.Status = domain.StatusPublished
			ops = append(ops, InputOp{Op: domain.OpAdd, EntryID: restored.ID, Entry: restored})
		case before == nil:
			ops = append(ops, InputOp{Op: domain.OpRemove, EntryID: current.ID, BaseRev: current.Rev})
		default:
			restored := clone(before)
			restored.ID = current.ID
			restored.Type = current.Type
			restored.Slug = current.Slug
			restored.CreatedAt = current.CreatedAt
			restored.Rev, restored.UpdatedAt = "", ""
			restored.Status = domain.StatusPublished
			ops = append(ops, InputOp{Op: domain.OpSet, EntryID: current.ID, BaseRev: current.Rev, Entry: restored})
		}
	}
	if message == "" {
		message = "Undo " + changeID
	}
	id, err := domain.NewChangeIDAt(s.clock(), rand.Reader)
	if err != nil {
		return nil, err
	}
	staged, err := s.Create(ctx, CreateRequest{ID: id, Message: message, Ops: ops}, author)
	if err != nil {
		return nil, err
	}
	return s.Apply(ctx, staged.ID)
}
