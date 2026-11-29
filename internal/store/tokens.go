package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/astr4liteEx/kb/internal/domain"
)

// The token scopes in .design/09-api.md.
const (
	ScopeRead    = "read"
	ScopePropose = "propose"
	ScopeReview  = "review"
	ScopeAdmin   = "admin"
	ScopeForce   = "force"
)

var allScopes = []string{ScopeRead, ScopePropose, ScopeReview, ScopeAdmin, ScopeForce}

// Token is a stored credential's public view. The hash and plaintext are
// never exposed.
type Token struct {
	ID         string
	Name       string
	Role       string
	Scopes     []string
	Prefix     string
	CreatedAt  string
	LastUsedAt string
	Disabled   bool
	RevokedAt  string
}

// HasScope reports whether the token carries a permission.
func (t Token) HasScope(scope string) bool {
	for _, have := range t.Scopes {
		if have == scope {
			return true
		}
	}
	return false
}

// CreateToken creates a token and returns its plaintext once. Only the
// SHA-256 hash and the 8-character prefix are stored.
func (s *Store) CreateToken(ctx context.Context, name, role string, scopes []string, actor Actor) (string, *Token, error) {
	return s.createToken(ctx, name, role, scopes, "", actor)
}

// CreateTokenWithValue is CreateToken with a caller-supplied plaintext, used
// for the first admin token from KB_ADMIN_TOKEN. The value is hashed, never
// stored.
func (s *Store) CreateTokenWithValue(ctx context.Context, name, role string, scopes []string, plain string, actor Actor) (string, *Token, error) {
	return s.createToken(ctx, name, role, scopes, plain, actor)
}

func (s *Store) createToken(ctx context.Context, name, role string, scopes []string, plain string, actor Actor) (string, *Token, error) {
	if strings.TrimSpace(name) == "" {
		return "", nil, fmt.Errorf("%w: token name is required", ErrInvalid)
	}
	normalized, err := normalizeScopes(role, scopes)
	if err != nil {
		return "", nil, err
	}
	ulid, err := domain.NewULIDAt(s.now(), rand.Reader)
	if err != nil {
		return "", nil, err
	}
	var prefix string
	if plain == "" {
		prefix, err = randomPrefix()
		if err != nil {
			return "", nil, err
		}
		secret, err := randomSecret(32)
		if err != nil {
			return "", nil, err
		}
		plain = "kb_" + prefix + "_" + secret
	} else {
		var ok bool
		prefix, ok = tokenPrefix(plain)
		if !ok {
			return "", nil, fmt.Errorf("%w: token must look like kb_<prefix>_<secret>", ErrInvalid)
		}
	}
	hash := hashString(plain)
	now := s.nowString()
	token := &Token{
		ID: "tok_" + ulid, Name: name, Role: role, Scopes: normalized,
		Prefix: prefix, CreatedAt: now,
	}
	scopesJSON, _ := json.Marshal(normalized)
	err = s.withWrite(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `
			INSERT INTO tokens (id, name, role, scopes, prefix, hash, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			token.ID, token.Name, token.Role, string(scopesJSON), token.Prefix, hash, token.CreatedAt)
		if err != nil {
			return err
		}
		return appendAudit(ctx, conn, AuditEntry{
			Time: now, ActorID: actor.ID, ActorName: actor.Name,
			Action: "token.create", Target: token.ID,
			Detail: fmt.Sprintf("name=%s role=%s scopes=%s", token.Name, token.Role, strings.Join(token.Scopes, ",")),
		}, now)
	})
	if err != nil {
		return "", nil, err
	}
	return plain, token, nil
}

// AdminExists reports whether any active admin token exists.
func (s *Store) AdminExists(ctx context.Context) (bool, error) {
	var count int
	err := s.read.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM tokens
		WHERE role = 'admin' AND disabled = 0 AND revoked_at = ''`).Scan(&count)
	return count > 0, err
}

// AuthenticateToken verifies a plaintext token and returns its public view.
// last_used_at is updated at most once a minute.
func (s *Store) AuthenticateToken(ctx context.Context, plain string) (*Token, error) {
	prefix, ok := tokenPrefix(plain)
	if !ok {
		return nil, ErrAuth
	}
	var token Token
	var scopesJSON, hash, lastUsed string
	var disabled int
	var revokedAt string
	err := s.read.QueryRowContext(ctx, `
		SELECT id, name, role, scopes, prefix, hash, created_at, last_used_at, disabled, revoked_at
		FROM tokens WHERE prefix = ?`, prefix).Scan(
		&token.ID, &token.Name, &token.Role, &scopesJSON, &token.Prefix, &hash,
		&token.CreatedAt, &lastUsed, &disabled, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAuth
	}
	if err != nil {
		return nil, err
	}
	want := hashString(plain)
	if subtle.ConstantTimeCompare([]byte(want), []byte(hash)) != 1 {
		return nil, ErrAuth
	}
	if disabled != 0 || revokedAt != "" {
		return nil, ErrAuth
	}
	_ = json.Unmarshal([]byte(scopesJSON), &token.Scopes)
	token.Disabled = disabled != 0
	token.RevokedAt = revokedAt
	token.LastUsedAt = lastUsed
	now := s.now()
	if lastUsed == "" || now.Sub(parseTime(lastUsed)) > time.Minute {
		stamp := now.UTC().Format(time.RFC3339)
		_, _ = s.write.ExecContext(ctx, "UPDATE tokens SET last_used_at = ? WHERE id = ? AND last_used_at <> ?", stamp, token.ID, stamp)
		token.LastUsedAt = stamp
	}
	return &token, nil
}

