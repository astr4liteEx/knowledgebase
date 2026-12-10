package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func TestGitHubAccountApprovalAndRename(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := Actor{ID: "tok_admin", Name: "admin"}

	a, err := s.RegisterGitHubAccount(ctx, 12345, "example-user")
	if err != nil {
		t.Fatal(err)
	}
	if a.State != AccountPending || a.Role != "" || len(a.Scopes()) != 0 {
		t.Fatalf("new account has access: %#v", a)
	}
	same, err := s.RegisterGitHubAccount(ctx, 12345, "renamed-user")
	if err != nil {
		t.Fatal(err)
	}
	if same.ID != a.ID || same.GitHubLogin != "renamed-user" || same.State != AccountPending {
		t.Fatalf("renamed identity = %#v", same)
	}
	other, err := s.RegisterGitHubAccount(ctx, 12346, "renamed-user")
	if err != nil {
		t.Fatal(err)
	}
	if other.ID == same.ID || other.State != AccountPending {
		t.Fatalf("different identity = %#v", other)
	}

	active, err := s.SetAccountAccess(ctx, a.ID, AccountActive, RoleContributor, false, admin)
	if err != nil {
		t.Fatal(err)
	}
	if !active.HasScope(ScopeRead) || !active.HasScope(ScopePropose) ||
		active.HasScope(ScopeReview) || active.HasScope(ScopeForce) {
		t.Fatalf("contributor scopes = %v", active.Scopes())
	}
	active, err = s.RegisterGitHubAccount(ctx, 12345, "another-name")
	if err != nil || active.ID != a.ID || active.Role != RoleContributor {
		t.Fatalf("active renamed account = %#v, %v", active, err)
	}
	if _, err := s.SetAccountAccess(ctx, a.ID, AccountDenied, "", false, admin); err != nil {
		t.Fatal(err)
	}
	denied, err := s.RegisterGitHubAccount(ctx, 12345, "another-name")
	if err != nil || denied.State != AccountDenied || len(denied.Scopes()) != 0 {
		t.Fatalf("denied identity regained access = %#v, %v", denied, err)
	}
}

