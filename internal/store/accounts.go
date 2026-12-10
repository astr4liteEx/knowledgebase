package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// Account states and roles are distinct from the legacy token roles.
const (
	AccountPending  = "pending"
	AccountActive   = "active"
	AccountDenied   = "denied"
	AccountDisabled = "disabled"

	RoleViewer      = "viewer"
	RoleContributor = "contributor"
	RoleReviewer    = "reviewer"
	RoleAdmin       = "admin"

	maxPendingAccounts = 1000
)

// accountListBounds keeps personal-token and session queries bounded even for
// callers other than the UI.
func accountListBounds(limit, offset int) (int, int) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// Account is a GitHub identity and its locally administered access. GitHub
// login names can change; GitHubID is the stable identity key.
type Account struct {
	ID          string
	GitHubID    int64
	GitHubLogin string
	Name        string
	State       string
	Role        string
	Force       bool
	CreatedAt   string
	UpdatedAt   string
	// accessVersion changes on every access update, even when an account later
	// returns to the same state. Only a freshly observed account may start a
	// session.
	accessVersion int64
}

// Scopes returns the permissions currently granted to an active account.
func (a Account) Scopes() []string {
	if a.State != AccountActive {
		return nil
	}
	var scopes []string
	switch a.Role {
	case RoleViewer:
		scopes = []string{ScopeRead}
	case RoleContributor:
		scopes = []string{ScopeRead, ScopePropose}
	case RoleReviewer:
		scopes = []string{ScopeRead, ScopePropose, ScopeReview}
	case RoleAdmin:
		scopes = []string{ScopeRead, ScopePropose, ScopeReview, ScopeAdmin}
	default:
		return nil
	}
	if a.Force {
		scopes = append(scopes, ScopeForce)
	}
	return scopes
}

// HasScope reports whether an active account has the given scope.
func (a Account) HasScope(scope string) bool {
	for _, s := range a.Scopes() {
		if s == scope {
			return true
		}
	}
	return false
}

// RegisterGitHubAccount finds or creates an account for a verified GitHub
// identity. Callers must verify the identity with GitHub first. A new
// account is pending and has no privileges. A rename never changes its ID,
// state, role or force grant.
func (s *Store) RegisterGitHubAccount(ctx context.Context, githubID int64, login string) (*Account, error) {
	login = strings.TrimSpace(login)
	if githubID <= 0 || !validGitHubLogin(login) {
		return nil, fmt.Errorf("%w: invalid GitHub identity", ErrInvalid)
	}
	var result *Account
	err := s.withWrite(ctx, func(conn *sql.Conn) error {
		account, err := accountByGitHubID(ctx, conn, githubID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		now := s.nowString()
		if account != nil {
			if account.GitHubLogin != login {
				name := account.Name
				if name == account.GitHubLogin {
					name = login
				}
				if _, err := conn.ExecContext(ctx, `
					UPDATE accounts SET github_login = ?, name = ?, updated_at = ? WHERE id = ?`,
					login, name, now, account.ID); err != nil {
					return err
				}
				account.GitHubLogin, account.Name, account.UpdatedAt = login, name, now
			}
			result = account
			return nil
		}
		var pending int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM accounts WHERE state = ?", AccountPending).Scan(&pending); err != nil {
			return err
		}
		if pending >= maxPendingAccounts {
			return fmt.Errorf("%w: pending account limit reached", ErrInvalid)
		}
		id, err := domain.NewULIDAt(s.now(), rand.Reader)
		if err != nil {
			return err
		}
		account = &Account{
			ID: "acct_" + id, GitHubID: githubID, GitHubLogin: login, Name: login,
			State: AccountPending, CreatedAt: now, UpdatedAt: now,
		}
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO accounts (id, github_id, github_login, name, state, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			account.ID, account.GitHubID, account.GitHubLogin, account.Name,
			account.State, account.CreatedAt, account.UpdatedAt); err != nil {
			return err
		}
		if err := appendAudit(ctx, conn, AuditEntry{
			Time: now, ActorID: account.ID, ActorName: account.Name,
			Action: "account.request", Target: account.ID,
		}, now); err != nil {
			return err
		}
		result = account
		return nil
	})
	return result, err
}