// Token returns one token by ID.
func (s *Store) Token(ctx context.Context, id string) (*Token, error) {
	return s.tokenBy(ctx, id)
}

func (s *Store) tokenBy(ctx context.Context, id string) (*Token, error) {
	var token Token
	var scopesJSON, lastUsed, revokedAt string
	var disabled int
	err := s.read.QueryRowContext(ctx, `
		SELECT id, name, role, scopes, prefix, created_at, last_used_at, disabled, revoked_at
		FROM tokens WHERE id = ?`, id).Scan(
		&token.ID, &token.Name, &token.Role, &scopesJSON, &token.Prefix,
		&token.CreatedAt, &lastUsed, &disabled, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(scopesJSON), &token.Scopes)
	token.LastUsedAt = lastUsed
	token.Disabled = disabled != 0
	token.RevokedAt = revokedAt
	return &token, nil
}

// Tokens lists tokens, newest first.
func (s *Store) Tokens(ctx context.Context) ([]*Token, error) {
	rows, err := s.read.QueryContext(ctx, `
		SELECT id, name, role, scopes, prefix, created_at, last_used_at, disabled, revoked_at
		FROM tokens ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Token
	for rows.Next() {
		var token Token
		var scopesJSON, lastUsed, revokedAt string
		var disabled int
		if err := rows.Scan(&token.ID, &token.Name, &token.Role, &scopesJSON, &token.Prefix,
			&token.CreatedAt, &lastUsed, &disabled, &revokedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(scopesJSON), &token.Scopes)
		token.LastUsedAt = lastUsed
		token.Disabled = disabled != 0
		token.RevokedAt = revokedAt
		out = append(out, &token)
	}
	return out, rows.Err()
}

// RevokeToken disables a token and deletes its sessions.
func (s *Store) RevokeToken(ctx context.Context, id string, actor Actor) error {
	now := s.nowString()
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		res, err := conn.ExecContext(ctx,
			"UPDATE tokens SET disabled = 1, revoked_at = ? WHERE id = ? AND revoked_at = ''", now, id)
		if err != nil {
			return err
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			var exists int
			if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM tokens WHERE id = ?", id).Scan(&exists); err != nil {
				return err
			}
			if exists == 0 {
				return fmt.Errorf("%w: token %q", ErrNotFound, id)
			}
		}
		if _, err := conn.ExecContext(ctx, "DELETE FROM sessions WHERE token_id = ?", id); err != nil {
			return err
		}
		return appendAudit(ctx, conn, AuditEntry{
			Time: now, ActorID: actor.ID, ActorName: actor.Name,
			Action: "token.revoke", Target: id,
		}, now)
	})
}

func normalizeScopes(role string, scopes []string) ([]string, error) {
	switch role {
	case "admin":
		return append([]string(nil), allScopes...), nil
	case "client":
		return []string{ScopeRead, ScopePropose}, nil
	case "custom":
		if len(scopes) == 0 {
			return nil, fmt.Errorf("%w: custom token needs scopes", ErrInvalid)
		}
	default:
		return nil, fmt.Errorf("%w: token role %q must be admin, client or custom", ErrInvalid, role)
	}
	seen := make(map[string]bool, len(scopes))
	for _, scope := range scopes {
		valid := false
		for _, allowed := range allScopes {
			if scope == allowed {
				valid = true
				break
			}
		}
		if !valid {
			return nil, fmt.Errorf("%w: unknown scope %q", ErrInvalid, scope)
		}
		seen[scope] = true
	}
	out := make([]string, 0, len(seen))
	for _, scope := range allScopes {
		if seen[scope] {
			out = append(out, scope)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: custom token needs scopes", ErrInvalid)
	}
	return out, nil
}

func tokenPrefix(plain string) (string, bool) {
	if !strings.HasPrefix(plain, "kb_") {
		return "", false
	}
	rest := strings.TrimPrefix(plain, "kb_")
	parts := strings.SplitN(rest, "_", 2)
	if len(parts) != 2 || len(parts[0]) != 8 || parts[1] == "" {
		return "", false
	}
	return parts[0], true
}

func randomPrefix() (string, error) {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	for i := range raw {
		raw[i] = alphabet[int(raw[i])%len(alphabet)]
	}
	return string(raw), nil
}

func randomSecret(n int) (string, error) {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func hashString(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func parseTime(value string) time.Time {
	t, _ := time.Parse(time.RFC3339, value)
	return t
}
