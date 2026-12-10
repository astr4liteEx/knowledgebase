package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/search"
)

// ApplyOptions controls one apply. A zero Now uses the store clock.
type ApplyOptions struct {
	Now time.Time
	// RevalidateReviewer checks a deferred approval's current permissions in
	// the same transaction as apply. Ordinary review is authorized on request.
	RevalidateReviewer bool
	// ReviewSessionID is the account browser session making an explicit
	// assisted-change decision. Token sessions and API calls cannot use it.
	ReviewSessionID string
}

// ApplyResult is the committed change and its sync sequence.
type ApplyResult struct {
	Sequence int64
	Change   *domain.Change
}

// Apply validates and commits a change in one BEGIN IMMEDIATE transaction.
// It rechecks base revisions and link integrity inside the transaction. An
// already applied change with the same author is returned unchanged
// (idempotent retry).
func (s *Store) Apply(ctx context.Context, change *domain.Change, opts ApplyOptions) (*ApplyResult, error) {
	if change == nil {
		return nil, fmt.Errorf("%w: null change", ErrInvalid)
	}
	switch change.Status {
	case domain.ChangeRejected, domain.ChangeWithdrawn:
		return nil, fmt.Errorf("%w: change %s is %s", ErrInvalid, change.ID, change.Status)
	}
	// Normalise add + set into one add before validating, as design 07 says.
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
			switch existingStatus {
			case string(domain.ChangeApplied):
				var applied domain.Change
				if err := json.Unmarshal([]byte(existingData), &applied); err != nil {
					return err
				}
				if applied.Assistance != nil {
					if !sameAssistance(applied.Assistance, change.Assistance) || change.Forced ||
						opts.RevalidateReviewer || opts.ReviewSessionID == "" {
						return fmt.Errorf("%w: assisted changes require an explicit account-session review", ErrPermission)
					}
					if err := reviewAccountSession(ctx, conn, opts.ReviewSessionID, change.Reviewer, now); err != nil {
						return err
					}
				}
				result = &ApplyResult{Sequence: existingSeq, Change: &applied}
				return nil
			case string(domain.ChangeRejected), string(domain.ChangeWithdrawn):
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

		if change.Assistance != nil {
			if rowErr != nil || existingStatus != string(domain.ChangeReady) || change.Forced || change.Status != domain.ChangeApproved ||
				opts.RevalidateReviewer || opts.ReviewSessionID == "" {
				return fmt.Errorf("%w: assisted changes require an explicit account-session review", ErrPermission)
			}
			if err := reviewAccountSession(ctx, conn, opts.ReviewSessionID, change.Reviewer, now); err != nil {
				return err
			}
		}
		if err := guardDrafts(ctx, conn, change, nil, now); err != nil {
			return err
		}
		if err := enforceFourEyes(ctx, conn, change); err != nil {
			return err
		}
		if opts.RevalidateReviewer {
			if err := revalidateReviewer(ctx, conn, change.Reviewer); err != nil {
				return err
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

// Review credentials are rechecked under the writer lock, so revocation,
// expiry and role changes cannot race the actual commit.
func reviewAccountSession(ctx context.Context, conn *sql.Conn, sessionID string, reviewer *domain.Author, now time.Time) error {
	if reviewer == nil || reviewer.ID == "" || reviewer.CredentialID != "" {
		return fmt.Errorf("%w: assisted changes require an account-session reviewer", ErrPermission)
	}
	return checkAccountSession(ctx, conn, sessionID, reviewer.ID, ScopeReview, now)
}

// checkAccountSession requires a current, active GitHub account session of
// principalID whose account still holds scope. Token sessions never pass.
func checkAccountSession(ctx context.Context, conn *sql.Conn, sessionID, principalID, scope string, now time.Time) error {
	var accountID, kind, lastSeen, expires string
	err := conn.QueryRowContext(ctx, `SELECT account_id, kind, last_seen_at, expires_at
		FROM account_sessions WHERE id = ?`, sessionID).Scan(&accountID, &kind, &lastSeen, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: the account session is unavailable", ErrPermission)
	}
	if err != nil {
		return err
	}
	if accountID != principalID || kind != "active" || now.After(parseTime(expires)) ||
		now.After(parseTime(lastSeen).Add(sessionIdle)) {
		return fmt.Errorf("%w: the account session is unavailable", ErrPermission)
	}
	account, err := scanAccount(conn.QueryRowContext(ctx, accountSelect+" WHERE id = ?", accountID))
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("%w: the account is unavailable", ErrPermission)
	}
	if err != nil {
		return err
	}
	if !account.HasScope(scope) {
		return fmt.Errorf("%w: the account lacks the %s permission", ErrPermission, scope)
	}
	return nil
}

// A deferred approval cannot outlive the review grant, the account, or the
// token that made it. This runs under the same write lock as apply.
func revalidateReviewer(ctx context.Context, conn *sql.Conn, reviewer *domain.Author) error {
	if reviewer == nil || reviewer.ID == "" {
		return fmt.Errorf("%w: deferred reviewer is unavailable", ErrAuth)
	}
	account, err := scanAccount(conn.QueryRowContext(ctx, accountSelect+" WHERE id = ?", reviewer.ID))
	switch {
	case err == nil:
		if !account.HasScope(ScopeReview) {
			return fmt.Errorf("%w: deferred reviewer no longer has review access", ErrAuth)
		}
		if reviewer.CredentialID == "" {
			return nil // GitHub account session
		}
		return revalidateReviewerToken(ctx, conn, reviewer.CredentialID, account.ID)
	case !errors.Is(err, ErrNotFound):
		return err
	case reviewer.CredentialID != "":
		return fmt.Errorf("%w: deferred reviewer is unavailable", ErrAuth)
	default:
		return revalidateReviewerToken(ctx, conn, reviewer.ID, "")
	}
}

func revalidateReviewerToken(ctx context.Context, conn *sql.Conn, id, accountID string) error {
	var scopesJSON, owner, revokedAt string
	var disabled int
	err := conn.QueryRowContext(ctx, `
		SELECT scopes, COALESCE(account_id, ''), disabled, revoked_at
		FROM tokens WHERE id = ?`, id).Scan(&scopesJSON, &owner, &disabled, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: deferred review token is unavailable", ErrAuth)
	}
	if err != nil {
		return err
	}
	var scopes []string
	if owner != accountID || disabled != 0 || revokedAt != "" || json.Unmarshal([]byte(scopesJSON), &scopes) != nil {
		return fmt.Errorf("%w: deferred review token is unavailable", ErrAuth)
	}
	for _, scope := range scopes {
		if scope == ScopeReview {
			return nil
		}
	}
	return fmt.Errorf("%w: deferred review token lacks review access", ErrAuth)
}

// enforceFourEyes is inside the apply transaction so a concurrent setting
// change cannot race the decision. Admin imports use their separate audited
// transaction, not Apply.
func enforceFourEyes(ctx context.Context, conn *sql.Conn, change *domain.Change) error {
	var value string
	err := conn.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = 'review.four_eyes'").Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	enabled, err := strconv.ParseBool(value)
	if err != nil {
		return fmt.Errorf("%w: invalid four-eyes setting", ErrInvalid)
	}
	if enabled && (change.Reviewer == nil || change.Reviewer.ID == "" || change.Reviewer.ID == change.Author.ID) {
		return fmt.Errorf("%w: an independent reviewer is required", ErrInvalid)
	}
	return nil
}

// writeChangeTx commits one validated change inside the caller's write
// transaction: it allocates the change's sequence, stores the applied change
// and its ops, writes every entry row, revision and index, the changelog and
// the audit record. Links are left to the caller, which inserts them once
// every entry row exists. keepTimes keeps an added entry's own created_at and
// updated_at, which an import uses so revisions survive the round trip.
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
	}
	if err := writeChangelog(ctx, conn, &applied, touched, seq, nowStr); err != nil {
		return nil, nil, nil, err
	}
	audit := AuditEntry{
		Time: nowStr, ActorID: applied.Author.ID, ActorName: applied.Author.Name,
		CredentialID: applied.Author.CredentialID,
		Action:       "change.apply", Target: applied.ID, Detail: applied.ForceReason,
	}
	if applied.Forced {
		audit.Action = "change.force"
		if applied.Reviewer != nil {
			audit.ActorID = applied.Reviewer.ID
			audit.ActorName = applied.Reviewer.Name
			audit.CredentialID = applied.Reviewer.CredentialID
		}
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
	return &change, nil
}
