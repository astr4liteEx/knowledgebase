package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/search"
)

// ApplyOptions controls one apply. A zero Now uses the store clock.
type ApplyOptions struct {
	Now time.Time
}

// ApplyResult is the committed change and its oplog sequence.
type ApplyResult struct {
	Sequence int64
	Change   *domain.Change
}

// Apply validates and commits a change in one BEGIN IMMEDIATE transaction.
// It rechecks base revisions and link integrity inside the transaction and
// writes the entry revisions, changelog and oplog rows in the same
// transaction. An already applied change is returned unchanged (idempotent
// retry). A rejected or withdrawn change is history only and is never applied.
func (s *Store) Apply(ctx context.Context, change *domain.Change, opts ApplyOptions) (*ApplyResult, error) {
	if change == nil {
		return nil, fmt.Errorf("%w: null change", ErrInvalid)
	}
	switch change.Status.Current() {
	case domain.ChangeRejected, domain.ChangeWithdrawn, domain.ChangeStale:
		return nil, fmt.Errorf("%w: change %s is %s", ErrInvalid, change.ID, change.Status.Current())
	case domain.ChangeApplied:
		// A caller may hand back the applied record; the stored one below is
		// authoritative for an idempotent retry.
	}
	// Normalise add + set into one add before validating.
	normalized := *change
	normalized.Ops = domain.NormalizeOps(change.Ops)
	change = &normalized

	now := opts.Now
	if now.IsZero() {
		now = s.now()
	}
	now = now.UTC().Truncate(time.Second)

	var result *ApplyResult
	err := s.withWrite(ctx, func(conn *sql.Conn) error {
		var existingAuthor, existingStatus, existingData string
		var existingSeq int64
		rowErr := conn.QueryRowContext(ctx,
			"SELECT author_id, status, sequence, data FROM changes WHERE id = ?",
			change.ID).Scan(&existingAuthor, &existingStatus, &existingSeq, &existingData)
		if rowErr != nil && !errors.Is(rowErr, sql.ErrNoRows) {
			return rowErr
		}
		if rowErr == nil {
			if existingAuthor != "" && change.Author.ID != "" && existingAuthor != change.Author.ID {
				return fmt.Errorf("%w: change %s belongs to another author", ErrExists, change.ID)
			}
			switch domain.ChangeStatus(existingStatus).Current() {
			case domain.ChangeApplied:
				var applied domain.Change
				if err := json.Unmarshal([]byte(existingData), &applied); err != nil {
					return err
				}
				applied.Status = applied.Status.Current()
				result = &ApplyResult{Sequence: existingSeq, Change: &applied}
				return nil
			case domain.ChangeRejected, domain.ChangeWithdrawn, domain.ChangeStale:
				return fmt.Errorf("%w: change %s is %s", ErrInvalid, change.ID, existingStatus)
			}
			var existing domain.Change
			if err := json.Unmarshal([]byte(existingData), &existing); err != nil {
				return err
			}
			if !sameAssistance(existing.Assistance, change.Assistance) {
				return fmt.Errorf("%w: change assistance is immutable", ErrInvalid)
			}
		}

		world, err := snapshot(ctx, conn)
		if err != nil {
			return err
		}
		if p := domain.ValidateChange(change, world); p.HasErrors() {
			revs := p.ByRule(domain.RuleRev)
			if len(revs) > 0 && len(revs) == len(p.Errors()) {
				return &StaleError{Target: "change " + change.ID,
					Message: fmt.Sprintf("change %s is stale: %s", change.ID, revs[0].Message)}
			}
			return validationError(p)
		}

		applied, touched, removed, err := s.writeChangeTx(ctx, conn, change, world, now, false)
		if err != nil {
			return err
		}
		if err := insertLinks(ctx, conn, touched); err != nil {
			return err
		}
		for _, id := range removed {
			var incoming int
			if err := conn.QueryRowContext(ctx,
				"SELECT COUNT(*) FROM entry_links WHERE to_id = ?", id).Scan(&incoming); err != nil {
				return err
			}
			if incoming > 0 {
				return fmt.Errorf("%w: entry %s still has %d incoming links", ErrInUse, id, incoming)
			}
		}
		result = &ApplyResult{Sequence: applied.Sequence, Change: applied}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func sameAssistance(a, b *domain.Assistance) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// writeChangeTx commits one validated change inside the caller's write
// transaction: entry rows, revisions, index rows, changelog, oplog and the
// audit record. Links are left to the caller, which inserts them once every
// entry row exists.
func (s *Store) writeChangeTx(ctx context.Context, conn *sql.Conn, change *domain.Change, world *domain.MapWorld, now time.Time, keepTimes bool) (*domain.Change, map[string]*domain.Entry, []string, error) {
	nowStr := now.Format(time.RFC3339)
	seq, err := nextSeq(ctx, conn)
	if err != nil {
		return nil, nil, nil, err
	}
	applied := *change
	applied.Status = domain.ChangeApplied
	applied.Sequence = seq
	applied.AppliedAt = nowStr
	applied.UpdatedAt = nowStr
	if applied.CreatedAt == "" {
		applied.CreatedAt = nowStr
	}
	appliedData, err := json.Marshal(&applied)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := upsertChange(ctx, conn, &applied, string(appliedData)); err != nil {
		return nil, nil, nil, err
	}
	s.noteChange(applied.ID, applied.Author.ID)
	if err := replaceChangeOps(ctx, conn, &applied); err != nil {
		return nil, nil, nil, err
	}

	touched := make(map[string]*domain.Entry, len(applied.Ops))
	removed := make([]string, 0)
	for i := range applied.Ops {
		if s.applyHook != nil {
			if err := s.applyHook(i); err != nil {
				return nil, nil, nil, err
			}
		}
		entry, err := applyOne(ctx, conn, s, &applied.Ops[i], world, seq, applied.ID, now, keepTimes)
		if err != nil {
			return nil, nil, nil, err
		}
		touched[applied.Ops[i].EntryID] = entry
		if applied.Ops[i].Op == domain.OpRemove {
			removed = append(removed, applied.Ops[i].EntryID)
		}
		if err := appendEntryOplog(ctx, conn, &applied, &applied.Ops[i], entry, i, now); err != nil {
			return nil, nil, nil, err
		}
	}
	if err := writeChangelog(ctx, conn, &applied, touched, seq, nowStr); err != nil {
		return nil, nil, nil, err
	}
	audit := AuditEntry{
		Time: nowStr, ActorID: applied.Author.ID, ActorName: applied.Author.Name,
		CredentialID: applied.Author.CredentialID,
		Action:       "change.apply", Target: applied.ID,
	}
	if err := appendAudit(ctx, conn, audit, nowStr); err != nil {
		return nil, nil, nil, err
	}
	return &applied, touched, removed, nil
}

// insertLinks writes the outgoing links of published entries. It runs after
// every entry row of the transaction exists, so an add may link to another
// add later in the same change, or in a later change of the same import.
func insertLinks(ctx context.Context, conn *sql.Conn, touched map[string]*domain.Entry) error {
	ids := make([]string, 0, len(touched))
	for id := range touched {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		entry := touched[id]
		if entry.Status != domain.StatusPublished {
			continue
		}
		for _, link := range entry.Links {
			if _, err := conn.ExecContext(ctx,
				"INSERT INTO entry_links (from_id, relation, to_id) VALUES (?, ?, ?)",
				id, link.Relation, link.Target); err != nil {
				return fmt.Errorf("store: link %s -%s-> %s: %w", id, link.Relation, link.Target, err)
			}
		}
	}
	return nil
}

func appendEntryOplog(ctx context.Context, conn *sql.Conn, change *domain.Change, op *domain.Op, after *domain.Entry, ordinal int, now time.Time) error {
	before, err := marshalEntry(op.Before)
	if err != nil {
		return err
	}
	afterData := ""
	afterRev := ""
	if op.Op != domain.OpRemove && after != nil {
		afterData, err = marshalEntry(after)
		if err != nil {
			return err
		}
		afterRev = after.Rev
	}
	beforeRev := ""
	if op.Before != nil {
		beforeRev = op.Before.Rev
	}
	event := OplogEvent{
		Time: now.UTC().Format(time.RFC3339), ActorID: change.Author.ID, ActorName: change.Author.Name,
		ActorKind: "local", Action: "entry." + string(op.Op), Target: op.EntryID,
		ChangeID: change.ID, Ordinal: ordinal, BeforeRev: beforeRev, AfterRev: afterRev,
		Before: json.RawMessage(before), After: json.RawMessage(afterData), Result: "applied",
	}
	return appendOplog(ctx, conn, event, now)
}

func applyOne(ctx context.Context, conn *sql.Conn, s *Store, op *domain.Op, world *domain.MapWorld, seq int64, changeID string, now time.Time, keepTimes bool) (*domain.Entry, error) {
	nowStr := now.Format(time.RFC3339)
	var current *domain.Entry
	var currentData string
	rowErr := conn.QueryRowContext(ctx, "SELECT data FROM entries WHERE id = ?", op.EntryID).Scan(&currentData)
	if rowErr == nil {
		var entry domain.Entry
		if err := json.Unmarshal([]byte(currentData), &entry); err != nil {
			return nil, err
		}
		current = &entry
	} else if !errors.Is(rowErr, sql.ErrNoRows) {
		return nil, rowErr
	}

	switch op.Op {
	case domain.OpAdd:
		if op.BaseRev != "" {
			return nil, fmt.Errorf("%w: add %s has a base revision", ErrInvalid, op.EntryID)
		}
		if current != nil && current.Status != domain.StatusDeleted {
			return nil, fmt.Errorf("%w: entry %s already exists", ErrExists, op.EntryID)
		}
		if op.After == nil {
			return nil, fmt.Errorf("%w: add %s has no after entry", ErrInvalid, op.EntryID)
		}
		entry := domain.NormalizeEntry(op.After, world)
		entry.ID = op.EntryID
		entry.Status = domain.StatusPublished
		if entry.CreatedAt == "" {
			entry.CreatedAt = nowStr
		}
		if !keepTimes || entry.UpdatedAt == "" {
			entry.UpdatedAt = nowStr
		}
		entry.Rev = ""
		rev, err := domain.ComputeRev(entry)
		if err != nil {
			return nil, err
		}
		entry.Rev = rev
		if err := writeEntry(ctx, conn, s, entry, changeID, seq, nowStr); err != nil {
			return nil, err
		}
		return entry, nil

	case domain.OpSet:
		if current == nil || current.Status == domain.StatusDeleted {
			return nil, fmt.Errorf("%w: entry %s does not exist", ErrNotFound, op.EntryID)
		}
		if op.BaseRev == "" {
			return nil, fmt.Errorf("%w: set %s has no base revision", ErrInvalid, op.EntryID)
		}
		if current.Rev != op.BaseRev {
			return nil, &StaleError{Target: "entry " + op.EntryID, Want: op.BaseRev, Have: current.Rev}
		}
		if op.After == nil {
			return nil, fmt.Errorf("%w: set %s has no after entry", ErrInvalid, op.EntryID)
		}
		if op.After.Type != current.Type || op.After.Slug != current.Slug {
			return nil, fmt.Errorf("%w: set %s changes its type or slug", ErrInvalid, op.EntryID)
		}
		entry := domain.NormalizeEntry(op.After, world)
		entry.ID = op.EntryID
		entry.CreatedAt = current.CreatedAt
		entry.UpdatedAt = nowStr
		entry.Status = domain.StatusPublished
		entry.Rev = ""
		rev, err := domain.ComputeRev(entry)
		if err != nil {
			return nil, err
		}
		entry.Rev = rev
		if err := writeEntry(ctx, conn, s, entry, changeID, seq, nowStr); err != nil {
			return nil, err
		}
		return entry, nil

	case domain.OpRemove:
		if current == nil || current.Status == domain.StatusDeleted {
			return nil, fmt.Errorf("%w: entry %s does not exist", ErrNotFound, op.EntryID)
		}
		if op.BaseRev == "" {
			return nil, fmt.Errorf("%w: remove %s has no base revision", ErrInvalid, op.EntryID)
		}
		if current.Rev != op.BaseRev {
			return nil, &StaleError{Target: "entry " + op.EntryID, Want: op.BaseRev, Have: current.Rev}
		}
		tombstone := *current
		tombstone.Status = domain.StatusDeleted
		tombstone.UpdatedAt = nowStr
		tombstone.Tags = nil
		tombstone.Keys = nil
		tombstone.Links = nil
		tombstone.Rev = ""
		rev, err := domain.ComputeRev(&tombstone)
		if err != nil {
			return nil, err
		}
		tombstone.Rev = rev
		if err := writeEntry(ctx, conn, s, &tombstone, changeID, seq, nowStr); err != nil {
			return nil, err
		}
		return &tombstone, nil
	default:
		return nil, fmt.Errorf("%w: unknown op %q", ErrInvalid, op.Op)
	}
}

func writeEntry(ctx context.Context, conn *sql.Conn, s *Store, entry *domain.Entry, changeID string, seq int64, nowStr string) error {
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	var deletedSeq any
	if entry.Status == domain.StatusDeleted {
		deletedSeq = seq
	}
	_, err = conn.ExecContext(ctx, `
		INSERT INTO entries (id, type, slug, status, rev, updated_seq, deleted_seq, data,
		                     title, summary, search_body, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			type = excluded.type,
			slug = excluded.slug,
			status = excluded.status,
			rev = excluded.rev,
			updated_seq = excluded.updated_seq,
			deleted_seq = excluded.deleted_seq,
			data = excluded.data,
			title = excluded.title,
			summary = excluded.summary,
			search_body = excluded.search_body,
			created_at = excluded.created_at,
			updated_at = excluded.updated_at`,
		entry.ID, entry.Type, entry.Slug, entry.Status, entry.Rev, seq, deletedSeq, string(data),
		entry.Title, entry.Summary, search.Body(entry), entry.CreatedAt, entry.UpdatedAt)
	if err != nil {
		return err
	}
	// Explicit integer primary keys survive VACUUM INTO; entries' implicit
	// rowids do not. Keep a stable key even for a tombstone or without FTS.
	if _, err := conn.ExecContext(ctx, "INSERT INTO entry_search_ids (entry_id) VALUES (?) ON CONFLICT(entry_id) DO NOTHING", entry.ID); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM entry_tags WHERE entry_id = ?", entry.ID); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM entry_keys WHERE entry_id = ?", entry.ID); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM entry_links WHERE from_id = ?", entry.ID); err != nil {
		return err
	}
	if s.fts {
		if _, err := conn.ExecContext(ctx, "DELETE FROM entries_fts WHERE rowid = (SELECT search_id FROM entry_search_ids WHERE entry_id = ?)", entry.ID); err != nil {
			return err
		}
	}
	if entry.Status == domain.StatusPublished {
		for _, tag := range entry.Tags {
			if _, err := conn.ExecContext(ctx, "INSERT INTO entry_tags (tag, entry_id) VALUES (?, ?)", tag, entry.ID); err != nil {
				return err
			}
		}
		for _, kv := range entry.KeyValues() {
			if _, err := conn.ExecContext(ctx,
				"INSERT INTO entry_keys (key_name, value, entry_id) VALUES (?, ?, ?)",
				kv.Name, kv.Value, entry.ID); err != nil {
				return err
			}
		}
		if s.fts {
			if _, err := conn.ExecContext(ctx, `INSERT INTO entries_fts (rowid, entry_id, title, summary, body, tags, keys)
				SELECT search_id, ?, ?, ?, ?, ?, ? FROM entry_search_ids WHERE entry_id = ?`,
				entry.ID, entry.Title, entry.Summary, search.Body(entry),
				search.Tags(entry), search.Keys(entry), entry.ID); err != nil {
				return err
			}
		}
	}
	_, err = conn.ExecContext(ctx, `
		INSERT INTO entry_versions (entry_id, rev, change_id, status, sequence, data, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(entry_id, sequence) DO UPDATE SET
			change_id = excluded.change_id,
			rev = excluded.rev,
			status = excluded.status,
			data = excluded.data,
			created_at = excluded.created_at`,
		entry.ID, entry.Rev, changeID, entry.Status, seq, string(data), nowStr)
	return err
}

func upsertChange(ctx context.Context, conn *sql.Conn, change *domain.Change, data string) error {
	reviewerID, reviewerName := "", ""
	if change.Reviewer != nil {
		reviewerID, reviewerName = change.Reviewer.ID, change.Reviewer.Name
	}
	_, err := conn.ExecContext(ctx, `
		INSERT INTO changes (id, author_id, author_name, message, status, forced, force_reason,
		                     reviewer_id, reviewer_name, review_note, created_at, updated_at,
		                     applied_at, sequence, data)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			author_id = excluded.author_id,
			author_name = excluded.author_name,
			message = excluded.message,
			status = excluded.status,
			forced = excluded.forced,
			force_reason = excluded.force_reason,
			reviewer_id = excluded.reviewer_id,
			reviewer_name = excluded.reviewer_name,
			review_note = excluded.review_note,
			created_at = excluded.created_at,
			updated_at = excluded.updated_at,
			applied_at = excluded.applied_at,
			sequence = excluded.sequence,
			data = excluded.data`,
		change.ID, change.Author.ID, change.Author.Name, change.Message, change.Status,
		boolInt(change.Forced), change.ForceReason, reviewerID, reviewerName,
		change.ReviewNote, change.CreatedAt, change.UpdatedAt, change.AppliedAt,
		change.Sequence, data)
	return err
}

func replaceChangeOps(ctx context.Context, conn *sql.Conn, change *domain.Change) error {
	if _, err := conn.ExecContext(ctx, "DELETE FROM change_ops WHERE change_id = ?", change.ID); err != nil {
		return err
	}
	for i, op := range change.Ops {
		before, err := marshalEntry(op.Before)
		if err != nil {
			return err
		}
		after, err := marshalEntry(op.After)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO change_ops (change_id, ordinal, op, entry_id, base_rev, before, after)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			change.ID, i, op.Op, op.EntryID, op.BaseRev, before, after); err != nil {
			return err
		}
	}
	return nil
}

