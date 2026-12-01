package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestTokenLifecycle(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	plain, token, err := s.CreateToken(ctx, "laptop", "admin", nil, Actor{ID: "admin", Name: "Admin"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plain, "kb_") || len(plain) < 40 {
		t.Fatalf("plain token = %q", plain)
	}
	if token.ID == "" || token.Prefix == "" || token.Role != "admin" {
		t.Fatalf("token = %#v", token)
	}
	for _, scope := range []string{ScopeRead, ScopePropose, ScopeReview, ScopeAdmin, ScopeForce} {
		if !token.HasScope(scope) {
			t.Errorf("admin token lacks %s", scope)
		}
	}
	got, err := s.AuthenticateToken(ctx, plain)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != token.ID || got.Prefix != token.Prefix {
		t.Fatalf("authenticated token = %#v", got)
	}
	if _, err := s.AuthenticateToken(ctx, "kb_nope"); !errors.Is(err, ErrAuth) {
		t.Fatalf("malformed token error = %v", err)
	}
	if _, err := s.AuthenticateToken(ctx, plain+"x"); !errors.Is(err, ErrAuth) {
		t.Fatalf("wrong token error = %v", err)
	}

	clientPlain, client, err := s.CreateToken(ctx, "client", "client", nil, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	if !client.HasScope(ScopeRead) || !client.HasScope(ScopePropose) || client.HasScope(ScopeAdmin) {
		t.Fatalf("client scopes = %#v", client.Scopes)
	}
	if clientPlain == plain {
		t.Fatal("two tokens are identical")
	}
	if _, _, err := s.CreateToken(ctx, "bad", "custom", []string{"root"}, Actor{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad scope error = %v", err)
	}
	if _, _, err := s.CreateToken(ctx, "bad", "root", nil, Actor{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad role error = %v", err)
	}

	// No plaintext token is stored.
	var hash, prefix string
	if err := s.read.QueryRowContext(ctx, "SELECT hash, prefix FROM tokens WHERE id = ?", token.ID).Scan(&hash, &prefix); err != nil {
		t.Fatal(err)
	}
	if hash == plain || strings.Contains(hash, plain) {
		t.Fatal("token hash contains the plaintext")
	}
	if prefix != token.Prefix {
		t.Fatalf("stored prefix = %q, want %q", prefix, token.Prefix)
	}

	list, err := s.Tokens(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("tokens = %#v, %v", list, err)
	}
	audit, err := s.AuditList(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range audit {
		if strings.Contains(entry.Detail, plain) || strings.Contains(entry.Target, plain) {
			t.Fatal("audit log contains a plaintext token")
		}
	}

	sessionRaw, csrfRaw, session, err := s.CreateSession(ctx, token.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sessionRaw == "" || csrfRaw == "" || session.TokenID != token.ID {
		t.Fatalf("session = %#v", session)
	}
	var sessionHash, csrfHash string
	if err := s.read.QueryRowContext(ctx, "SELECT session_hash, csrf_hash FROM sessions WHERE id = ?", session.ID).Scan(&sessionHash, &csrfHash); err != nil {
		t.Fatal(err)
	}
	if sessionHash == sessionRaw || csrfHash == csrfRaw {
		t.Fatal("session or CSRF secret stored in plaintext")
	}
	resolved, resolvedToken, err := s.SessionByToken(ctx, sessionRaw)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.ID != session.ID || resolvedToken.ID != token.ID {
		t.Fatalf("resolved session = %#v token = %#v", resolved, resolvedToken)
	}
	if err := s.CheckCSRF(ctx, session.ID, csrfRaw); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckCSRF(ctx, session.ID, "wrong"); !errors.Is(err, ErrAuth) {
		t.Fatalf("wrong CSRF error = %v", err)
	}
	if err := s.CheckCSRF(ctx, session.ID, ""); !errors.Is(err, ErrAuth) {
		t.Fatalf("empty CSRF error = %v", err)
	}
	if err := s.DeleteSessionByToken(ctx, sessionRaw); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SessionByToken(ctx, sessionRaw); !errors.Is(err, ErrAuth) {
		t.Fatalf("deleted session error = %v", err)
	}

	sessionRaw, _, _, err = s.CreateSession(ctx, token.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeToken(ctx, token.ID, Actor{ID: "admin", Name: "Admin"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("last admin token revoke = %v", err)
	}
	if _, _, err := s.CreateToken(ctx, "recovery", "admin", nil, Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeToken(ctx, token.ID, Actor{ID: "admin", Name: "Admin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AuthenticateToken(ctx, plain); !errors.Is(err, ErrAuth) {
		t.Fatalf("revoked token error = %v", err)
	}
	if _, _, err := s.SessionByToken(ctx, sessionRaw); !errors.Is(err, ErrAuth) {
		t.Fatalf("session of revoked token error = %v", err)
	}
	var sessions int
	if err := s.read.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions WHERE token_id = ?", token.ID).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 0 {
		t.Fatalf("revoked token kept %d sessions", sessions)
	}
	if err := s.RevokeToken(ctx, "tok_missing", Actor{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing revoke error = %v", err)
	}
}

func TestSessionExpiry(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := storeFixed
	s.WithClock(func() time.Time { return now })
	plain, token, err := s.CreateToken(ctx, "laptop", "admin", nil, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = s.CreateSession(ctx, token.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = plain
	sessionRaw, _, _, err := s.CreateSession(ctx, token.ID)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(13 * time.Hour)
	if _, _, err := s.SessionByToken(ctx, sessionRaw); !errors.Is(err, ErrAuth) {
		t.Fatalf("idle expiry error = %v", err)
	}
}

func TestSessionAbsoluteExpiry(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := storeFixed
	s.WithClock(func() time.Time { return now })
	_, token, err := s.CreateToken(ctx, "laptop", "admin", nil, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	sessionRaw, _, _, err := s.CreateSession(ctx, token.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Refresh the idle window below every 12 hours until the 7-day absolute
	// expiry is reached.
	for i := 0; i < 15; i++ {
		now = now.Add(11 * time.Hour)
		if _, _, err := s.SessionByToken(ctx, sessionRaw); err != nil {
			t.Fatalf("session expired at hour %d: %v", (i+1)*11, err)
		}
	}
	now = now.Add(4 * time.Hour)
	if _, _, err := s.SessionByToken(ctx, sessionRaw); !errors.Is(err, ErrAuth) {
		t.Fatalf("absolute expiry error = %v", err)
	}
}