// Account returns an account by its knowledgebase ID.
func (s *Store) Account(ctx context.Context, id string) (*Account, error) {
	return scanAccount(s.read.QueryRowContext(ctx, accountSelect+" WHERE id = ?", id))
}

// Accounts lists accounts by creation time, with a bounded result.
func (s *Store) Accounts(ctx context.Context, limit, offset int) ([]*Account, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.read.QueryContext(ctx, accountSelect+" ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?", limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var accounts []*Account
	for rows.Next() {
		account, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, account)
	}
	return accounts, rows.Err()
}

// SetAccountAccess changes an account's state and grants. Its caller must
// authorize the administrator; the write and audit entry are atomic.
// Disabling or denying an account deletes its account sessions.
func (s *Store) SetAccountAccess(ctx context.Context, id, state, role string, force bool, actor Actor) (*Account, error) {
	switch state {
	case AccountActive:
		if !validAccountRole(role) {
			return nil, fmt.Errorf("%w: an active account needs a valid role", ErrInvalid)
		}
	case AccountDenied:
		if role != "" || force {
			return nil, fmt.Errorf("%w: a denied account cannot have grants", ErrInvalid)
		}
	case AccountDisabled:
		if !validAccountRole(role) {
			return nil, fmt.Errorf("%w: a disabled account needs a valid role", ErrInvalid)
		}
	default:
		return nil, fmt.Errorf("%w: invalid account state", ErrInvalid)
	}
	var result *Account
	err := s.withWrite(ctx, func(conn *sql.Conn) error {
		account, err := scanAccount(conn.QueryRowContext(ctx, accountSelect+" WHERE id = ?", id))
		if err != nil {
			return err
		}
		// Do not turn a pending request into a disabled account with grants;
		// it must first be explicitly approved or denied.
		if account.State == AccountPending && state == AccountDisabled {
			return fmt.Errorf("%w: pending account must be approved or denied", ErrInvalid)
		}
		now := s.nowString()
		if _, err := conn.ExecContext(ctx, `
			UPDATE accounts SET state = ?, role = ?, force = ?, updated_at = ?, access_version = access_version + 1 WHERE id = ?`,
			state, role, force, now, id); err != nil {
			return err
		}
		// A pending login never becomes an authenticated login merely because
		// an administrator approves it. Require a new GitHub sign-in.
		if state != AccountActive || account.State != AccountActive {
			if _, err := conn.ExecContext(ctx, "DELETE FROM account_sessions WHERE account_id = ?", id); err != nil {
				return err
			}
		}
		if state != AccountActive {
			if _, err := conn.ExecContext(ctx,
				"DELETE FROM sessions WHERE token_id IN (SELECT id FROM tokens WHERE account_id = ?)", id); err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, `
				UPDATE tokens SET disabled = 1, revoked_at = ?
				WHERE account_id = ? AND revoked_at = ''`, now, id); err != nil {
				return err
			}
		}
		s.noteAccess()
		if err := appendAudit(ctx, conn, AuditEntry{
			Time: now, ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
			Action: "account.access", Target: id,
			Detail: fmt.Sprintf("state=%s role=%s force=%t", state, role, force),
		}, now); err != nil {
			return err
		}
		account.State, account.Role, account.Force, account.UpdatedAt = state, role, force, now
		account.accessVersion++
		result = account
		return nil
	})
	return result, err
}

const accountSelect = `SELECT id, github_id, github_login, name, state, role, force, created_at, updated_at, access_version FROM accounts`

type scanner interface{ Scan(...any) error }

func scanAccount(row scanner) (*Account, error) {
	var account Account
	if err := row.Scan(&account.ID, &account.GitHubID, &account.GitHubLogin, &account.Name,
		&account.State, &account.Role, &account.Force, &account.CreatedAt, &account.UpdatedAt, &account.accessVersion); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &account, nil
}

func accountByGitHubID(ctx context.Context, db dbtx, githubID int64) (*Account, error) {
	return scanAccount(db.QueryRowContext(ctx, accountSelect+" WHERE github_id = ?", githubID))
}

func validAccountRole(role string) bool {
	switch role {
	case RoleViewer, RoleContributor, RoleReviewer, RoleAdmin:
		return true
	default:
		return false
	}
}

func validGitHubLogin(login string) bool {
	if len(login) == 0 || len(login) > 39 {
		return false
	}
	for _, r := range login {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}
