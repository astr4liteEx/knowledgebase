// Package change owns the review state machine: create a proposal, run
// structural validation, run policy checks, approve or reject, force, apply,
// revert and diff. Structural validation is always domain validation; force
// never skips it (ADR 0007).
package change

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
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

// CreateRequest is a proposal before the service fills in before snapshots.
// ApplyWhenReady records an approval given at submission: the reviewer's
// decision is applied as soon as the checks make the change ready. Callers
// must only set it for a token with the review scope.
type CreateRequest struct {
	ID             string
	Message        string
	Ops            []InputOp
	ApplyWhenReady *domain.Author
	Assistance     *domain.Assistance
	DraftProof     *store.DraftProof
}

// ApplyWhenReadyMember is the change member holding an approval given at
// submission. It is a knowledgebase extension member, so the change record schema does
// not change; it is never set from the client API.
const ApplyWhenReadyMember = "x-kb-apply-when-ready"

// ApplyWhenReady returns the reviewer who asked for the change to apply as
// soon as it is ready.
func ApplyWhenReady(c *domain.Change) (*domain.Author, bool) {
	if c == nil {
		return nil, false
	}
	raw, ok := c.Extra[ApplyWhenReadyMember]
	if !ok {
		return nil, false
	}
	var reviewer domain.Author
	if err := json.Unmarshal(raw, &reviewer); err != nil || reviewer.ID == "" {
		return nil, false
	}
	return &reviewer, true
}

// Service is the change state machine and check worker.
type Service struct {
	store   *store.Store
	checks  *check.Runner
	now     func() time.Time
	queue   chan workItem
	workers int
	budget  time.Duration
	wg      sync.WaitGroup
	runMu   sync.Mutex
	running map[string]bool
}

type workItem struct {
	id        string
	postForce bool
}

// NewService builds a service. A nil check runner uses a default runner.
func NewService(st *store.Store, runner *check.Runner) *Service {
	if runner == nil {
		runner = check.NewRunner(st, nil)
	}
	return &Service{
		store: st, checks: runner, now: time.Now,
		queue: make(chan workItem, 1024), workers: 2,
		running: make(map[string]bool),
	}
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

// Start recovers queued work and starts the check workers.
func (s *Service) Start(ctx context.Context) {
	go s.recover(ctx)
	for i := 0; i < s.workers; i++ {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case item := <-s.queue:
					if item.postForce {
						_ = s.ProcessPostForce(ctx, item.id)
					} else {
						_ = s.Process(ctx, item.id)
					}
				}
			}
		}()
	}
}

// Wait waits for the workers to stop. Call after the Start context is done.
func (s *Service) Wait() { s.wg.Wait() }

func (s *Service) recover(ctx context.Context) {
	pending, err := s.store.ListChanges(ctx, store.ChangeFilter{
		Statuses: []string{string(domain.ChangePending), string(domain.ChangeChecking)}, Limit: 500,
	})
	if err == nil {
		for _, c := range pending {
			s.enqueue(workItem{id: c.ID})
		}
	}
	applied, err := s.store.ListChanges(ctx, store.ChangeFilter{Statuses: []string{string(domain.ChangeApplied)}, Limit: 500})
	if err == nil {
		for _, c := range applied {
			if c.Forced && !hasAfterForce(c.Checks) {
				s.enqueue(workItem{id: c.ID, postForce: true})
				continue
			}
			for _, run := range c.Checks {
				if run.Status == domain.CheckQueuedAfterForce {
					s.enqueue(workItem{id: c.ID, postForce: true})
					break
				}
			}
		}
	}
}

func (s *Service) enqueue(item workItem) {
	select {
	case s.queue <- item:
	default:
		go func() { s.queue <- item }()
	}
}

func (s *Service) clock() time.Time {
	if s.now == nil {
		return time.Now()
	}
	return s.now().UTC()
}