func marshalEntry(entry *domain.Entry) (string, error) {
	if entry == nil {
		return "", nil
	}
	data, err := json.Marshal(entry)
	return string(data), err
}

func writeChangelog(ctx context.Context, conn *sql.Conn, change *domain.Change, touched map[string]*domain.Entry, seq int64, nowStr string) error {
	for _, op := range change.Ops {
		entry := touched[op.EntryID]
		nilEntry := entry == nil
		action := string(op.Op)
		slug, title, typ := "", "", ""
		if !nilEntry {
			slug, title, typ = entry.Slug, entry.Title, entry.Type
		} else if op.After != nil {
			slug, title, typ = op.After.Slug, op.After.Title, op.After.Type
		} else if op.Before != nil {
			slug, title, typ = op.Before.Slug, op.Before.Title, op.Before.Type
		}
		if action == string(domain.OpRemove) {
			if op.Before != nil {
				slug, title, typ = op.Before.Slug, op.Before.Title, op.Before.Type
			}
		}
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO changelog (sequence, change_id, entry_id, action, slug, title, type,
			                       author_id, author_name, message, forced, time)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			seq, change.ID, op.EntryID, action, slug, title, typ,
			change.Author.ID, change.Author.Name, change.Message,
			boolInt(change.Forced), nowStr); err != nil {
			return err
		}
	}
	return nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// Change returns a stored change by ID.
func (s *Store) Change(ctx context.Context, id string) (*domain.Change, error) {
	var data string
	err := s.read.QueryRowContext(ctx, "SELECT data FROM changes WHERE id = ?", id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var change domain.Change
	if err := json.Unmarshal([]byte(data), &change); err != nil {
		return nil, err
	}
	change.Status = change.Status.Current()
	return &change, nil
}
