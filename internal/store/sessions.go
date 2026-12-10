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

const (
	sessionIdle     = 12 * time.Hour
	sessionAbsolute = 7 * 24 * time.Hour
)

// Session is a UI session's public metadata. The raw session and CSRF values
// are returned only at creation and are stored as hashes.
type Session struct {
	ID         string
	TokenID    string
	AccountID  string
	Kind       string
	CreatedAt  string
	LastSeenAt string
	ExpiresAt  string
	Revoked    bool
}

// CreateSession starts a UI session for tokenID and returns the cookie value,
// the CSRF token and the session metadata.
func (s *Store) CreateSession(ctx context.Context, tokenID string) (string, string, *Session, error) {
	now := s.now().UTC()
	sessionRaw, err := randomSecret(32)
	if err != nil {
		return "", "", nil, err
	}
	csrfRaw, err := randomSecret(32)
	if err != nil {
		return "", "", nil, err
	}
	ulid, err := domain.NewULIDAt(now, rand.Reader)
	if err != nil {
		return "", "", nil, err
	}
	session := &Session{
		ID: "ses_" + ulid, TokenID: tokenID,
		CreatedAt: now.Format(time.RFC3339), LastSeenAt: now.Format(time.RFC3339),
		ExpiresAt: now.Add(sessionAbsolute).Format(time.RFC3339),
	}
	err = s.withWrite(ctx, func(conn *sql.Conn) error {
		var disabled int
		var revokedAt, accountID string
		err := conn.QueryRowContext(ctx,
			"SELECT disabled, revoked_at, COALESCE(account_id, '') FROM tokens WHERE id = ?", tokenID).Scan(&disabled, &revokedAt, &accountID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if disabled != 0 || revokedAt != "" {
			return ErrAuth
		}
		if accountID != "" {
			account, err := scanAccount(conn.QueryRowContext(ctx, accountSelect+" WHERE id = ?", accountID))
			if err != nil || account.State != AccountActive {
				return ErrAuth
			}
		}
		_, err = conn.ExecContext(ctx, `
			INSERT INTO sessions (id, token_id, session_hash, csrf_hash, created_at, last_seen_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			session.ID, session.TokenID, hashString(sessionRaw), hashString(csrfRaw),
			session.CreatedAt, session.LastSeenAt, session.ExpiresAt)
		return err
	})
	if err != nil {
		return "", "", nil, err
	}
	return sessionRaw, csrfRaw, session, nil
}

// SessionByToken resolves a raw session cookie, checks absolute and idle
// expiry and returns the session and its token. It does not check CSRF.
func (s *Store) SessionByToken(ctx context.Context, sessionRaw string) (*Session, *Token, error) {
	if sessionRaw == "" {
		return nil, nil, ErrAuth
	}
	var session Session
	var revoked int
	var lastSeen, expires string
	err := s.read.QueryRowContext(ctx, `
		SELECT id, token_id, created_at, last_seen_at, expires_at, revoked
		FROM sessions WHERE session_hash = ?`, hashString(sessionRaw)).Scan(
		&session.ID, &session.TokenID, &session.CreatedAt, &lastSeen, &expires, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrAuth
	}
	if err != nil {
		return nil, nil, err
	}
	if revoked != 0 {
		return nil, nil, ErrAuth
	}
	now := s.now()
	if now.After(parseTime(expires)) || now.After(parseTime(lastSeen).Add(sessionIdle)) {
		return nil, nil, ErrAuth
	}
	token, err := s.Token(ctx, session.TokenID)
	if err != nil || token.Disabled || token.RevokedAt != "" {
		return nil, nil, ErrAuth
	}
	session.LastSeenAt = lastSeen
	session.ExpiresAt = expires
	session.Revoked = false
	if now.Sub(parseTime(lastSeen)) > time.Minute {
		stamp := now.UTC().Format(time.RFC3339)
		_, _ = s.write.ExecContext(ctx, "UPDATE sessions SET last_seen_at = ? WHERE id = ?", stamp, session.ID)
		session.LastSeenAt = stamp
	}
	return &session, token, nil
}

// CheckCSRF compares a submitted CSRF token with the session's hash.
func (s *Store) CheckCSRF(ctx context.Context, sessionID, csrfRaw string) error {
	if csrfRaw == "" {
		return ErrAuth
	}
	var want string
	err := s.read.QueryRowContext(ctx, "SELECT csrf_hash FROM sessions WHERE id = ? AND revoked = 0", sessionID).Scan(&want)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAuth
	}
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(hashString(csrfRaw)), []byte(want)) != 1 {
		return ErrAuth
	}
	return nil
}

// DeleteSession removes one session by ID.
func (s *Store) DeleteSession(ctx context.Context, sessionID string) error {
	return s.endSessions(ctx, "DELETE FROM sessions WHERE id = ?", sessionID)
}

// DeleteSessionByToken removes the session matching a raw cookie.
func (s *Store) DeleteSessionByToken(ctx context.Context, sessionRaw string) error {
	if sessionRaw == "" {
		return nil
	}
	return s.endSessions(ctx, "DELETE FROM sessions WHERE session_hash = ?", hashString(sessionRaw))
}

// DeleteSessionsForToken removes every session of a token.
func (s *Store) DeleteSessionsForToken(ctx context.Context, tokenID string) error {
	return s.endSessions(ctx, "DELETE FROM sessions WHERE token_id = ?", tokenID)
}

// endSessions runs one session delete and, when it removed any, reports the
// access change so open streams recheck their credentials.
func (s *Store) endSessions(ctx context.Context, query string, arg any) error {
	result, err := s.write.ExecContext(ctx, query, arg)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n > 0 {
		s.accessEnded()
	}
	return nil
}

// SessionID is a small helper for callers that only need the stored ID.
func (s *Store) SessionID(ctx context.Context, sessionRaw string) (string, error) {
	var id string
	err := s.read.QueryRowContext(ctx, "SELECT id FROM sessions WHERE session_hash = ?", hashString(sessionRaw)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: session", ErrNotFound)
	}
	return id, err
}