// Create builds before snapshots, validates structure, stores the pending
// change and queues checks. Retrying the same change ID by the same author
// returns the stored change.
func (s *Service) Create(ctx context.Context, req CreateRequest, author domain.Author) (*domain.Change, error) {
	if existing, err := s.store.Change(ctx, req.ID); err == nil {
		if existing.Author.ID != "" && author.ID != "" && existing.Author.ID != author.ID {
			return nil, fmt.Errorf("%w: change %s belongs to another author", store.ErrExists, req.ID)
		}
		if req.Assistance != nil && existing.Assistance == nil {
			return nil, fmt.Errorf("%w: assistance cannot be added to an existing change; submit a new change", store.ErrExists)
		}
		if req.DraftProof != nil && !sameDraftRetry(req, existing) {
			return nil, fmt.Errorf("%w: the assisted change already exists with different content", store.ErrExists)
		}
		return existing, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	change := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: req.ID, Author: author, Message: req.Message,
		Status: domain.ChangePending, CreatedAt: s.clock().Format(time.RFC3339),
		UpdatedAt:  s.clock().Format(time.RFC3339),
		Assistance: req.Assistance,
	}
	if req.ApplyWhenReady != nil {
		if req.Assistance != nil {
			return nil, fmt.Errorf("%w: assisted changes cannot apply when ready", store.ErrInvalid)
		}
		if req.ApplyWhenReady.ID == "" {
			return nil, fmt.Errorf("%w: apply-when-ready needs a reviewer", store.ErrInvalid)
		}
		data, err := json.Marshal(req.ApplyWhenReady)
		if err != nil {
			return nil, err
		}
		change.Extra = map[string]json.RawMessage{ApplyWhenReadyMember: data}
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
	if err := s.store.SaveChangeWithDraft(ctx, change, req.DraftProof); err != nil {
		return nil, err
	}
	s.enqueue(workItem{id: change.ID})
	return change, nil
}

func sameDraftRetry(req CreateRequest, existing *domain.Change) bool {
	if req.Assistance == nil || existing.Assistance == nil || *req.Assistance != *existing.Assistance ||
		req.Message != existing.Message || len(req.Ops) != 1 || len(existing.Ops) != 1 {
		return false
	}
	input, op := req.Ops[0], existing.Ops[0]
	if input.Op != op.Op || input.EntryID != op.EntryID || input.BaseRev != op.BaseRev {
		return false
	}
	a, err := json.Marshal(input.Entry)
	if err != nil {
		return false
	}
	b, err := json.Marshal(op.After)
	return err == nil && bytes.Equal(a, b)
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

// validateBeforeChecks revalidates a stored change against the live state.
// A moved base revision makes it stale; any other structural failure makes it
// failed with a structure run. Structural failures are never blocked changes.
func (s *Service) validateBeforeChecks(ctx context.Context, change *domain.Change, snapshot *domain.MapWorld) (bool, error) {
	problems := domain.ValidateChange(change, snapshot)
	if !problems.HasErrors() {
		return true, nil
	}
	revs := problems.ByRule(domain.RuleRev)
	if len(revs) > 0 && len(revs) == len(problems.Errors()) {
		change.Status = domain.ChangeStale
	} else {
		change.Status = domain.ChangeFailed
		change.Checks = []domain.CheckRun{{
			Name: "structure", Stage: 0, Status: domain.CheckFailed,
			Problems: problems, Error: "structural validation failed",
		}}
	}
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	return false, s.store.SaveChange(ctx, change)
}

// Process runs checks for a pending or checking change and updates its status.
func (s *Service) Process(ctx context.Context, id string) error {
	s.runMu.Lock()
	if s.running["check:"+id] {
		s.runMu.Unlock()
		return nil
	}
	s.running["check:"+id] = true
	s.runMu.Unlock()
	defer func() {
		s.runMu.Lock()
		delete(s.running, "check:"+id)
		s.runMu.Unlock()
	}()
	change, err := s.store.Change(ctx, id)
	if err != nil {
		return err
	}
	if change.Status != domain.ChangePending && change.Status != domain.ChangeChecking {
		return nil
	}
	change.Status = domain.ChangeChecking
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	if err := s.store.SaveChange(ctx, change); err != nil {
		return err
	}
	snapshot, err := s.store.Snapshot(ctx)
	if err != nil {
		return err
	}
	valid, err := s.validateBeforeChecks(ctx, change, snapshot)
	if err != nil || !valid {
		return err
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
	// A withdraw or decision may have raced the worker; do not overwrite it.
	if current, err := s.store.Change(ctx, id); err == nil {
		if current.Status == domain.ChangeWithdrawn || current.Status == domain.ChangeRejected || current.Status == domain.ChangeApplied {
			return nil
		}
	}
	change.Status = outcome.Status
	change.Checks = outcome.Runs
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	if err := s.store.SaveChange(ctx, change); err != nil {
		return err
	}
	// An approval given at submission applies once the checks pass. A blocked
	// or failed change still waits for a reviewer's decision.
	if change.Status == domain.ChangeReady {
		if reviewer, ok := ApplyWhenReady(change); ok {
			_, err := s.approve(ctx, id, *reviewer, "applied when checks passed (approved at submission)", true, "")
			switch {
			case errors.Is(err, store.ErrAuth), errors.Is(err, store.ErrInvalid):
				// Do not revive an old decision if a role is later restored or
				// four-eyes is turned off. A fresh review is required.
				return s.store.CancelChangeIntent(ctx, id, ApplyWhenReadyMember, *reviewer)
			case err != nil && !errors.Is(err, store.ErrStale):
				return err
			}
		}
	}
	return nil
}

// ProcessPostForce reruns policy checks for an applied forced change.
func (s *Service) ProcessPostForce(ctx context.Context, id string) error {
	s.runMu.Lock()
	if s.running["post:"+id] {
		s.runMu.Unlock()
		return nil
	}
	s.running["post:"+id] = true
	s.runMu.Unlock()
	defer func() {
		s.runMu.Lock()
		delete(s.running, "post:"+id)
		s.runMu.Unlock()
	}()
	change, err := s.store.Change(ctx, id)
	if err != nil {
		return err
	}
	if change.Status != domain.ChangeApplied {
		return nil
	}
	snapshot, err := s.store.Snapshot(ctx)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, s.changeBudget(ctx))
	outcome := s.checks.RunPostForce(runCtx, change, snapshot)
	cancel()
	if len(outcome.Runs) == 0 {
		outcome.Runs = []domain.CheckRun{{Name: "checks", Stage: 0, Status: domain.CheckSkippedAfterForce}}
	}
	change.Checks = outcome.Runs
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	return s.store.SaveChange(ctx, change)
}

// Recheck resets the check runs and queues the change again.
func (s *Service) Recheck(ctx context.Context, id string) error {
	change, err := s.store.Change(ctx, id)
	if err != nil {
		return err
	}
	switch change.Status {
	case domain.ChangeReady, domain.ChangeBlocked, domain.ChangeFailed,
		domain.ChangePending, domain.ChangeChecking:
	default:
		return fmt.Errorf("%w: change %s is %s", store.ErrInvalid, id, change.Status)
	}
	change.Status = domain.ChangeChecking
	change.Checks = nil
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	if err := s.store.SaveChange(ctx, change); err != nil {
		return err
	}
	s.enqueue(workItem{id: id})
	return nil
}

// Approve applies a ready change after recording the reviewer.
func (s *Service) Approve(ctx context.Context, id string, reviewer domain.Author, note string) (*domain.Change, error) {
	return s.approve(ctx, id, reviewer, note, false, "")
}

// ApproveFromAccountSession is an explicit browser review. The store checks
// the account session and its current review grant in the apply transaction.
func (s *Service) ApproveFromAccountSession(ctx context.Context, id string, reviewer domain.Author, note, sessionID string) (*domain.Change, error) {
	return s.approve(ctx, id, reviewer, note, false, sessionID)
}

func (s *Service) approve(ctx context.Context, id string, reviewer domain.Author, note string, deferred bool, sessionID string) (*domain.Change, error) {
	change, err := s.store.Change(ctx, id)
	if err != nil {
		return nil, err
	}
	if change.Status != domain.ChangeReady {
		return nil, fmt.Errorf("%w: change %s is %s", store.ErrInvalid, id, change.Status)
	}
	change.Status = domain.ChangeApproved
	change.Reviewer = &reviewer
	change.ReviewNote = note
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	result, err := s.store.Apply(ctx, change, store.ApplyOptions{Now: s.clock(), RevalidateReviewer: deferred, ReviewSessionID: sessionID})
	if err != nil {
		if errors.Is(err, store.ErrStale) {
			_ = s.markStale(ctx, id)
		}
		return nil, err
	}
	_ = s.store.AppendAudit(ctx, store.AuditEntry{
		ActorID: reviewer.ID, ActorName: reviewer.Name, CredentialID: reviewer.CredentialID,
		Action: "change.approve", Target: id, Detail: note,
	})
	return result.Change, nil
}

// Reject closes a change with a reason and writes nothing else.
func (s *Service) Reject(ctx context.Context, id string, reviewer domain.Author, reason string) error {
	return s.reject(ctx, id, reviewer, reason, "")
}

// RejectFromAccountSession records an explicit account-session decision.
func (s *Service) RejectFromAccountSession(ctx context.Context, id string, reviewer domain.Author, reason, sessionID string) error {
	return s.reject(ctx, id, reviewer, reason, sessionID)
}

func (s *Service) reject(ctx context.Context, id string, reviewer domain.Author, reason, sessionID string) error {
	if reason == "" {
		return fmt.Errorf("%w: rejection needs a reason", store.ErrInvalid)
	}
	change, err := s.store.Change(ctx, id)
	if err != nil {
		return err
	}
	switch change.Status {
	case domain.ChangeReady, domain.ChangeBlocked, domain.ChangeFailed:
	default:
		return fmt.Errorf("%w: change %s is %s", store.ErrInvalid, id, change.Status)
	}
	change.Status = domain.ChangeRejected
	change.Reviewer = &reviewer
	change.ReviewNote = reason
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	if err := s.store.SaveChangeWithAccountDecision(ctx, change, sessionID); err != nil {
		return err
	}
	return s.store.AppendAudit(ctx, store.AuditEntry{
		ActorID: reviewer.ID, ActorName: reviewer.Name, CredentialID: reviewer.CredentialID,
		Action: "change.reject", Target: id, Detail: reason,
	})
}

// Withdraw stops an open change before a decision.
func (s *Service) Withdraw(ctx context.Context, id string, author domain.Author) error {
	change, err := s.store.Change(ctx, id)
	if err != nil {
		return err
	}
	if change.Author.ID != author.ID {
		return fmt.Errorf("%w: only the author can withdraw", store.ErrInvalid)
	}
	switch change.Status {
	case domain.ChangePending, domain.ChangeChecking, domain.ChangeBlocked, domain.ChangeReady:
	default:
		return fmt.Errorf("%w: change %s is %s", store.ErrInvalid, id, change.Status)
	}
	change.Status = domain.ChangeWithdrawn
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	return s.store.SaveChange(ctx, change)
}

// Force applies a structurally valid change without passing policy checks,
// then queues those checks after apply.
func (s *Service) Force(ctx context.Context, id string, reviewer domain.Author, reason string) (*domain.Change, error) {
	if reason == "" {
		return nil, fmt.Errorf("%w: force needs a reason", store.ErrInvalid)
	}
	change, err := s.store.Change(ctx, id)
	if err != nil {
		return nil, err
	}
	if change.Assistance != nil {
		return nil, fmt.Errorf("%w: assisted changes cannot be forced", store.ErrPermission)
	}
	switch change.Status {
	case domain.ChangePending, domain.ChangeChecking, domain.ChangeReady, domain.ChangeBlocked, domain.ChangeFailed:
	case domain.ChangeApplied:
		return change, nil
	default:
		return nil, fmt.Errorf("%w: change %s is %s", store.ErrInvalid, id, change.Status)
	}
	change.Forced = true
	change.ForceReason = reason
	change.Reviewer = &reviewer
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	snapshot, err := s.store.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	change.Checks = s.checks.Plan(ctx, change, snapshot)
	result, err := s.store.Apply(ctx, change, store.ApplyOptions{Now: s.clock()})
	if err != nil {
		if errors.Is(err, store.ErrStale) {
			_ = s.markStale(ctx, id)
		}
		return nil, err
	}
	s.enqueue(workItem{id: id, postForce: true})
	return result.Change, nil
}

// RevertRevision names one entry revision to restore.
type RevertRevision struct {
	EntryID string
	Rev     string
}

// Revert builds a new change restoring one entry revision.
func (s *Service) Revert(ctx context.Context, entryID, rev, message string, author domain.Author) (*domain.Change, error) {
	return s.RevertRevisions(ctx, []RevertRevision{{EntryID: entryID, Rev: rev}}, message, author)
}

// RevertRevisions builds a new change restoring one or more entry revisions.
// The caller can include link-removal ops for a cleanup revert by composing a
// change instead of calling this helper.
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

func (s *Service) markStale(ctx context.Context, id string) error {
	change, err := s.store.Change(ctx, id)
	if err != nil {
		return err
	}
	change.Status = domain.ChangeStale
	change.UpdatedAt = s.clock().Format(time.RFC3339)
	return s.store.SaveChange(ctx, change)
}

func hasAfterForce(runs []domain.CheckRun) bool {
	for _, run := range runs {
		if run.Status == domain.CheckPassedAfterForce || run.Status == domain.CheckWarnedAfterForce ||
			run.Status == domain.CheckFailedAfterForce || run.Status == domain.CheckSkippedAfterForce {
			return true
		}
	}
	return false
}
