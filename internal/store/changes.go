package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// ChangeFilter selects changes for the list API.
type ChangeFilter struct {
	AuthorID string
	Statuses []string
	Limit    int
	Offset   int
}

// SaveChange stores or updates a change and its ops and check runs without
// applying it. The service owns the state machine.
func (s *Store) SaveChange(ctx context.Context, change *domain.Change) error {
	return s.saveChange(ctx, change, nil, "")
}

// SaveChangeWithDraft consumes a session-bound receipt with the pending
// change, in the same transaction. Validation failures leave it usable.
func (s *Store) SaveChangeWithDraft(ctx context.Context, change *domain.Change, proof *DraftProof) error {
	return s.saveChange(ctx, change, proof, "")
}

// SaveChangeWithAccountDecision rechecks an assisted rejection's account
// session in the same transaction as the decision.
func (s *Store) SaveChangeWithAccountDecision(ctx context.Context, change *domain.Change, sessionID string) error {
	return s.saveChange(ctx, change, nil, sessionID)
}

func (s *Store) saveChange(ctx context.Context, change *domain.Change, proof *DraftProof, decisionSessionID string) error {
	if change == nil {
		return fmt.Errorf("%w: null change", ErrInvalid)
	}
	data, err := json.Marshal(change)
	if err != nil {
		return err
	}
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		var existingData string
		err := conn.QueryRowContext(ctx, "SELECT data FROM changes WHERE id = ?", change.ID).Scan(&existingData)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			var existing domain.Change
			if err := json.Unmarshal([]byte(existingData), &existing); err != nil {
				return err
			}
			if !sameAssistance(existing.Assistance, change.Assistance) {
				return fmt.Errorf("%w: change assistance is immutable", ErrInvalid)
			}
			if existing.Assistance != nil &&
				(existing.Status == domain.ChangeApplied || existing.Status == domain.ChangeRejected || existing.Status == domain.ChangeWithdrawn || existing.Status == domain.ChangeStale) {
				return fmt.Errorf("%w: assisted change is already closed", ErrInvalid)
			}
			if existing.Assistance != nil && change.Status == domain.ChangeRejected && existing.Status != domain.ChangeRejected {
				switch existing.Status {
				case domain.ChangeReady, domain.ChangeBlocked, domain.ChangeFailed:
				default:
					return fmt.Errorf("%w: assisted change is no longer open for a decision", ErrInvalid)
				}
				if decisionSessionID == "" {
					return fmt.Errorf("%w: assisted changes require an account-session reviewer", ErrPermission)
				}
				if err := reviewAccountSession(ctx, conn, decisionSessionID, change.Reviewer, s.now()); err != nil {
					return err
				}
			}
		}
		if err := guardDrafts(ctx, conn, change, proof, s.now()); err != nil {
			return err
		}
		if err := upsertChange(ctx, conn, change, string(data)); err != nil {
			return err
		}
		if err := replaceChangeOps(ctx, conn, change); err != nil {
			return err
		}
		s.noteChange(change.ID, change.Author.ID)
		return replaceCheckRuns(ctx, conn, change)
	})
}

// CancelChangeIntent removes a deferred decision from an open change without
// overwriting a concurrent review. The cancellation and its audit are atomic.
func (s *Store) CancelChangeIntent(ctx context.Context, id, member string, reviewer domain.Author) error {
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		var data string
		err := conn.QueryRowContext(ctx, "SELECT data FROM changes WHERE id = ?", id).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var change domain.Change
		if err := json.Unmarshal([]byte(data), &change); err != nil {
			return err
		}
		switch change.Status {
		case domain.ChangeApplied, domain.ChangeRejected, domain.ChangeWithdrawn, domain.ChangeStale:
			return nil
		}
		if _, ok := change.Extra[member]; !ok {
			return nil
		}
		delete(change.Extra, member)
		updated, err := json.Marshal(&change)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "UPDATE changes SET data = ? WHERE id = ?", string(updated), id); err != nil {
			return err
		}
		s.noteChange(id, change.Author.ID)
		return appendAudit(ctx, conn, AuditEntry{
			ActorID: reviewer.ID, ActorName: reviewer.Name, CredentialID: reviewer.CredentialID,
			Action: "change.deferred_approval_cancelled", Target: id,
			Detail: "review permission or review policy changed before apply",
		}, s.nowString())
	})
}

// ListChanges returns changes newest first.
func (s *Store) ListChanges(ctx context.Context, filter ChangeFilter) ([]*domain.Change, error) {
	where := []string{"1 = 1"}
	var args []any
	if filter.AuthorID != "" {
		where = append(where, "author_id = ?")
		args = append(args, filter.AuthorID)
	}
	if len(filter.Statuses) > 0 {
		where = append(where, "status IN ("+placeholders(len(filter.Statuses))+")")
		for _, status := range filter.Statuses {
			args = append(args, status)
		}
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	query := "SELECT data FROM changes WHERE " + strings.Join(where, " AND ") +
		" ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?"
	args = append(args, limit, filter.Offset)
	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Change
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var change domain.Change
		if err := json.Unmarshal([]byte(data), &change); err != nil {
			return nil, err
		}
		out = append(out, &change)
	}
	return out, rows.Err()
}

// CheckRuns returns the persisted runs for one change in stage/name order.
func (s *Store) CheckRuns(ctx context.Context, changeID string) ([]domain.CheckRun, error) {
	rows, err := s.read.QueryContext(ctx, `
		SELECT name, stage, status, exit_code, problems, stdout, stderr, started_at, finished_at, error
		FROM check_runs WHERE change_id = ? ORDER BY stage, name`, changeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.CheckRun
	for rows.Next() {
		var run domain.CheckRun
		var status, problems string
		var exit sql.NullInt64
		if err := rows.Scan(&run.Name, &run.Stage, &status, &exit, &problems,
			&run.Stdout, &run.Stderr, &run.StartedAt, &run.FinishedAt, &run.Error); err != nil {
			return nil, err
		}
		run.Status = domain.CheckStatus(status)
		if exit.Valid {
			code := int(exit.Int64)
			run.ExitCode = &code
		}
		if err := json.Unmarshal([]byte(problems), &run.Problems); err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

func replaceCheckRuns(ctx context.Context, conn *sql.Conn, change *domain.Change) error {
	if _, err := conn.ExecContext(ctx, "DELETE FROM check_runs WHERE change_id = ?", change.ID); err != nil {
		return err
	}
	for _, run := range change.Checks {
		problems, err := json.Marshal(run.Problems)
		if err != nil {
			return err
		}
		var exit any
		if run.ExitCode != nil {
			exit = *run.ExitCode
		}
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO check_runs (change_id, name, stage, status, exit_code, problems,
			                        stdout, stderr, started_at, finished_at, error)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			change.ID, run.Name, run.Stage, run.Status, exit, string(problems),
			run.Stdout, run.Stderr, run.StartedAt, run.FinishedAt, run.Error); err != nil {
			return err
		}
	}
	return nil
}
