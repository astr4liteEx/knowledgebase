package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// AccountSession is a GitHub-authenticated browser session. A pending
// session can only view the approval status and never becomes active.
type AccountSession struct {
	ID         string
	AccountID  string
	Kind       string
	CreatedAt  string
	LastSeenAt string
	ExpiresAt  string
}

// CreateAccountSession creates a session after a verified GitHub sign-in.
// observed must be the account returned by RegisterGitHubAccount for that
// sign-in. Reject any intervening access update, even if the state changed
// away and back again, instead of reviving a revoked sign-in.
func (s *Store) CreateAccountSession(ctx context.Context, observed *Account) (string, string, *AccountSession, error) {
	if observed == nil || observed.ID == "" {
		return "", "", nil, ErrAuth
	}
	accountID := observed.ID
	now := s.now().UTC()
	raw, err := randomSecret(32)
	if err != nil {
		return "", "", nil, err
	}
	csrf, err := randomSecret(32)
	if err != nil {
		return "", "", nil, err
	}
	id, err := domain.NewULIDAt(now, rand.Reader)
	if err != nil {
		return "", "", nil, err
	}
	session := &AccountSession{
		ID: "ses_" + id, AccountID: accountID,
		CreatedAt: now.Format(time.RFC3339), LastSeenAt: now.Format(time.RFC3339),
		ExpiresAt: now.Add(sessionAbsolute).Format(time.RFC3339),
	}
	err = s.withWrite(ctx, func(conn *sql.Conn) error {
		account, err := scanAccount(conn.QueryRowContext(ctx, accountSelect+" WHERE id = ?", accountID))
		if err != nil {
			return err
		}
		if account.State != observed.State || account.accessVersion != observed.accessVersion {
			return ErrAuth
		}
		switch account.State {
		case AccountActive:
			session.Kind = "active"
		case AccountPending, AccountDenied:
			session.Kind = "pending"
		default:
			return ErrAuth
		}
		_, err = conn.ExecContext(ctx, `
			INSERT INTO account_sessions (id, account_id, kind, session_hash, csrf_hash, created_at, last_seen_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			session.ID, accountID, session.Kind, hashString(raw), hashString(csrf),
			session.CreatedAt, session.LastSeenAt, session.ExpiresAt)
		return err
	})
	if err != nil {
		return "", "", nil, err
	}
	return raw, csrf, session, nil
}

// AccountSessionByToken resolves a cookie and rechecks the current account
// state and grants. A pending session is never valid for an active account.
func (s *Store) AccountSessionByToken(ctx context.Context, raw string) (*AccountSession, *Account, error) {
	if raw == "" {
		return nil, nil, ErrAuth
	}
	var session AccountSession
	err := s.read.QueryRowContext(ctx, `
		SELECT id, account_id, kind, created_at, last_seen_at, expires_at
		FROM account_sessions WHERE session_hash = ?`, hashString(raw)).Scan(
		&session.ID, &session.AccountID, &session.Kind, &session.CreatedAt,
		&session.LastSeenAt, &session.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrAuth
	}
	if err != nil {
		return nil, nil, err
	}
	now := s.now()
	if now.After(parseTime(session.ExpiresAt)) || now.After(parseTime(session.LastSeenAt).Add(sessionIdle)) {
		return nil, nil, ErrAuth
	}
	account, err := s.Account(ctx, session.AccountID)
	if err != nil {
		return nil, nil, ErrAuth
	}
	if (session.Kind == "active" && account.State != AccountActive) ||
		(session.Kind == "pending" && account.State != AccountPending && account.State != AccountDenied) {
		return nil, nil, ErrAuth
	}
	if now.Sub(parseTime(session.LastSeenAt)) > time.Minute {
		stamp := now.UTC().Format(time.RFC3339)
		_, _ = s.write.ExecContext(ctx, "UPDATE account_sessions SET last_seen_at = ? WHERE id = ?", stamp, session.ID)
		session.LastSeenAt = stamp
	}
	return &session, account, nil
}

// CheckAccountCSRF verifies a CSRF value without exposing its stored hash.
func (s *Store) CheckAccountCSRF(ctx context.Context, sessionID, csrf string) error {
	if csrf == "" {
		return ErrAuth
	}
	var want string
	err := s.read.QueryRowContext(ctx, "SELECT csrf_hash FROM account_sessions WHERE id = ?", sessionID).Scan(&want)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAuth
	}
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(hashString(csrf)), []byte(want)) != 1 {
		return ErrAuth
	}
	return nil
}

// DeleteAccountSession ends one account session.
func (s *Store) DeleteAccountSession(ctx context.Context, id string) error {
	return s.endSessions(ctx, "DELETE FROM account_sessions WHERE id = ?", id)
}

// AccountSessions lists a bounded page of one account's browser sessions.
func (s *Store) AccountSessions(ctx context.Context, accountID string, limit, offset int) ([]*AccountSession, error) {
	limit, offset = accountListBounds(limit, offset)
	rows, err := s.read.QueryContext(ctx, `
		SELECT id, account_id, kind, created_at, last_seen_at, expires_at
		FROM account_sessions WHERE account_id = ?
		ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, accountID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sessions []*AccountSession
	for rows.Next() {
		var session AccountSession
		if err := rows.Scan(&session.ID, &session.AccountID, &session.Kind, &session.CreatedAt,
			&session.LastSeenAt, &session.ExpiresAt); err != nil {
			return nil, err
		}
		sessions = append(sessions, &session)
	}
	return sessions, rows.Err()
}

// RevokeAccountSession deletes only a session belonging to accountID.
func (s *Store) RevokeAccountSession(ctx context.Context, accountID, sessionID string, actor Actor) error {
	now := s.nowString()
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		result, err := conn.ExecContext(ctx,
			"DELETE FROM account_sessions WHERE id = ? AND account_id = ?", sessionID, accountID)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("%w: account session", ErrNotFound)
		}
		s.noteAccess()
		return appendAudit(ctx, conn, AuditEntry{
			Time: now, ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
			Action: "account.session_revoke", Target: sessionID,
		}, now)
	})
}