func TestAccountRolesAndInvalidAccess(t *testing.T) {
	for _, tc := range []struct {
		role          string
		read, propose bool
		review, admin bool
	}{
		{RoleViewer, true, false, false, false},
		{RoleContributor, true, true, false, false},
		{RoleReviewer, true, true, true, false},
		{RoleAdmin, true, true, true, true},
	} {
		a := Account{State: AccountActive, Role: tc.role}
		for scope, want := range map[string]bool{
			ScopeRead: tc.read, ScopePropose: tc.propose, ScopeReview: tc.review,
			ScopeAdmin: tc.admin, ScopeForce: false,
		} {
			if a.HasScope(scope) != want {
				t.Errorf("%s scope %s = %v, want %v", tc.role, scope, !want, want)
			}
		}
		a.Force = true
		if !a.HasScope(ScopeForce) {
			t.Errorf("%s did not receive explicit force grant", tc.role)
		}
		a.State = AccountDisabled
		if len(a.Scopes()) != 0 {
			t.Errorf("disabled %s has scopes %v", tc.role, a.Scopes())
		}
	}

	s := testStore(t)
	ctx := context.Background()
	for _, input := range []struct {
		id    int64
		login string
	}{
		{0, "alice"}, {-1, "alice"}, {1, ""}, {1, "name\nfake"},
	} {
		if _, err := s.RegisterGitHubAccount(ctx, input.id, input.login); !errors.Is(err, ErrInvalid) {
			t.Errorf("identity %d %q: %v", input.id, input.login, err)
		}
	}
	a, err := s.RegisterGitHubAccount(ctx, 42, "alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []struct {
		state, role string
		force       bool
	}{
		{AccountActive, "", false}, {AccountActive, "root", false},
		{AccountDenied, RoleAdmin, true}, {AccountPending, "", false},
		{AccountDisabled, RoleAdmin, false},
	} {
		if _, err := s.SetAccountAccess(ctx, a.ID, input.state, input.role, input.force, Actor{}); !errors.Is(err, ErrInvalid) {
			t.Errorf("access %#v: %v", input, err)
		}
	}
	if _, err := s.SetAccountAccess(ctx, "acct_missing", AccountActive, RoleViewer, false, Actor{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing account: %v", err)
	}
}

func TestAccountAuditAndLegacyToken(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	plain, token, err := s.CreateToken(ctx, "service", "admin", nil, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.RegisterGitHubAccount(ctx, 123, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetAccountAccess(ctx, a.ID, AccountActive, RoleViewer, false, Actor{ID: token.ID, Name: token.Name}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.AuthenticateToken(ctx, plain); err != nil || got.ID != token.ID || !got.HasScope(ScopeForce) {
		t.Fatalf("legacy token changed: %#v, %v", got, err)
	}
	accounts, err := s.Accounts(ctx, 100, 0)
	if err != nil || len(accounts) != 1 || accounts[0].ID != a.ID {
		t.Fatalf("accounts = %#v, %v", accounts, err)
	}
	audit, err := s.AuditList(ctx, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, entry := range audit {
		found[entry.Action] = true
	}
	if !found["account.request"] || !found["account.access"] {
		t.Fatalf("missing account audit actions: %#v", found)
	}
}

func TestAccountSessionApprovalRevocationAndExpiry(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := storeFixed
	s.WithClock(func() time.Time { return now })
	account, err := s.RegisterGitHubAccount(ctx, 42, "alice")
	if err != nil {
		t.Fatal(err)
	}
	pendingRaw, pendingCSRF, pending, err := s.CreateAccountSession(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	if pending.Kind != "pending" {
		t.Fatalf("pending session kind = %q", pending.Kind)
	}
	if err := s.CheckAccountCSRF(ctx, pending.ID, pendingCSRF); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckAccountCSRF(ctx, pending.ID, "incorrect"); !errors.Is(err, ErrAuth) {
		t.Fatalf("invalid CSRF = %v", err)
	}
	account, err = s.SetAccountAccess(ctx, account.ID, AccountActive, RoleReviewer, false, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AccountSessionByToken(ctx, pendingRaw); !errors.Is(err, ErrAuth) {
		t.Fatalf("pending session survived approval: %v", err)
	}
	raw, _, active, err := s.CreateAccountSession(ctx, account)
	if err != nil || active.Kind != "active" {
		t.Fatalf("active session = %#v, %v", active, err)
	}
	_, got, err := s.AccountSessionByToken(ctx, raw)
	if err != nil || !got.HasScope(ScopeReview) {
		t.Fatalf("active session account = %#v, %v", got, err)
	}
	if _, err := s.SetAccountAccess(ctx, account.ID, AccountActive, RoleViewer, false, Actor{}); err != nil {
		t.Fatal(err)
	}
	_, got, err = s.AccountSessionByToken(ctx, raw)
	if err != nil || got.HasScope(ScopeReview) || !got.HasScope(ScopeRead) {
		t.Fatalf("downgraded session = %#v, %v", got, err)
	}
	account, err = s.SetAccountAccess(ctx, account.ID, AccountDisabled, RoleViewer, false, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AccountSessionByToken(ctx, raw); !errors.Is(err, ErrAuth) {
		t.Fatalf("disabled session = %v", err)
	}
	if _, _, _, err := s.CreateAccountSession(ctx, account); !errors.Is(err, ErrAuth) {
		t.Fatalf("disabled account started session = %v", err)
	}
	account, err = s.SetAccountAccess(ctx, account.ID, AccountActive, RoleViewer, false, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	raw, _, _, err = s.CreateAccountSession(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(13 * time.Hour)
	if _, _, err := s.AccountSessionByToken(ctx, raw); !errors.Is(err, ErrAuth) {
		t.Fatalf("idle session = %v", err)
	}
}

func TestAccountSessionRejectsConcurrentAccessChange(t *testing.T) {
	type access struct{ state, role string }
	for _, tc := range []struct {
		name string
		// before is applied before the sign-in observes the account; during
		// is applied between that observation and session creation.
		before, during []access
		wantKind       string
	}{
		{"pending to active", nil, []access{{AccountActive, RoleViewer}}, "active"},
		{"pending to denied", nil, []access{{AccountDenied, ""}}, "pending"},
		{"denied to active", []access{{AccountDenied, ""}}, []access{{AccountActive, RoleViewer}}, "active"},
		// The state ends where it began, but the disable ended every sign-in
		// that observed the earlier grant.
		{"disabled and re-enabled", []access{{AccountActive, RoleAdmin}},
			[]access{{AccountDisabled, RoleAdmin}, {AccountActive, RoleAdmin}}, "active"},
		{"role changed", []access{{AccountActive, RoleAdmin}}, []access{{AccountActive, RoleViewer}}, "active"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			ctx := context.Background()
			account, err := s.RegisterGitHubAccount(ctx, 42, "example-user")
			if err != nil {
				t.Fatal(err)
			}
			wantObserved := AccountPending
			for _, change := range tc.before {
				if _, err := s.SetAccountAccess(ctx, account.ID, change.state, change.role, false, Actor{}); err != nil {
					t.Fatal(err)
				}
				wantObserved = change.state
			}
			observed, err := s.RegisterGitHubAccount(ctx, 42, "example-user")
			if err != nil || observed.State != wantObserved {
				t.Fatalf("observed account = %#v, %v", observed, err)
			}
			for _, change := range tc.during {
				if _, err := s.SetAccountAccess(ctx, account.ID, change.state, change.role, false, Actor{}); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, _, err := s.CreateAccountSession(ctx, observed); !errors.Is(err, ErrAuth) {
				t.Fatalf("session after access changed = %v", err)
			}
			sessions, err := s.AccountSessions(ctx, account.ID, 50, 0)
			if err != nil || len(sessions) != 0 {
				t.Fatalf("access change left %d sessions: %v", len(sessions), err)
			}
			// A fresh verified sign-in may use the new state.
			fresh, err := s.RegisterGitHubAccount(ctx, 42, "example-user")
			if err != nil {
				t.Fatal(err)
			}
			_, _, session, err := s.CreateAccountSession(ctx, fresh)
			if err != nil || session.Kind != tc.wantKind {
				t.Fatalf("fresh session = %#v, %v", session, err)
			}
		})
	}
}

// A login refresh from another sign-in of the same GitHub user is not an
// access change, so it does not fail a sign-in in progress.
func TestAccountSessionAllowsConcurrentRename(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	account, err := s.RegisterGitHubAccount(ctx, 42, "example-user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetAccountAccess(ctx, account.ID, AccountActive, RoleViewer, false, Actor{}); err != nil {
		t.Fatal(err)
	}
	observed, err := s.RegisterGitHubAccount(ctx, 42, "example-user")
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := s.RegisterGitHubAccount(ctx, 42, "example-renamed")
	if err != nil || renamed.GitHubLogin != "example-renamed" {
		t.Fatalf("renamed account = %#v, %v", renamed, err)
	}
	if _, _, session, err := s.CreateAccountSession(ctx, observed); err != nil || session.Kind != "active" {
		t.Fatalf("session after rename = %#v, %v", session, err)
	}
}

func TestPersonalTokenScopeAndRevocation(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	account, err := s.RegisterGitHubAccount(ctx, 101, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreatePersonalToken(ctx, account.ID, "laptop", []string{ScopeRead}, Actor{}); !errors.Is(err, ErrAuth) {
		t.Fatalf("pending account created token: %v", err)
	}
	if _, err := s.SetAccountAccess(ctx, account.ID, AccountActive, RoleReviewer, false, Actor{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreatePersonalToken(ctx, account.ID, "laptop", []string{ScopeAdmin}, Actor{}); !errors.Is(err, ErrAuth) {
		t.Fatalf("personal token exceeded account scopes: %v", err)
	}
	raw, token, err := s.CreatePersonalToken(ctx, account.ID, "laptop",
		[]string{ScopeRead, ScopePropose, ScopeReview}, Actor{ID: account.ID, Name: account.Name})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.AuthenticateToken(ctx, raw)
	if err != nil || got.PrincipalID() != account.ID || got.ActorName() != account.Name ||
		got.ID != token.ID || !got.HasScope(ScopeReview) {
		t.Fatalf("personal token metadata = %#v, %v", got, err)
	}
	sessionRaw, _, _, err := s.CreateSession(ctx, token.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetAccountAccess(ctx, account.ID, AccountActive, RoleViewer, false, Actor{}); err != nil {
		t.Fatal(err)
	}
	got, err = s.AuthenticateToken(ctx, raw)
	if err != nil || !got.HasScope(ScopeRead) || got.HasScope(ScopeReview) || got.HasScope(ScopePropose) {
		t.Fatalf("downgraded personal token = %#v, %v", got, err)
	}
	_, got, err = s.SessionByToken(ctx, sessionRaw)
	if err != nil || got.HasScope(ScopeReview) {
		t.Fatalf("downgraded token session = %#v, %v", got, err)
	}
	if _, err := s.SetAccountAccess(ctx, account.ID, AccountDisabled, RoleViewer, false, Actor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AuthenticateToken(ctx, raw); !errors.Is(err, ErrAuth) {
		t.Fatalf("disabled personal token = %v", err)
	}
	if _, _, err := s.SessionByToken(ctx, sessionRaw); !errors.Is(err, ErrAuth) {
		t.Fatalf("disabled token session = %v", err)
	}
	if _, err := s.SetAccountAccess(ctx, account.ID, AccountActive, RoleReviewer, false, Actor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AuthenticateToken(ctx, raw); !errors.Is(err, ErrAuth) {
		t.Fatalf("revoked personal token revived after reactivation: %v", err)
	}
}

func TestFourEyesApplyAndForce(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	if err := s.SetSetting(ctx, "review.four_eyes", "true", Actor{ID: "admin", Name: "admin"}); err != nil {
		t.Fatal(err)
	}
	entry := testEntry("kb_01jd0000000000000000000991", "four-eyes-test", "Four eyes")
	c := testChange("chg_01jd0000000000000000000991", addOp(entry))
	c.Author = domain.Author{ID: "acct_author", Name: "author"}
	c.Reviewer = &domain.Author{ID: "acct_author", Name: "author"}
	c.Status = domain.ChangeApproved
	if _, err := s.Apply(ctx, c, ApplyOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("self approval = %v", err)
	}
	c.Forced = true
	c.ForceReason = "test"
	if _, err := s.Apply(ctx, c, ApplyOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("self force = %v", err)
	}
	if _, err := s.Entry(ctx, entry.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("refused change published an entry: %v", err)
	}
	c.Forced = false
	c.ForceReason = ""
	c.Reviewer = &domain.Author{ID: "acct_reviewer", Name: "reviewer"}
	if _, err := s.Apply(ctx, c, ApplyOptions{}); err != nil {
		t.Fatalf("independent approval = %v", err)
	}
}

func TestAccountMigrationPreservesLegacyTokenAndSession(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	db, err := sql.Open("sqlite", dataSourceName(path))
	if err != nil {
		t.Fatal(err)
	}
	initial, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range strings.Split(string(initial), ";") {
		if strings.TrimSpace(statement) != "" {
			if _, err := db.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := db.ExecContext(ctx, "PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	secret, err := randomSecret(32)
	if err != nil {
		t.Fatal(err)
	}
	plain := "kb_abcd1234_" + secret
	rawSession, err := randomSecret(32)
	if err != nil {
		t.Fatal(err)
	}
	csrf, err := randomSecret(32)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	created := now.Format(time.RFC3339)
	expires := now.Add(24 * time.Hour).Format(time.RFC3339)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO tokens (id, name, role, scopes, prefix, hash, created_at)
		VALUES ('tok_legacy', 'legacy', 'admin', '["read","propose","review","admin","force"]', 'abcd1234', ?, ?)`,
		hashString(plain), created); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sessions (id, token_id, session_hash, csrf_hash, created_at, last_seen_at, expires_at)
		VALUES ('ses_legacy', 'tok_legacy', ?, ?, ?, ?, ?)`,
		hashString(rawSession), hashString(csrf), created, created, expires); err != nil {
		t.Fatal(err)
	}
	history := domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: "chg_01arz3ndektsv4rrffq69g5fav", Author: domain.Author{ID: "tok_legacy", Name: "legacy"},
		Reviewer: &domain.Author{ID: "tok_reviewer", Name: "past reviewer"},
		Message:  "Historical service-token change", Status: domain.ChangeApplied,
		CreatedAt: created, UpdatedAt: created,
	}
	historyJSON, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO changes (id, author_id, author_name, message, status, reviewer_id, reviewer_name, created_at, updated_at, data)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		history.ID, history.Author.ID, history.Author.Name, history.Message, history.Status,
		history.Reviewer.ID, history.Reviewer.Name, created, created, string(historyJSON)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "pre-migration.sqlite")
	migrated, err := OpenWith(path, OpenOptions{BeforeMigrate: func(ctx context.Context, m Migration) error {
		if m.From != 1 || m.To != SchemaVersion {
			t.Errorf("migration = %d → %d", m.From, m.To)
		}
		return m.Snapshot(ctx, backup)
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer migrated.Close()
	if token, err := migrated.AuthenticateToken(ctx, plain); err != nil || token.ID != "tok_legacy" ||
		token.AccountID != "" || !token.HasScope(ScopeForce) {
		t.Fatalf("migrated service token = %#v, %v", token, err)
	}
	if session, _, err := migrated.SessionByToken(ctx, rawSession); err != nil || session.TokenID != "tok_legacy" {
		t.Fatalf("migrated session = %#v, %v", session, err)
	}
	migratedHistory, err := migrated.Change(ctx, history.ID)
	if err != nil || migratedHistory.Author.ID != history.Author.ID || migratedHistory.Author.Name != history.Author.Name ||
		migratedHistory.Author.CredentialID != "" || migratedHistory.Reviewer == nil ||
		migratedHistory.Reviewer.ID != history.Reviewer.ID || migratedHistory.Reviewer.CredentialID != "" {
		t.Fatalf("migration changed historical authorship: %#v, %v", migratedHistory, err)
	}
	report, err := CheckFile(ctx, backup)
	if err != nil || !report.OK() || report.Schema != 1 {
		t.Fatalf("pre-migration backup = %#v, %v", report, err)
	}
}

func TestAccountBackupPreservesAccess(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	a, err := s.RegisterGitHubAccount(ctx, 555, "backup-user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetAccountAccess(ctx, a.ID, AccountActive, RoleReviewer, true, Actor{}); err != nil {
		t.Fatal(err)
	}
	plain, meta, err := s.CreatePersonalToken(ctx, a.ID, "laptop", []string{ScopeRead, ScopeReview}, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "backup.sqlite")
	if err := s.VacuumInto(ctx, dest); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	got, err := restored.Account(ctx, a.ID)
	if err != nil || got.State != AccountActive || got.Role != RoleReviewer || !got.Force {
		t.Fatalf("restored account = %#v, %v", got, err)
	}
	token, err := restored.AuthenticateToken(ctx, plain)
	if err != nil || token.ID != meta.ID || token.AccountID != a.ID || !token.HasScope(ScopeReview) {
		t.Fatalf("restored token = %#v, %v", token, err)
	}
}
